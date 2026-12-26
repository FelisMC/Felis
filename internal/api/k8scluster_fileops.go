package api

import (
	"context"
	"net/http"
	"slices"
	"time"

	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/maintenance"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type FileOpActivity struct {
	Unfinished bool
	// Ended is when the latest operation ended, zero when none has.
	Ended time.Time
}

// FileOpJobs reads and cancels the Jobs of background file operations.
type FileOpJobs interface {
	// FileOpActivity is keyed by server and leaves out servers without such a Job.
	FileOpActivity(ctx context.Context) (map[string]FileOpActivity, error)
	// CancelFileOp returns ErrNotFound for an operation that has ended or never existed and refuses one that may have started.
	CancelFileOp(ctx context.Context, server, id string) (fileedit.OpState, error)
}

func (k *K8sCluster) FileOpActivity(ctx context.Context) (map[string]FileOpActivity, error) {
	var jobs batchv1.JobList
	if err := k.c.List(ctx, &jobs, client.InNamespace(k.namespace), client.MatchingLabels{fileedit.LabelAsync: "true"}); err != nil {
		return nil, err
	}
	servers := map[string]FileOpActivity{}
	for i := range jobs.Items {
		job := &jobs.Items[i]
		server := job.Labels[fileedit.LabelServer]
		activity := servers[server]
		if !maintenance.JobFinished(job) {
			activity.Unfinished = true
		} else if ended := jobEndedAt(job); ended.After(activity.Ended) {
			activity.Ended = ended
		}
		servers[server] = activity
	}
	return servers, nil
}

func jobEndedAt(job *batchv1.Job) time.Time {
	var ended time.Time
	for _, c := range job.Status.Conditions {
		if c.Status == corev1.ConditionTrue && c.LastTransitionTime.After(ended) {
			ended = c.LastTransitionTime.Time
		}
	}
	return ended
}

// podReportDelay is how long a node may take to report that a pod it was given has started.
const podReportDelay = time.Minute

// mayRun counts a pending pod as running while its node may still owe the report of its start.
func mayRun(pod *corev1.Pod, now time.Time) bool {
	switch {
	case pod.Status.Phase != corev1.PodPending:
		return true
	case pod.Spec.NodeName == "":
		return false
	}
	return !slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodScheduled && c.Status == corev1.ConditionTrue && now.Sub(c.LastTransitionTime.Time) > podReportDelay
	})
}

func (k *K8sCluster) CancelFileOp(ctx context.Context, server, id string) (fileedit.OpState, error) {
	var jobs batchv1.JobList
	if err := k.c.List(ctx, &jobs, client.InNamespace(k.namespace), client.MatchingLabels{
		fileedit.LabelServer: server, fileedit.LabelAsync: "true",
	}); err != nil {
		return fileedit.OpState{}, err
	}
	i := slices.IndexFunc(jobs.Items, func(j batchv1.Job) bool {
		return j.Labels[fileedit.LabelOpID] == id && !maintenance.JobFinished(&j)
	})
	if i < 0 {
		return fileedit.OpState{}, ErrNotFound
	}
	job := &jobs.Items[i]
	var pods corev1.PodList
	if err := k.c.List(ctx, &pods, client.InNamespace(k.namespace), client.MatchingLabels{fileedit.LabelOpID: id}); err != nil {
		return fileedit.OpState{}, err
	}
	now := k.clock()
	if slices.ContainsFunc(pods.Items, func(p corev1.Pod) bool { return mayRun(&p, now) }) {
		return fileedit.OpState{}, newError(http.StatusConflict, "file_op_started",
			"the file operation has started and can no longer be cancelled; wait for it to finish")
	}
	err := k.c.Delete(ctx, job, client.PropagationPolicy(metav1.DeletePropagationBackground))
	if client.IgnoreNotFound(err) != nil {
		return fileedit.OpState{}, err
	}
	return fileedit.OpState{
		ID: id, Op: job.Labels[fileedit.LabelMode], Path: job.Annotations[fileedit.AnnotationPath], Started: job.CreationTimestamp.Time,
	}, nil
}
