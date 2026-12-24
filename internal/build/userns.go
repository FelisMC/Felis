package build

import (
	"context"
	"fmt"
	"strconv"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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

// ProbeUserNamespaces answers false for a failed or never-started pod and errs only when the Job cannot be created or read.
func (k *K8sJobs) ProbeUserNamespaces(ctx context.Context, image string) (bool, error) {
	name := "userns-probe-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	job := UsernsProbeJob(k.cfg.Namespace, k.cfg.ServiceAccount, image, name)
	placePod(&job.Spec.Template.Spec, k.cfg.NodeSelector, k.cfg.Tolerations)
	if k.cfg.RuntimeClass != "" {
		job.Spec.Template.Spec.RuntimeClassName = new(k.cfg.RuntimeClass)
	}
	if err := k.c.Create(ctx, job); err != nil {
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
	deadline := time.Now().Add(usernsProbeTimeout)
	for {
		var got batchv1.Job
		err := k.c.Get(ctx, types.NamespacedName{Namespace: k.cfg.Namespace, Name: name}, &got)
		if err != nil && !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("read the probe job: %w", err)
		}
		for _, cond := range got.Status.Conditions {
			if cond.Status != corev1.ConditionTrue {
				continue
			}
			switch cond.Type {
			case batchv1.JobComplete:
				return true, nil
			case batchv1.JobFailed:
				return false, nil
			}
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		t := time.NewTimer(usernsProbePoll)
		select {
		case <-ctx.Done():
			t.Stop()
			return false, ctx.Err()
		case <-t.C:
		}
	}
}
