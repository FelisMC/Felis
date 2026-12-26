package api

import (
	"context"
	"errors"
	"log"
	"net/http"

	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/maintenance"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const ExitCorruptArchive = maintenance.ExitCorruptArchive

// CorruptBackupRefs lists the archives that the restore and export Jobs still in the cluster found damaged.
func (k *K8sJobStatus) CorruptBackupRefs(ctx context.Context) ([]string, error) {
	var refs []string
	for _, kind := range []string{jobManagedByRestore, jobManagedByExport} {
		managed := []client.ListOption{client.InNamespace(k.namespace), client.MatchingLabels{jobManagedByLabel: kind}}
		var pods corev1.PodList
		if err := k.c.List(ctx, &pods, managed...); err != nil {
			return nil, err
		}
		damaged := corruptArchiveJobs(pods.Items)
		if len(damaged) == 0 {
			continue
		}
		var jobs batchv1.JobList
		if err := k.c.List(ctx, &jobs, managed...); err != nil {
			return nil, err
		}
		for i := range jobs.Items {
			if ref := jobs.Items[i].Annotations[jobRestoreRefAnnotation]; ref != "" && damaged[jobs.Items[i].UID] {
				refs = append(refs, ref)
			}
		}
	}
	return refs, nil
}

// corruptArchiveJobs returns the UIDs of the Jobs that found their archive damaged.
func corruptArchiveJobs(pods []corev1.Pod) map[types.UID]bool {
	jobs := map[types.UID]bool{}
	for i := range pods {
		owner := metav1.GetControllerOf(&pods[i])
		if owner == nil {
			continue
		}
		for _, cs := range pods[i].Status.ContainerStatuses {
			if t := cs.State.Terminated; t != nil && t.ExitCode == ExitCorruptArchive {
				jobs[owner.UID] = true
			}
		}
	}
	return jobs
}

// condemnArchive records an archive found damaged while its restore was prepared and reports whether err says so.
func (a *API) condemnArchive(ctx context.Context, ref string, err error) bool {
	if !errors.Is(err, backup.ErrCorrupt) {
		return false
	}
	if merr := a.Repo.MarkBackupsCorrupt(ctx, []string{ref}); merr != nil {
		log.Printf("api: record the damaged archive %s: %v", ref, merr)
	}
	return true
}

func (a *API) writeRestoreError(w http.ResponseWriter, r *http.Request, ref string, err error) {
	switch {
	case isRestoreInProgress(err):
		writeError(w, r, newError(http.StatusConflict, "restore_in_progress",
			"a restore is still running on this server's world; retry once it finishes"))
	case a.condemnArchive(r.Context(), ref, err):
		writeError(w, r, newError(http.StatusConflict, "backup_corrupt",
			"this backup did not read back intact and cannot be restored; pick another"))
	case errors.Is(err, distributed.ErrWorldReleased):
		writeError(w, r, newError(http.StatusConflict, "not_stopped", "%v; stop the server and restore the backup again", err))
	default:
		writeLookupError(w, r, err)
	}
}

func (p *PGRepo) MarkBackupsCorrupt(ctx context.Context, refs []string) error {
	_, err := p.db.ExecContext(ctx, `UPDATE world_backups SET corrupt_at = now()
		WHERE backup_ref = ANY($1::text[]) AND status = 'present' AND corrupt_at IS NULL`, refs)
	return err
}
