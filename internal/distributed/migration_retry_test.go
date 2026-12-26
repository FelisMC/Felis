package distributed

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/placement"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const (
	sourceWorld = "world-survival"
	targetWorld = "world-survival-m1"
)

func readyWorker(name string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{
			placement.LabelRole: placement.RoleWorker, placement.LabelIdentity: name, placement.LabelApproved: "true",
			corev1.LabelHostname: name,
		}},
		Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}},
	}
}

// migrationWithDamagedArchive fails a migration from w1 to w2; every archive reads as damaged until the pointer holds an intact receipt.
func migrationWithDamagedArchive(t *testing.T) (*Manager, Operation, *atomic.Pointer[archivetransfer.Receipt]) {
	t.Helper()
	ctx := context.Background()
	var intact atomic.Pointer[archivetransfer.Receipt]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rec := intact.Load()
		if rec == nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		_ = json.NewEncoder(w).Encode(rec)
	}))
	t.Cleanup(srv.Close)

	server := &v1alpha1.MinecraftServer{
		ObjectMeta: metav1.ObjectMeta{Name: "survival", Namespace: "minecraft"},
		Spec: v1alpha1.MinecraftServerSpec{
			NodeName: "w1", DesiredState: v1alpha1.DesiredStopped, Storage: v1alpha1.StorageSpec{ClaimName: sourceWorld},
		},
		Status: v1alpha1.MinecraftServerStatus{Phase: v1alpha1.PhaseStopped},
	}
	c := fake.NewClientBuilder().WithScheme(clusterScheme(t)).WithObjects(
		readyWorker("w1"), readyWorker("w2"), server,
		&corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: sourceWorld, Namespace: "minecraft"},
			Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: "pv-w1"},
		},
		&corev1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: "pv-w1"},
			Spec: corev1.PersistentVolumeSpec{NodeAffinity: &corev1.VolumeNodeAffinity{Required: &corev1.NodeSelector{
				NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchExpressions: []corev1.NodeSelectorRequirement{{
					Key: corev1.LabelHostname, Operator: corev1.NodeSelectorOpIn, Values: []string{"w1"},
				}}}},
			}}},
		},
	).Build()
	m := &Manager{
		Client: c, Namespace: "minecraft", Controller: "main", Image: "felis:test",
		Archive: archivetransfer.Client{URL: srv.URL, Root: "/backups", Key: strings.Repeat("k", 32)},
		Record:  func(context.Context, Backup) error { return nil },
	}

	if err := c.Get(ctx, client.ObjectKeyFromObject(server), server); err != nil {
		t.Fatalf("get server: %v", err)
	}
	op := Operation{
		ID: strings.Repeat("c", 32), Server: "survival", State: OpStateRestoring, Stage: OpStateRestoring,
		SourceNode: "w1", TargetNode: "w2", SourcePVC: sourceWorld, TargetPVC: targetWorld,
		Backup:  archivetransfer.Receipt{Ref: archiveRef, SHA256: recordedDigest, Size: 1},
		Started: time.Now().UTC(),
	}
	if err := m.save(ctx, server, op, true); err != nil {
		t.Fatalf("save migration: %v", err)
	}
	reconcileMigration(t, m)
	op, err := m.Migration(ctx, "survival", op.ID)
	if err != nil || op.State != OpStateFailed {
		t.Fatalf("migration = %+v, %v; want it failed", op, err)
	}
	return m, op, &intact
}

func reconcileMigration(t *testing.T, m *Manager) {
	t.Helper()
	if err := m.ReconcileMigrations(context.Background()); err != nil {
		t.Fatalf("ReconcileMigrations: %v", err)
	}
}

// onlyActiveJob returns the one Job that has not completed.
func onlyActiveJob(t *testing.T, m *Manager) *batchv1.Job {
	t.Helper()
	var jobs batchv1.JobList
	if err := m.Client.List(context.Background(), &jobs, client.InNamespace(m.Namespace)); err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	active := slices.DeleteFunc(jobs.Items, func(j batchv1.Job) bool { return jobSucceeded(&j) })
	if len(active) != 1 {
		t.Fatalf("active jobs = %d, want 1", len(active))
	}
	return &active[0]
}

