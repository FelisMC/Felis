package build

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
)

// maxScanLogBytes bounds the scan-gate log read: the base64 envelope plus the verdict lines.
const maxScanLogBytes = MaxEnvelopeBytes/3*4 + 1<<20

// K8sOutcomes reads pod statuses and scan-gate logs through the typed client, uncached, to avoid a cluster-wide pod informer.
type K8sOutcomes struct {
	cs        kubernetes.Interface
	namespace string
}

// NewK8sOutcomes reads build pods in cfg's namespace.
func NewK8sOutcomes(cs kubernetes.Interface, cfg Config) *K8sOutcomes {
	return &K8sOutcomes{cs: cs, namespace: cfg.withDefaults().Namespace}
}

// Return retryable API errors only; unreadable scan logs become ScanErr without preventing settlement.
func (k *K8sOutcomes) Outcome(ctx context.Context, buildID string) (Outcome, error) {
	var out Outcome
	job, err := k.cs.BatchV1().Jobs(k.namespace).Get(ctx, BuildJobName(buildID), metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return out, err
	default:
		out.DeadlineExceeded = jobDeadlineExceeded(job)
		out.CompletedAt = job.Status.CompletionTime
	}
	pod, err := k.buildPod(ctx, buildID)
	if err != nil || pod == nil {
		return out, err
	}
	out.Pushed, _ = pushResult(pod)
	if pod.Status.Reason != "" {
		out.Stopped = strings.TrimSuffix(pod.Status.Reason+": "+pod.Status.Message, ": ")
	}
	gateRan := false
	for _, st := range containerStatuses(pod) {
		t := st.State.Terminated
		if t == nil {
			continue
		}
		if st.Name == ContainerScanGate {
			gateRan = true
		}
		if t.ExitCode != 0 && out.FailedStep == "" {
			out.FailedStep, out.ExitCode, out.Message = st.Name, t.ExitCode, t.Message
			out.OutOfMemory = t.Reason == "OOMKilled"
		}
	}
	// The scan gate writes its own termination message.
	if out.FailedStep != "" && out.FailedStep != ContainerScanGate {
		out.Message = cmp.Or(k.logTail(ctx, pod.Name, out.FailedStep), out.Message)
	}
	if !gateRan {
		return out, nil
	}
	limit := int64(maxScanLogBytes)
	stream, err := k.cs.CoreV1().Pods(k.namespace).GetLogs(pod.Name, &corev1.PodLogOptions{
		Container: ContainerScanGate, LimitBytes: &limit,
	}).Stream(ctx)
	if err != nil {
		out.ScanErr = fmt.Errorf("open the scan-gate log: %w", err)
		return out, nil
	}
	defer stream.Close()
	env, err := ReadScanEnvelope(stream)
	switch {
	case errors.Is(err, ErrNoScanEnvelope):
		out.ScanErr = errors.New("the scan-gate log holds no scan envelope")
	case err != nil:
		out.ScanErr = err
	default:
		out.Scan = env
	}
	return out, nil
}

// buildPod returns nil when the build has no pod.
func (k *K8sOutcomes) buildPod(ctx context.Context, buildID string) (*corev1.Pod, error) {
	pods, err := k.cs.CoreV1().Pods(k.namespace).List(ctx, metav1.ListOptions{LabelSelector: LabelBuildID + "=" + buildID})
	if err != nil || len(pods.Items) == 0 {
		return nil, err
	}
	// backoffLimit 0 and restartPolicy Never: the Job makes at most one pod.
	return &pods.Items[0], nil
}

const (
	podStopPoll    = 200 * time.Millisecond
	podStopTimeout = 10 * time.Second
)

func (k *K8sOutcomes) PushedBeforeStop(ctx context.Context, buildID string) bool {
	pushed := false
	_ = wait.PollUntilContextTimeout(ctx, podStopPoll, podStopTimeout, true, func(ctx context.Context) (bool, error) {
		pod, err := k.buildPod(ctx, buildID)
		if err != nil {
			return false, nil
		}
		if pod == nil {
			return true, nil
		}
		var final bool
		pushed, final = pushResult(pod)
		return final, nil
	})
	return pushed
}

// pushResult reports whether the pod published its image, and whether that is final; the kubelet starts no container in a pod that is being deleted.
func pushResult(pod *corev1.Pod) (pushed, final bool) {
	if push := containerState(pod.Status.ContainerStatuses, ContainerPush); push.Terminated != nil {
		return push.Terminated.ExitCode == 0, true
	}
	gate := containerState(pod.Status.InitContainerStatuses, ContainerScanGate)
	if gate.Terminated != nil {
		return false, gate.Terminated.ExitCode != 0
	}
	return false, gate.Running == nil && pod.DeletionTimestamp != nil
}

func (k *K8sOutcomes) Waiting(ctx context.Context, buildID string) (string, bool) {
	pod, err := k.buildPod(ctx, buildID)
	if err != nil || pod == nil || pod.DeletionTimestamp != nil {
		return "", false
	}
	return waitReason(pod), true
}

// waitReason says what keeps a pod from running, or "" while it starts normally.
func waitReason(pod *corev1.Pod) string {
	for _, st := range containerStatuses(pod) {
		w := st.State.Waiting
		if w == nil || w.Reason == "" || w.Reason == "PodInitializing" || w.Reason == "ContainerCreating" {
			continue
		}
		return strings.TrimSuffix("container "+st.Name+" was waiting: "+w.Reason+": "+w.Message, ": ")
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
			return "no node could take the pod: " + c.Message
		}
	}
	return ""
}

func containerStatuses(pod *corev1.Pod) []corev1.ContainerStatus {
	return slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses)
}

func containerState(statuses []corev1.ContainerStatus, name string) corev1.ContainerState {
	for _, st := range statuses {
		if st.Name == name {
			return st.State
		}
	}
	return corev1.ContainerState{}
}

// logTail returns the last lines of a container's log, or "" when it cannot be read; the kubelet cuts the end off long termination messages.
func (k *K8sOutcomes) logTail(ctx context.Context, pod, container string) string {
	tail, err := k.cs.CoreV1().Pods(k.namespace).GetLogs(pod, &corev1.PodLogOptions{
		Container: container, TailLines: new(int64(20)), LimitBytes: new(int64(64 << 10)),
	}).DoRaw(ctx)
	if err != nil {
		return ""
	}
	return string(tail)
}

// jobDeadlineExceeded reports a Job failed for exceeding activeDeadlineSeconds; the pod is deleted, so only the Job says so.
func jobDeadlineExceeded(job *batchv1.Job) bool {
	for _, c := range job.Status.Conditions {
		if c.Type == batchv1.JobFailed && c.Status == corev1.ConditionTrue && c.Reason == batchv1.JobReasonDeadlineExceeded {
			return true
		}
	}
	return false
}
