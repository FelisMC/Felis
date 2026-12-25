package distributed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/maintenance"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