func mountedClaims(j *batchv1.Job) []corev1.PersistentVolumeClaimVolumeSource {
	var out []corev1.PersistentVolumeClaimVolumeSource
	for _, v := range j.Spec.Template.Spec.Volumes {
		if v.PersistentVolumeClaim != nil {
			out = append(out, *v.PersistentVolumeClaim)
		}
	}
	return out
}

func requireSourceWorld(t *testing.T, m *Manager) {
	t.Helper()
	var pvc corev1.PersistentVolumeClaim
	if err := m.Client.Get(context.Background(), types.NamespacedName{Namespace: m.Namespace, Name: sourceWorld}, &pvc); err != nil {
		t.Fatalf("source world: %v", err)
	}
	if pvc.Spec.VolumeName != "pv-w1" {
		t.Fatalf("source world is on volume %q, want pv-w1", pvc.Spec.VolumeName)
	}
}

func TestMigrationRetryArchivesTheSourceWorldAgain(t *testing.T) {
	ctx := context.Background()
	m, op, intact := migrationWithDamagedArchive(t)
	if _, err := m.RetryMigration(ctx, "survival", op.ID); err != nil {
		t.Fatalf("RetryMigration: %v", err)
	}
	reconcileMigration(t, m)

	upload := onlyActiveJob(t, m)
	if got, want := mountedClaims(upload), []corev1.PersistentVolumeClaimVolumeSource{{ClaimName: sourceWorld, ReadOnly: true}}; !slices.Equal(got, want) {
		t.Errorf("claims of the first Job after the retry = %+v, want %+v", got, want)
	}
	if node := upload.Spec.Template.Spec.NodeSelector[placement.LabelIdentity]; node != "w1" {
		t.Errorf("that Job runs on %q, want w1", node)
	}

	var ticket archivetransfer.Ticket
	if err := json.Unmarshal([]byte(upload.Annotations[archivetransfer.Annotation]), &ticket); err != nil {
		t.Fatalf("ticket: %v", err)
	}
	intact.Store(&archivetransfer.Receipt{Ref: ticket.Ref, SHA256: otherDigest, Size: 1})
	upload.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	if err := m.Client.Status().Update(ctx, upload); err != nil {
		t.Fatalf("complete the upload: %v", err)
	}
	// The first pass takes the new archive, the second one starts the restore.
	reconcileMigration(t, m)
	reconcileMigration(t, m)

	if got, want := mountedClaims(onlyActiveJob(t, m)), []corev1.PersistentVolumeClaimVolumeSource{{ClaimName: targetWorld}}; !slices.Equal(got, want) {
		t.Errorf("claims of the restore = %+v, want %+v", got, want)
	}
	requireSourceWorld(t, m)
}

func TestMigrationRetryNeedsAReachableSourceWorld(t *testing.T) {
	ctx := context.Background()
	m, op, _ := migrationWithDamagedArchive(t)
	var node corev1.Node
	if err := m.Client.Get(ctx, types.NamespacedName{Name: "w1"}, &node); err != nil {
		t.Fatalf("get w1: %v", err)
	}
	node.Status.Conditions[0].Status = corev1.ConditionUnknown
	if err := m.Client.Status().Update(ctx, &node); err != nil {
		t.Fatalf("lose w1: %v", err)
	}

	if _, err := m.RetryMigration(ctx, "survival", op.ID); !errors.Is(err, ErrArchiveDamaged) {
		t.Fatalf("RetryMigration = %v, want ErrArchiveDamaged", err)
	}
	if _, err := m.AbortMigration(ctx, "survival", op.ID); err != nil {
		t.Fatalf("AbortMigration: %v", err)
	}
	requireSourceWorld(t, m)
	requireServerOnSourceWorld(t, m)
}

func requireServerOnSourceWorld(t *testing.T, m *Manager) {
	t.Helper()
	s := survival(t, m)
	if s.WorldPVC() != sourceWorld || s.Spec.NodeName != "w1" {
		t.Errorf("server uses %s on %s, want %s on w1", s.WorldPVC(), s.Spec.NodeName, sourceWorld)
	}
}

