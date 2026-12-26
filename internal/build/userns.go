package build

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Vars so tests can shrink them.
var (
	usernsProbeTimeout = 3 * time.Minute
	usernsProbePoll    = 2 * time.Second
)

func usernsProbeContainer(image string) corev1.Container {
	small := corev1.ResourceRequirements{
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:              resource.MustParse("100m"),
			corev1.ResourceMemory:           resource.MustParse("64Mi"),
			corev1.ResourceEphemeralStorage: resource.MustParse("64Mi"),
		},
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:              resource.MustParse("10m"),
			corev1.ResourceMemory:           resource.MustParse("16Mi"),
			corev1.ResourceEphemeralStorage: resource.MustParse("16Mi"),
		},
	}
	return corev1.Container{
		Name:            ContainerBuild,
		Image:           image,
		Args:            []string{"version"},
		Resources:       small,
		SecurityContext: buildKitSecurityContext(true),
		VolumeMounts:    []corev1.VolumeMount{{Name: "scratch", MountPath: "/scratch"}},
	}
}

// UsernsProbeJob renders a one-shot Job that runs `felis version` with the parts of a build pod needing hostUsers: false.
func UsernsProbeJob(namespace, serviceAccount, image, name string) *batchv1.Job {
	labels := map[string]string{LabelManagedBy: managedByValue, LabelComponent: "userns-probe"}
	scratchVol := corev1.Volume{
		Name: "scratch",
		VolumeSource: corev1.VolumeSource{
			EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: new(resource.MustParse("16Mi"))},
		},
	}
	podSpec := corev1.PodSpec{
		RestartPolicy:                corev1.RestartPolicyNever,
		ServiceAccountName:           serviceAccount,
		AutomountServiceAccountToken: new(false),
		HostUsers:                    new(false),
		SecurityContext: &corev1.PodSecurityContext{
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
		Containers: []corev1.Container{usernsProbeContainer(image)},
		Volumes:    []corev1.Volume{scratchVol},
	}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels},
		Spec: batchv1.JobSpec{
			BackoffLimit:            new(int32(0)),
			ActiveDeadlineSeconds:   new(int64(usernsProbeTimeout / time.Second)),
			TTLSecondsAfterFinished: new(int32(300)),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       podSpec,
			},
		},
	}
}

// ErrProbeWithoutPod means that the cluster took the probe Job but let it make no pod.
var ErrProbeWithoutPod = errors.New("the probe Job made no pod")

// ProbeUserNamespaces answers false only when the cluster or the container runtime refuses the pod; a pod that never got to run is an error.
func (k *K8sJobs) ProbeUserNamespaces(ctx context.Context, image string) (bool, error) {
	name := "userns-probe-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	job := UsernsProbeJob(k.cfg.Namespace, k.cfg.ServiceAccount, image, name)
	placePod(&job.Spec.Template.Spec, k.cfg.NodeSelector, k.cfg.Tolerations)
	if k.cfg.RuntimeClass != "" {
		job.Spec.Template.Spec.RuntimeClassName = new(k.cfg.RuntimeClass)
	}
	err := k.c.Create(ctx, job)
	if apierrors.IsInvalid(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("create the probe job: %w", err)
	}
	defer func() {
		bg := metav1.DeletePropagationBackground
		del := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: k.cfg.Namespace, Name: name}}
		delCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = k.c.Delete(delCtx, del, &client.DeleteOptions{PropagationPolicy: &bg})
	}()
	// A cluster without the UserNamespacesSupport feature drops the field and answers with the Job it stored.
	if job.Spec.Template.Spec.HostUsers == nil {
		return false, nil
	}
	// The Job controller deletes the pod at the deadline, so the last sight of it decides.
	var pod *corev1.Pod
	for deadline := time.Now().Add(usernsProbeTimeout); time.Now().Before(deadline); {
		var phase JobPhase
		phase, err = k.JobPhase(ctx, name)
		if seen, listErr := k.probePod(ctx, name); listErr != nil {
			err = listErr
		} else if seen != nil {
			pod = seen
		}
		if phase == JobSucceeded || pod != nil && pod.Status.Phase == corev1.PodSucceeded {
			return true, nil
		}
		if phase == JobFailed {
			break
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(usernsProbePoll):
		}
	}
	if err != nil {
		return false, fmt.Errorf("read the probe: %w", err)
	}
	if pod == nil {
		return false, ErrProbeWithoutPod
	}
	return false, probeUnanswered(pod)
}

func (k *K8sJobs) probePod(ctx context.Context, jobName string) (*corev1.Pod, error) {
	var pods corev1.PodList
	if err := k.c.List(ctx, &pods, client.InNamespace(k.cfg.Namespace), client.MatchingLabels{batchv1.JobNameLabel: jobName}); err != nil {
		return nil, fmt.Errorf("read the probe pod: %w", err)
	}
	if len(pods.Items) == 0 {
		return nil, nil
	}
	return &pods.Items[0], nil
}

// probeUnanswered returns nil when the runtime tried to run the pod and failed, and otherwise why the pod never got that far.
func probeUnanswered(pod *corev1.Pod) error {
	if pod.Status.Reason != "" {
		return fmt.Errorf("the node stopped the probe pod: %s: %s", pod.Status.Reason, pod.Status.Message)
	}
	st := containerState(pod.Status.ContainerStatuses, ContainerBuild)
	failed := st.Waiting != nil && (st.Waiting.Reason == "CreateContainerError" || st.Waiting.Reason == "RunContainerError")
	if st.Terminated != nil || failed {
		return nil
	}
	if pod.Status.StartTime != nil && !hasSandbox(pod) {
		return nil
	}
	return errors.New("the probe pod did not run in time: " + cmp.Or(waitReason(pod), "its container was still being created"))
}

func hasSandbox(pod *corev1.Pod) bool {
	return slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodReadyToStartContainers && c.Status == corev1.ConditionTrue
	})
}
