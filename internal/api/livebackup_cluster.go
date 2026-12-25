package api

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/maintenance"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// LiveFreeze persists in AnnotationLiveBackup so the API can restore saving after a restart.
type LiveFreeze struct {
	Server string `json:"-"`
	// Job is empty until creation.
	Job     string    `json:"job,omitempty"`
	Started time.Time `json:"started"`
	// PodUID and Restarts identify the frozen game process; a changed process invalidates unfinished copies.
	PodUID   string `json:"podUID"`
	Restarts int32  `json:"restarts"`
	// WasOff preserves an owner's preexisting save-off state during thaw.
	WasOff bool `json:"wasOff,omitempty"`
}

type LiveProgress struct {
	// PodUID is empty when the game pod is gone.
	PodUID                              string
	Restarts                            int32
	JobExists, StagingDone, JobFinished bool
}

type LiveBackupCluster interface {
	// AcquireLiveBackup atomically records the freeze and locks the ready, running world's checked resourceVersion.
	AcquireLiveBackup(ctx context.Context, name string) (LiveFreeze, error)
	// SaveLiveBackup hands the volume hold from the admission lock to the recorded Job, unless the freeze was lifted meanwhile.
	SaveLiveBackup(ctx context.Context, f LiveFreeze) error
	ClearLiveBackup(ctx context.Context, name string) error
	ListLiveBackups(ctx context.Context) ([]LiveFreeze, error)
	LiveBackupProgress(ctx context.Context, f LiveFreeze) (LiveProgress, error)
	// DeleteLiveBackupJob deletes every Job still copying the server's world when job is empty.
	DeleteLiveBackupJob(ctx context.Context, name, job string) error
	// DropLiveBackupJob ends an unfinished copy and keeps its Job as failed with the cause.
	DropLiveBackupJob(ctx context.Context, job, cause string) error
	// ReleaseLiveBackupWorld stops a Job that has finished copying from holding the world while it archives.
	ReleaseLiveBackupWorld(ctx context.Context, job string) error
}

var ErrNotRunning = errors.New("server is not running")

func (k *K8sCluster) AcquireLiveBackup(ctx context.Context, name string) (LiveFreeze, error) {
	if err := k.checkNodeMaintenance(ctx); err != nil {
		return LiveFreeze{}, err
	}
	var f LiveFreeze
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ms v1alpha1.MinecraftServer
		if err := k.getServer(ctx, name, &ms); err != nil {
			return err
		}
		if ms.Spec.DesiredState != v1alpha1.DesiredRunning || !ms.Status.Ready || ms.Status.Phase != v1alpha1.PhaseRunning {
			return ErrNotRunning
		}
		if stuckFreeze(ms.Annotations[v1alpha1.AnnotationLiveBackup], k.clock()) {
			return errLiveBackupConsole
		}
		if ms.Annotations[v1alpha1.AnnotationRestart] != "" || ms.Annotations[v1alpha1.AnnotationLiveBackup] != "" {
			return ErrMaintenanceInProgress
		}
		holder, held, err := k.maintenanceHolder(ctx, &ms)
		if err != nil {
			return err
		}
		if held {
			return &MaintenanceBusyError{Kind: holder}
		}
		pod, err := k.gamePod(ctx, name)
		if err != nil {
			return err
		}
		if pod == nil || pod.Status.Phase != corev1.PodRunning {
			return ErrNotRunning
		}
		f = LiveFreeze{Server: name, Started: k.clock().UTC(), PodUID: string(pod.UID), Restarts: podRestarts(pod)}
		raw, err := json.Marshal(f)
		if err != nil {
			return err
		}
		patch := client.MergeFromWithOptions(ms.DeepCopy(), client.MergeFromWithOptimisticLock{})
		if ms.Annotations == nil {
			ms.Annotations = map[string]string{}
		}
		ms.Annotations[maintenance.Annotation] = maintenance.LockValue(maintenance.KindBackup, k.clock())
		ms.Annotations[v1alpha1.AnnotationLiveBackup] = string(raw)
		return k.c.Patch(ctx, &ms, patch)
	})
	return f, err
}

// stuckFreeze reports a freeze without a Job that is at least liveStuckAfter old.
func stuckFreeze(raw string, now time.Time) bool {
	var f LiveFreeze
	return json.Unmarshal([]byte(raw), &f) == nil && f.Job == "" && now.Sub(f.Started) >= liveStuckAfter
}

func (k *K8sCluster) SaveLiveBackup(ctx context.Context, f LiveFreeze) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ms v1alpha1.MinecraftServer
		if err := k.getServer(ctx, f.Server, &ms); err != nil {
			return err
		}
		var held LiveFreeze
		if err := json.Unmarshal([]byte(ms.Annotations[v1alpha1.AnnotationLiveBackup]), &held); err != nil || !held.Started.Equal(f.Started) {
			return errLiveBackupConsole
		}
		raw, err := json.Marshal(f)
		if err != nil {
			return err
		}
		patch := client.MergeFromWithOptions(ms.DeepCopy(), client.MergeFromWithOptimisticLock{})
		ms.Annotations[v1alpha1.AnnotationLiveBackup] = string(raw)
		delete(ms.Annotations, maintenance.Annotation)
		return k.c.Patch(ctx, &ms, patch)
	})
}