func survival(t *testing.T, m *Manager) *v1alpha1.MinecraftServer {
	t.Helper()
	var s v1alpha1.MinecraftServer
	if err := m.Client.Get(context.Background(), types.NamespacedName{Namespace: m.Namespace, Name: "survival"}, &s); err != nil {
		t.Fatalf("get server: %v", err)
	}
	return &s
}

func targetVolumeOf(t *testing.T, m *Manager) *corev1.PersistentVolumeClaim {
	t.Helper()
	var pvc corev1.PersistentVolumeClaim
	if err := m.Client.Get(context.Background(), types.NamespacedName{Namespace: m.Namespace, Name: targetWorld}, &pvc); err != nil {
		t.Fatalf("target volume: %v", err)
	}
	return &pvc
}

func TestServerNeverSwitchesToAVolumeThatIsBeingDeleted(t *testing.T) {
	ctx := context.Background()
	m, op, _ := migrationWithDamagedArchive(t)
	pvc := targetVolumeOf(t, m)
	pvc.Finalizers = []string{"kubernetes.io/pvc-protection"}
	if err := m.Client.Update(ctx, pvc); err != nil {
		t.Fatalf("protect the target volume: %v", err)
	}
	if err := m.Client.Delete(ctx, pvc); err != nil {
		t.Fatalf("delete the target volume: %v", err)
	}
	op.State, op.Stage, op.Error = OpStateSwitching, OpStateSwitching, ""
	if err := m.save(ctx, survival(t, m), op, true); err != nil {
		t.Fatalf("save migration: %v", err)
	}

	reconcileMigration(t, m)

	requireServerOnSourceWorld(t, m)
	requireSourceWorld(t, m)
}

func TestMigrationRetryWaitsForThePodThatStillWritesTheTargetWorld(t *testing.T) {
	ctx := context.Background()
	m, op, _ := migrationWithDamagedArchive(t)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "restore", Namespace: m.Namespace, Labels: map[string]string{
			v1alpha1.LabelServer: "survival", MigrationAnnotation: op.ID,
		}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	if err := m.Client.Create(ctx, pod); err != nil {
		t.Fatalf("create the Pod: %v", err)
	}
	if _, err := m.RetryMigration(ctx, "survival", op.ID); !errors.Is(err, ErrAttemptEnding) {
		t.Fatalf("RetryMigration beside the running Pod = %v, want ErrAttemptEnding", err)
	}
	if err := m.Client.Delete(ctx, pod); err != nil {
		t.Fatalf("delete the Pod: %v", err)
	}
	if _, err := m.RetryMigration(ctx, "survival", op.ID); err != nil {
		t.Fatalf("RetryMigration after the Pod ended: %v", err)
	}
}

func TestAbandonedMigrationReleasesTheServerWhenItsCopyCannotBeDeletedYet(t *testing.T) {
	ctx := context.Background()
	m, op, _ := migrationWithDamagedArchive(t)
	kubernetes := m.Client
	m.Client = interceptor.NewClient(kubernetes.(client.WithWatch), interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, o client.Object, opts ...client.DeleteOption) error {
			if _, ok := o.(*corev1.PersistentVolumeClaim); ok {
				return context.DeadlineExceeded
			}
			return c.Delete(ctx, o, opts...)
		},
	})
	if _, err := m.AbortMigration(ctx, "survival", op.ID); err != nil {
		t.Fatalf("AbortMigration: %v", err)
	}
	if lock := survival(t, m).Annotations[maintenance.Annotation]; lock != "" {
		t.Errorf("the world is still locked: %s", lock)
	}
	requireServerOnSourceWorld(t, m)

	m.Client = kubernetes
	reconcileMigration(t, m)
	var pvc corev1.PersistentVolumeClaim
	if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: targetWorld}, &pvc); !apierrors.IsNotFound(err) {
		t.Errorf("target volume after the next pass: %v, want it deleted", err)
	}
	requireSourceWorld(t, m)
}
