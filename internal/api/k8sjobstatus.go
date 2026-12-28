package api

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/maintenance"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Job label values must match internal/backupjob and internal/restore without reversing their dependency on api.
type JobState string

const (
	JobStateRunning   JobState = "running"
	JobStateSucceeded JobState = "succeeded"
	JobStateFailed    JobState = "failed"
)

const (
	jobServerLabel    = "felis.lolicon.best/server"
	jobManagedByLabel = "app.kubernetes.io/managed-by"

	jobManagedByBackup  = "felis-backup"
	jobManagedByRestore = "felis-restore"
	jobManagedByExport  = "felis-export"

	jobRestoreRefAnnotation = "felis.lolicon.best/backup-ref"

	jobBackupReasonLabel     = "felis.lolicon.best/backup-reason"
	jobBackupReasonScheduled = "scheduled"
	jobBackupReasonReplica   = "replica"
)

type K8sJobStatus struct {
	c         client.Client
	namespace string
}

func NewK8sJobStatus(c client.Client, namespace string) *K8sJobStatus {
	return &K8sJobStatus{c: c, namespace: namespace}
}

func (k *K8sJobStatus) LatestJobs(ctx context.Context, serverName string) ([]AsyncJob, error) {
	var list batchv1.JobList
	if err := k.c.List(ctx, &list, client.InNamespace(k.namespace),
		client.MatchingLabels{jobServerLabel: serverName}); err != nil {
		return nil, err
	}
	out := make([]AsyncJob, 0, len(list.Items))
	for i := range list.Items {
		if aj, ok := jobToAsyncJob(&list.Items[i]); ok {
			out = append(out, aj)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	if len(out) > 20 {
		out = out[:20]
	}
	k.explainFailures(ctx, serverName, out)
	return out, nil
}

// explainFailures keeps the Job condition text when pod termination details have expired or cannot be read.
func (k *K8sJobStatus) explainFailures(ctx context.Context, serverName string, jobs []AsyncJob) {
	failed := map[string]int{}
	for i, j := range jobs {
		if JobState(j.State) == JobStateFailed && j.Dropped == "" {
			failed[j.Name] = i
		}
	}
	if len(failed) == 0 {
		return
	}
	var pods corev1.PodList
	if err := k.c.List(ctx, &pods, client.InNamespace(k.namespace),
		client.MatchingLabels{jobServerLabel: serverName}); err != nil {
		return
	}
	newest := map[string]time.Time{}
	for i := range pods.Items {
		pod := &pods.Items[i]
		idx, ok := failed[pod.Labels["job-name"]]
		if !ok {
			continue
		}
		msg := lastTerminationLine(pod)
		if msg == "" || !pod.CreationTimestamp.Time.After(newest[pod.Labels["job-name"]]) {
			continue
		}
		newest[pod.Labels["job-name"]] = pod.CreationTimestamp.Time
		jobs[idx].Message = msg
	}
}

const outOfMemoryLine = "the job ran out of memory and the system stopped it (OOMKilled)"

// lastTerminationLine prioritizes OOMKilled over stale output and caps the displayed line.
func lastTerminationLine(pod *corev1.Pod) string {
	for _, cs := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
		t := cs.State.Terminated
		if t == nil || t.ExitCode == 0 {
			continue
		}
		if t.Reason == fileedit.ReasonOOMKilled {
			return outOfMemoryLine
		}
		lines := strings.Split(strings.TrimSpace(t.Message), "\n")
		line := strings.TrimSpace(lines[len(lines)-1])
		if len(line) > 400 {
			line = line[:400] + "…"
		}
		return line
	}
	return ""
}

func jobToAsyncJob(j *batchv1.Job) (AsyncJob, bool) {
	aj, ok := jobOutcome(j)
	if !ok {
		return aj, false
	}
	if state := j.Labels[maintenance.LabelThenRestore]; state != "" && aj.Kind == "backup" {
		aj.ThenRestore = state
		aj.RestoreBackupID = j.Annotations[maintenance.AnnotationRestoreBackupID]
		if reason := j.Annotations[maintenance.AnnotationThenRestoreReason]; reason != "" {
			aj.ThenRestoreReason = reason
			if aj.Message == "" {
				aj.Message = chainAbandonMessage(reason)
			}
		}
	}
	if aj.Kind == "restore" {
		aj.RestoreRef = j.Annotations[jobRestoreRefAnnotation]
	}
	aj.Scheduled = aj.Kind == "backup" && j.Labels[jobBackupReasonLabel] == jobBackupReasonScheduled
	aj.Replica = aj.Kind == "backup" && j.Labels[jobBackupReasonLabel] == jobBackupReasonReplica
	if cause := j.Annotations[maintenance.AnnotationBackupDropped]; cause != "" {
		aj.State, aj.Dropped = string(JobStateFailed), cause
		aj.Message = cmp.Or(backupDroppedText[cause], cause)
	}
	return aj, true
}

func (k *K8sJobStatus) RestoreJobs(ctx context.Context) ([]AsyncJob, error) {
	var restores, chains batchv1.JobList
	if err := k.c.List(ctx, &restores, client.InNamespace(k.namespace),
		client.MatchingLabels{jobManagedByLabel: jobManagedByRestore}); err != nil {
		return nil, err
	}
	if err := k.c.List(ctx, &chains, client.InNamespace(k.namespace),
		client.MatchingLabels{jobManagedByLabel: jobManagedByBackup}, client.HasLabels{maintenance.LabelThenRestore}); err != nil {
		return nil, err
	}
	var out []AsyncJob
	for _, j := range slices.Concat(restores.Items, chains.Items) {
		if aj, ok := jobToAsyncJob(&j); ok {
			out = append(out, aj)
		}
	}
	return out, nil
}

func (k *K8sJobStatus) RunningWorldJobs(ctx context.Context) (int, error) {
	var list batchv1.JobList
	if err := k.c.List(ctx, &list, client.InNamespace(k.namespace), client.HasLabels{jobManagedByLabel}); err != nil {
		return 0, err
	}
	n := 0
	for i := range list.Items {
		j := &list.Items[i]
		if j.Labels[jobManagedByLabel] != jobManagedByBackup || maintenance.JobFinished(j) {
			continue
		}
		reason := j.Labels[jobBackupReasonLabel]
		if reason == jobBackupReasonScheduled || reason == jobBackupReasonReplica {
			n++
		}
	}
	return n, nil
}

// jobStartLimit bounds how long a Job may hold a server before one of its containers runs.
const jobStartLimit = 30 * time.Minute

// EndUnstartedJobs lets the Job controller fail every world Job whose Pod never ran a container.
func (k *K8sJobStatus) EndUnstartedJobs(ctx context.Context, now time.Time) error {
	var list batchv1.JobList
	if err := k.c.List(ctx, &list, client.InNamespace(k.namespace), client.HasLabels{jobManagedByLabel}); err != nil {
		return err
	}
	var errs []error
	for i := range list.Items {
		j := &list.Items[i]
		if _, ok := jobOutcome(j); !ok || maintenance.JobFinished(j) || j.Status.StartTime == nil || now.Sub(j.Status.StartTime.Time) < jobStartLimit {
			continue
		}
		ran, err := k.jobRan(ctx, j.Name)
		if err == nil && !ran {
			patch := client.RawPatch(types.MergePatchType, []byte(`{"spec":{"activeDeadlineSeconds":1}}`))
			err = client.IgnoreNotFound(k.c.Patch(ctx, j, patch))
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (k *K8sJobStatus) jobRan(ctx context.Context, job string) (bool, error) {
	var pods corev1.PodList
	if err := k.c.List(ctx, &pods, client.InNamespace(k.namespace), client.MatchingLabels{"job-name": job}); err != nil {
		return false, err
	}
	return slices.ContainsFunc(pods.Items, func(pod corev1.Pod) bool {
		containers := slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses)
		return slices.ContainsFunc(containers, func(cs corev1.ContainerStatus) bool {
			return cs.State.Running != nil || cs.State.Terminated != nil
		})
	}), nil
}

func (k *K8sJobStatus) PendingRestoreChains(ctx context.Context) ([]RestoreChain, error) {
	var list batchv1.JobList
	if err := k.c.List(ctx, &list, client.InNamespace(k.namespace), client.MatchingLabels{
		jobManagedByLabel:            jobManagedByBackup,
		maintenance.LabelThenRestore: maintenance.ThenRestorePending,
	}); err != nil {
		return nil, err
	}
	out := make([]RestoreChain, 0, len(list.Items))
	for i := range list.Items {
		j := &list.Items[i]
		snapshot := ChainSnapshotRunning
		for _, c := range j.Status.Conditions {
			if c.Status != corev1.ConditionTrue {
				continue
			}
			switch c.Type {
			case batchv1.JobComplete, batchv1.JobSuccessCriteriaMet:
				snapshot = ChainSnapshotSucceeded
			case batchv1.JobFailed, batchv1.JobFailureTarget:
				snapshot = ChainSnapshotFailed
			}
		}
		if j.Labels[maintenance.LabelArchivePending] == "true" && snapshot == ChainSnapshotSucceeded {
			snapshot = ChainSnapshotRunning
		}
		out = append(out, RestoreChain{
			Job:          j.Name,
			Server:       j.Labels[jobServerLabel],
			BackupID:     j.Annotations[maintenance.AnnotationRestoreBackupID],
			BackupRef:    j.Annotations[maintenance.AnnotationRestoreRef],
			BackupSHA256: j.Annotations[maintenance.AnnotationRestoreSHA256],
			Snapshot:     snapshot,
		})
	}
	return out, nil
}

// SettleRestoreChain also starts the lifetime of the snapshot Job, unless SettleBackups still has to settle its upload.
func (k *K8sJobStatus) SettleRestoreChain(ctx context.Context, job, state, reason string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var j batchv1.Job
		if err := k.c.Get(ctx, types.NamespacedName{Namespace: k.namespace, Name: job}, &j); err != nil {
			return err
		}
		before := j.DeepCopy()
		metav1.SetMetaDataLabel(&j.ObjectMeta, maintenance.LabelThenRestore, state)
		if reason != "" {
			metav1.SetMetaDataAnnotation(&j.ObjectMeta, maintenance.AnnotationThenRestoreReason, reason)
		}
		if _, uploading := j.Labels[maintenance.LabelArchivePending]; !uploading {
			j.Spec.TTLSecondsAfterFinished = new(maintenance.TTLAfter(&j, time.Now(), maintenance.JobHistory))
		}
		return k.c.Patch(ctx, &j, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	})
}

func jobOutcome(j *batchv1.Job) (AsyncJob, bool) {
	kind := ""
	switch j.Labels[jobManagedByLabel] {
	case jobManagedByBackup:
		kind = "backup"
	case jobManagedByRestore:
		kind = "restore"
	case jobManagedByExport:
		// Unknown export modes conservatively count as world exports that hold the volume.
		switch j.Labels[maintenance.LabelExportMode] {
		case maintenance.ExportModeBackup:
			kind = "export_backup"
		case maintenance.ExportModeFiles:
			kind = "export_files"
		default:
			kind = "export_world"
		}
	default:
		return AsyncJob{}, false
	}
	aj := AsyncJob{Name: j.Name, Kind: kind, Server: j.Labels[jobServerLabel], State: string(JobStateRunning), StartedAt: j.CreationTimestamp.Time}
	if j.Status.StartTime != nil {
		aj.StartedAt = j.Status.StartTime.Time
	}
	for _, c := range j.Status.Conditions {
		switch {
		case c.Type == batchv1.JobComplete && j.Labels[maintenance.LabelArchivePending] == "true":
			// The backup exists only once its uploaded archive is recorded.
		case c.Type == batchv1.JobComplete && c.Status == corev1.ConditionTrue:
			aj.State = string(JobStateSucceeded)
			aj.FinishedAt = c.LastTransitionTime.Time
		case c.Type == batchv1.JobFailed && c.Status == corev1.ConditionTrue:
			aj.State = string(JobStateFailed)
			aj.FinishedAt = c.LastTransitionTime.Time
			aj.Message = c.Message
			if aj.Message == "" {
				aj.Message = c.Reason
			}
		}
	}
	return aj, true
}
