package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/restore"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var lockNow = time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)

func stoppedServer() *v1alpha1.MinecraftServer {
	return &v1alpha1.MinecraftServer{
		ObjectMeta: metav1.ObjectMeta{Name: "survival", Namespace: "minecraft"},
		Spec:       v1alpha1.MinecraftServerSpec{DesiredState: v1alpha1.DesiredStopped},
		Status:     v1alpha1.MinecraftServerStatus{Phase: v1alpha1.PhaseStopped},
	}
}

func lockCluster(t *testing.T, objs ...client.Object) (*K8sCluster, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithStatusSubresource(&v1alpha1.MinecraftServer{}).Build()
	k := NewK8sCluster(c, "minecraft")
	k.now = func() time.Time { return lockNow }
	return k, c
}

func runningRestore(t *testing.T) *batchv1.Job {
	t.Helper()
	j, err := restore.RestoreJob(restore.JobParams{
		Server: "survival", WorldPVC: "world-survival-0", BackupPVC: "felis-backups",
		BackupRef: "/backups/survival/a.tar.gz", ArchiveStore: "tarLocal",
		Namespace: "minecraft", ServiceAccount: "felis-restore", Image: "felis:1",
		BackupRoot: "/backups", WorldsRoot: "/world", Deadline: time.Minute,
		CPULimit: "1", MemLimit: "1Gi", TTLAfterFinished: time.Minute,
	})
	if err != nil {
		t.Fatalf("RestoreJob: %v", err)
	}
	return j
}

func annotations(t *testing.T, c client.Client) (map[string]string, v1alpha1.DesiredState) {
	t.Helper()
	var ms v1alpha1.MinecraftServer
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "minecraft", Name: "survival"}, &ms); err != nil {
		t.Fatalf("get: %v", err)
	}
	return ms.Annotations, ms.Spec.DesiredState
}

func TestAnAssignmentHoldsTheWorldOfAServerThatIsUp(t *testing.T) {
	ctx := context.Background()
	server := stoppedServer()
	server.Spec.DesiredState, server.Status.Phase, server.Status.Ready = v1alpha1.DesiredRunning, v1alpha1.PhaseRunning, true
	server.Annotations = map[string]string{v1alpha1.AnnotationRestart: "1"}
	k, _ := lockCluster(t, server)

	lock, err := k.AcquireMaintenance(ctx, "survival", maintenance.KindAssignment)
	if err != nil {
		t.Fatalf("hold a running server for its new owner: %v", err)
	}
	if err := k.CheckFileAccess(ctx, "survival"); !errors.Is(err, ErrMaintenanceInProgress) {
		t.Fatalf("a file write during the change of owner: %v, want ErrMaintenanceInProgress", err)
	}
	if err := k.ReleaseMaintenance(ctx, "survival", lock); err != nil {
		t.Fatal(err)
	}
	if err := k.CheckFileAccess(ctx, "survival"); err != nil {
		t.Fatalf("a file write after the change of owner: %v", err)
	}

	labeled := func(labels map[string]string) *batchv1.Job {
		labels[maintenance.LabelServer] = "survival"
		return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "world-job", Namespace: "minecraft", Labels: labels}}
	}
	for name, job := range map[string]*batchv1.Job{
		"restore": runningRestore(t),
		"file write of the former owner": labeled(map[string]string{
			maintenance.LabelManagedBy: "felis-files", maintenance.LabelFilesMode: "write"}),
		"backup that a restore follows": labeled(map[string]string{
			maintenance.LabelManagedBy: "felis-backup", maintenance.LabelThenRestore: maintenance.ThenRestorePending}),
	} {
		k, _ := lockCluster(t, server.DeepCopy(), job)
		if _, err := k.AcquireMaintenance(ctx, "survival", maintenance.KindAssignment); !errors.Is(err, ErrMaintenanceInProgress) {
			t.Errorf("assignment during a %s: %v, want ErrMaintenanceInProgress", name, err)
		}
	}
}

func TestANewServerTakesFilesBeforeTheOperatorHasSeenIt(t *testing.T) {
	ctx := context.Background()
	server := stoppedServer()
	server.Status = v1alpha1.MinecraftServerStatus{}
	k, _ := lockCluster(t, server)
	info, err := k.GetServer(ctx, "survival")
	if err != nil || !fullyStopped(*info) {
		t.Errorf("a server that has never run counts as %+v, %v", info, err)
	}
	if _, err := k.AcquireMaintenance(ctx, "survival", maintenance.KindFileWrite); err != nil {
		t.Errorf("a file write: %v", err)
	}
}

func TestAWorldWaitsForTheRemovalOfTheOldVolume(t *testing.T) {
	ctx := context.Background()
	volume := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Name: "world-survival-0", Namespace: "minecraft", Finalizers: []string{"kubernetes.io/pvc-protection"},
	}}
	k, c := lockCluster(t, stoppedServer(), volume)
	if err := c.Delete(ctx, volume); err != nil {
		t.Fatal(err)
	}
	if err := k.EnsureWorldVolume(ctx, "survival"); !errors.Is(err, ErrNotStopped) {
		t.Fatalf("a volume that is being removed: %v, want ErrNotStopped", err)
	}

	if err := c.Get(ctx, client.ObjectKeyFromObject(volume), volume); err != nil {
		t.Fatal(err)
	}
	volume.Finalizers = nil
	if err := c.Update(ctx, volume); err != nil {
		t.Fatal(err)
	}
	if err := k.EnsureWorldVolume(ctx, "survival"); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(volume), &corev1.PersistentVolumeClaim{}); err != nil {
		t.Fatalf("the new volume: %v", err)
	}
}

func TestReleaseMaintenanceKeepsANewerLock(t *testing.T) {
	ctx := context.Background()
	k, c := lockCluster(t, stoppedServer())
	acquire := func(kind string) string {
		t.Helper()
		lock, err := k.AcquireMaintenance(ctx, "survival", kind)
		if err != nil {
			t.Fatalf("acquire %s: %v", kind, err)
		}
		return lock
	}

	expired := acquire(maintenance.KindFileWrite)
	k.now = func() time.Time { return lockNow.Add(maintenance.Grace + time.Second) }
	current := acquire(maintenance.KindRestore)

	if err := k.ReleaseMaintenance(ctx, "survival", expired); err != nil {
		t.Fatalf("release the expired lock: %v", err)
	}
	if _, err := k.AcquireMaintenance(ctx, "survival", maintenance.KindBackup); !errors.Is(err, ErrMaintenanceInProgress) {
		t.Fatalf("acquire while the restore holds the world: %v, want ErrMaintenanceInProgress", err)
	}

	if err := k.ReleaseMaintenance(ctx, "survival", current); err != nil {
		t.Fatalf("release the current lock: %v", err)
	}
	if held, _ := annotations(t, c); held[maintenance.Annotation] != "" {
		t.Fatalf("lock after its own release = %q, want none", held[maintenance.Annotation])
	}
}
