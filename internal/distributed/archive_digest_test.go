package distributed

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/restore"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const archiveRef = "/backups/survival-1.tar.gz"

var (
	recordedDigest = strings.Repeat("a", 64)
	otherDigest    = strings.Repeat("b", 64)
)

// archiveService finds an archive with the given digest, or a damaged one when it is empty.
func archiveService(t *testing.T, digest string) archivetransfer.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if digest == "" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		_ = json.NewEncoder(w).Encode(archivetransfer.Receipt{Ref: archiveRef, SHA256: digest, Size: 1})
	}))
	t.Cleanup(srv.Close)
	return archivetransfer.Client{URL: srv.URL, Root: "/backups", Key: strings.Repeat("k", 32)}
}

func TestRestoreAfterItsSafetySnapshotRefusesAnotherArchive(t *testing.T) {
	ctx := context.Background()
	m := worldLossManager(t, corev1.ConditionTrue)
	m.Image = "felis:test"
	m.Archive = archiveService(t, otherDigest)
	m.Resolve = func(context.Context, string) (placement.World, error) {
		return placement.World{Claim: "world-survival", Node: "w1"}, nil
	}
	if err := m.CreateBackupJob(ctx, backupjob.JobParams{
		Server: "survival", JobName: "backup-survival-1",
		RestoreRef: archiveRef, RestoreBackupID: "bk-1", RestoreSHA256: recordedDigest,
	}); err != nil {
		t.Fatalf("CreateBackupJob: %v", err)
	}
	var snapshot batchv1.Job
	if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: "backup-survival-1"}, &snapshot); err != nil {
		t.Fatalf("snapshot Job: %v", err)
	}
	err := m.CreateRestoreJob(ctx, restore.JobParams{
		Server: "survival", Namespace: m.Namespace, Image: m.Image,
		BackupRef: snapshot.Annotations[maintenance.AnnotationRestoreRef],
		SHA256:    snapshot.Annotations[maintenance.AnnotationRestoreSHA256],
	})
	if !errors.Is(err, backup.ErrCorrupt) {
		t.Fatalf("CreateRestoreJob = %v, want ErrCorrupt", err)
	}
}

func lostWorkerManager(t *testing.T) *Manager {
	t.Helper()
	lost := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "w1", Labels: map[string]string{placement.LabelRole: placement.RoleWorker}},
		Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionUnknown}}},
	}
	Fence(lost, metav1.Now())
	c := fake.NewClientBuilder().WithScheme(clusterScheme(t)).WithObjects(
		lost,
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "w2", Labels: map[string]string{
				placement.LabelRole: placement.RoleWorker, placement.LabelIdentity: "w2", placement.LabelApproved: "true",
			}},
			Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}},
		},
		&v1alpha1.MinecraftServer{
			ObjectMeta: metav1.ObjectMeta{Name: "survival", Namespace: "minecraft"},
			Spec:       v1alpha1.MinecraftServerSpec{NodeName: "w1", DesiredState: v1alpha1.DesiredStopped},
			Status:     v1alpha1.MinecraftServerStatus{Phase: v1alpha1.PhaseStopped},
		},
	).Build()
	return &Manager{Client: c, Namespace: "minecraft", Controller: "main", Image: "felis:test"}
}

func TestFailoverReportsTheArchiveItCannotRestore(t *testing.T) {
	for name, found := range map[string]string{"damaged": "", "other content": otherDigest} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			m := lostWorkerManager(t)
			m.Archive = archiveService(t, found)
			var damaged []string
			m.Damaged = func(_ context.Context, ref string) error {
				damaged = append(damaged, ref)
				return nil
			}
			if _, err := m.BeginFailover(ctx, "survival", "w2", "usr-1", archivetransfer.Receipt{Ref: archiveRef, SHA256: recordedDigest}); err != nil {
				t.Fatalf("BeginFailover: %v", err)
			}
			// The first pass ends the fencing step, the second one prepares the restore.
			for range 2 {
				if err := m.ReconcileMigrations(ctx); err != nil {
					t.Fatalf("ReconcileMigrations: %v", err)
				}
			}
			op, err := m.Migration(ctx, "survival", "")
			if err != nil || op.State != OpStateFailed {
				t.Fatalf("operation = %+v, %v; want it failed", op, err)
			}
			if !slices.Equal(damaged, []string{archiveRef}) {
				t.Errorf("reported archives = %v, want %s", damaged, archiveRef)
			}
		})
	}
}
