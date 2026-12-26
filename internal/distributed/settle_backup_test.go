package distributed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/maintenance"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Kubernetes adds SuccessCriteriaMet to a successful Job before Complete.
func TestBackupIsKeptWhileItsJobIsNotYetComplete(t *testing.T) {
	ctx := context.Background()
	deleted := false
	archive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleted = true
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(archivetransfer.Receipt{Ref: archiveRef, SHA256: recordedDigest, Size: 1})
	}))
	t.Cleanup(archive.Close)

	m := worldLossManager(t, corev1.ConditionTrue)
	m.Archive = archivetransfer.Client{URL: archive.URL, Root: "/backups", Key: strings.Repeat("k", 32)}
	var recorded []string
	m.Record = func(_ context.Context, b Backup) error {
		recorded = append(recorded, b.ID)
		return nil
	}
	pending, err := json.Marshal(pendingBackup{
		Ticket: archivetransfer.Ticket{ID: "bk-1", Server: "survival", Ref: archiveRef, Limit: 1024},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Client.Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name: "backup-survival-1", Namespace: m.Namespace,
			Labels:      map[string]string{maintenance.LabelArchivePending: "true"},
			Annotations: map[string]string{archivetransfer.Annotation: string(pending)},
		},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{
			{Type: batchv1.JobSuccessCriteriaMet, Status: corev1.ConditionTrue},
		}},
	}); err != nil {
		t.Fatalf("create Job: %v", err)
	}

	if err := m.SettleBackups(ctx); err != nil {
		t.Fatalf("SettleBackups: %v", err)
	}
	if deleted || len(recorded) != 1 || recorded[0] != "bk-1" {
		t.Fatalf("deleted = %v, recorded = %v; want the archive kept and bk-1 recorded once", deleted, recorded)
	}
}

// A recorded backup replaces an older one, so the copy of a running server must be known to be intact first.
func TestCopyOfARunningServerIsRecordedOnlyOnceConfirmed(t *testing.T) {
	for name, confirmed := range map[string]bool{"confirmed": true, "never confirmed": false} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			m, _ := restorableManager(t)
			var recorded []string
			m.Record = func(_ context.Context, b Backup) error {
				recorded = append(recorded, b.Server)
				return nil
			}
			freeze := func(value string) {
				t.Helper()
				var ms v1alpha1.MinecraftServer
				if err := m.Client.Get(ctx, client.ObjectKey{Namespace: m.Namespace, Name: "survival"}, &ms); err != nil {
					t.Fatal(err)
				}
				ms.Annotations = map[string]string{v1alpha1.AnnotationLiveBackup: value}
				if err := m.Client.Update(ctx, &ms); err != nil {
					t.Fatal(err)
				}
			}
			settle := func() {
				t.Helper()
				if err := m.SettleBackups(ctx); err != nil {
					t.Fatalf("SettleBackups: %v", err)
				}
			}

			freeze(`{"job":"backup-survival-1"}`)
			if err := m.CreateBackupJob(ctx, backupjob.JobParams{Server: "survival", JobName: "backup-survival-1", Live: true}); err != nil {
				t.Fatalf("CreateBackupJob: %v", err)
			}
			job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: m.Namespace, Name: "backup-survival-1"}}
			archive := uploadArchive(t, m, job)
			settle()
			if _, err := os.Stat(archive); err != nil || len(recorded) != 0 {
				t.Fatalf("recorded = %v, archive = %v; want the unconfirmed archive kept and not recorded", recorded, err)
			}

			if confirmed {
				label := client.RawPatch(types.MergePatchType, []byte(`{"metadata":{"labels":{"`+maintenance.LabelWorldCopied+`":"true"}}}`))
				if err := m.Client.Patch(ctx, job, label); err != nil {
					t.Fatal(err)
				}
			}
			freeze("")
			settle()
			settle()
			_, err := os.Stat(archive)
			if kept := err == nil; kept != confirmed || (len(recorded) == 1) != confirmed {
				t.Fatalf("recorded = %v, archive kept = %v; want both only for a confirmed copy", recorded, kept)
			}
			if err := m.Client.Get(ctx, client.ObjectKeyFromObject(job), job); err != nil {
				t.Fatal(err)
			}
			if dropped := job.Annotations[maintenance.AnnotationBackupDropped] != ""; dropped == confirmed {
				t.Errorf("annotations = %v; want a Job without a backup to say so", job.Annotations)
			}
		})
	}
}

// uploadArchive stores the archive and the receipt that the ticket of the Job names, completes the Job and returns the archive's path.
func uploadArchive(t *testing.T, m *Manager, job *batchv1.Job) string {
	t.Helper()
	ctx := context.Background()
	if err := m.Client.Get(ctx, client.ObjectKeyFromObject(job), job); err != nil {
		t.Fatal(err)
	}
	var p pendingBackup
	if err := json.Unmarshal([]byte(job.Annotations[archivetransfer.Annotation]), &p); err != nil {
		t.Fatal(err)
	}
	receipt, err := json.Marshal(archivetransfer.Receipt{Ref: p.Ticket.Ref, SHA256: recordedDigest, Size: 1})
	if err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(m.Archive.Root, ".transfers")
	if err := os.MkdirAll(journal, 0o700); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string][]byte{p.Ticket.Ref: []byte("x"), filepath.Join(journal, p.Ticket.ID+".json"): receipt} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	if err := m.Client.Status().Update(ctx, job); err != nil {
		t.Fatal(err)
	}
	return p.Ticket.Ref
}

func TestSafetySnapshotDoesNotExpireBeforeItsRestoreIsSettled(t *testing.T) {
	ctx := context.Background()
	m, ref := restorableManager(t)
	pending, err := json.Marshal(pendingBackup{Ticket: archivetransfer.Ticket{ID: strings.Repeat("d", 32), Server: "survival", Ref: ref, Limit: 1024}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name: "backup-survival-1", Namespace: m.Namespace,
			Labels: map[string]string{
				maintenance.LabelServer: "survival", maintenance.LabelManagedBy: "felis-backup",
				maintenance.LabelArchivePending: "true", maintenance.LabelThenRestore: maintenance.ThenRestorePending,
			},
			Annotations: map[string]string{archivetransfer.Annotation: string(pending)},
		},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}},
	}
	if err := m.Client.Create(ctx, snapshot); err != nil {
		t.Fatalf("create Job: %v", err)
	}
	if err := m.SettleBackups(ctx); err != nil {
		t.Fatalf("SettleBackups: %v", err)
	}
	if err := m.Client.Get(ctx, client.ObjectKeyFromObject(snapshot), snapshot); err != nil {
		t.Fatalf("get Job: %v", err)
	}
	if _, unsettled := snapshot.Labels[maintenance.LabelArchivePending]; unsettled || snapshot.Spec.TTLSecondsAfterFinished != nil {
		t.Fatalf("labels = %v, lifetime = %v; want a settled upload without a lifetime", snapshot.Labels, snapshot.Spec.TTLSecondsAfterFinished)
	}
}