func (k *K8sCluster) ClearLiveBackup(ctx context.Context, name string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ms v1alpha1.MinecraftServer
		if err := k.getServer(ctx, name, &ms); err != nil {
			return err
		}
		lock := ms.Annotations[maintenance.Annotation]
		ours := lock != "" && maintenance.LockKind(lock) == maintenance.KindBackup
		if ms.Annotations[v1alpha1.AnnotationLiveBackup] == "" && !ours {
			return nil
		}
		patch := client.MergeFrom(ms.DeepCopy())
		delete(ms.Annotations, v1alpha1.AnnotationLiveBackup)
		if ours {
			delete(ms.Annotations, maintenance.Annotation)
		}
		return k.c.Patch(ctx, &ms, patch)
	})
}

func (k *K8sCluster) ListLiveBackups(ctx context.Context) ([]LiveFreeze, error) {
	var list v1alpha1.MinecraftServerList
	if err := k.c.List(ctx, &list, client.InNamespace(k.namespace)); err != nil {
		return nil, err
	}
	var out []LiveFreeze
	for _, ms := range list.Items {
		raw := ms.Annotations[v1alpha1.AnnotationLiveBackup]
		if raw == "" {
			continue
		}
		var f LiveFreeze
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			// Treat unreadable state as a freeze without a recorded Job so recovery thaws it.
			f = LiveFreeze{}
		}
		f.Server = ms.Name
		out = append(out, f)
	}
	return out, nil
}

func (k *K8sCluster) LiveBackupProgress(ctx context.Context, f LiveFreeze) (LiveProgress, error) {
	var p LiveProgress
	pod, err := k.gamePod(ctx, f.Server)
	if err != nil {
		return p, err
	}
	if pod != nil && pod.DeletionTimestamp == nil {
		p.PodUID, p.Restarts = string(pod.UID), podRestarts(pod)
	}
	if f.Job == "" {
		return p, nil
	}
	var job batchv1.Job
	switch err := k.c.Get(ctx, client.ObjectKey{Namespace: k.namespace, Name: f.Job}, &job); {
	case apierrors.IsNotFound(err):
		return p, nil
	case err != nil:
		return p, err
	}
	p.JobExists = true
	p.JobFinished = maintenance.JobFinished(&job)
	var pods corev1.PodList
	if err := k.c.List(ctx, &pods, client.InNamespace(k.namespace), client.MatchingLabels{"job-name": f.Job}); err != nil {
		return p, err
	}
	for _, jp := range pods.Items {
		for _, s := range jp.Status.InitContainerStatuses {
			if s.Name == backupjob.StageContainer && s.State.Terminated != nil {
				p.StagingDone = true
			}
		}
	}
	return p, nil
}

func (k *K8sCluster) DeleteLiveBackupJob(ctx context.Context, name, job string) error {
	var jobs batchv1.JobList
	if err := k.c.List(ctx, &jobs, client.InNamespace(k.namespace), client.MatchingLabels{
		backupjob.LabelServer: name, backupjob.LabelLive: "true",
	}); err != nil {
		return err
	}
	background := client.PropagationPolicy("Background")
	for i := range jobs.Items {
		j := &jobs.Items[i]
		if job != "" && j.Name != job {
			continue
		}
		if job == "" && (maintenance.JobFinished(j) || j.Labels[maintenance.LabelWorldCopied] == "true") {
			continue
		}
		if err := k.c.Delete(ctx, j, background); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}

func (k *K8sCluster) DropLiveBackupJob(ctx context.Context, job, cause string) error {
	return k.patchJob(ctx, job, map[string]any{
		"metadata": map[string]any{
			"labels":      map[string]string{maintenance.LabelWorldCopied: "true"},
			"annotations": map[string]string{maintenance.AnnotationBackupDropped: cause},
		},
		"spec": map[string]any{"activeDeadlineSeconds": 1},
	})
}

func (k *K8sCluster) ReleaseLiveBackupWorld(ctx context.Context, job string) error {
	return k.patchJob(ctx, job, map[string]any{
		"metadata": map[string]any{"labels": map[string]string{maintenance.LabelWorldCopied: "true"}},
	})
}

func (k *K8sCluster) patchJob(ctx context.Context, job string, change map[string]any) error {
	patch, err := json.Marshal(change)
	if err != nil {
		return err
	}
	obj := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: k.namespace, Name: job}}
	return client.IgnoreNotFound(k.c.Patch(ctx, obj, client.RawPatch(types.MergePatchType, patch)))
}

// gamePod returns nil when the server has no pod.
func (k *K8sCluster) gamePod(ctx context.Context, name string) (*corev1.Pod, error) {
	var pods corev1.PodList
	if err := k.c.List(ctx, &pods, client.InNamespace(k.namespace), client.MatchingLabels{
		v1alpha1.LabelServer: name, v1alpha1.LabelComponent: gamePodComponent,
	}); err != nil {
		return nil, err
	}
	if len(pods.Items) == 0 {
		return nil, nil
	}
	return &pods.Items[0], nil
}

func podRestarts(p *corev1.Pod) int32 {
	var n int32
	for _, s := range p.Status.ContainerStatuses {
		n += s.RestartCount
	}
	return n
}
