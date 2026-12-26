package distributed

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/restore"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const archiveRef = "/backups/survival-1.tar.gz"

var (
	recordedDigest = strings.Repeat("a", 64)
	otherDigest    = strings.Repeat("b", 64)
)

// archiveStore runs an archive service and returns its client with the path of an archive that holds content, or of a missing one when it is empty.
func archiveStore(t *testing.T, content string) (archivetransfer.Client, string) {
	t.Helper()
	root, key := t.TempDir(), strings.Repeat("k", 32)
	srv := httptest.NewServer(&archivetransfer.Server{Root: root, Key: key})
	t.Cleanup(srv.Close)
	ref := filepath.Join(root, filepath.Base(archiveRef))
	if content != "" {
		if err := os.WriteFile(ref, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return archivetransfer.Client{URL: srv.URL, Root: root, Key: key}, ref
}

// restorableManager keeps the world of the stopped server survival on w2 and the archive ref in its store.
func restorableManager(t *testing.T) (*Manager, string) {
	t.Helper()
	m := lostWorkerManager(t)
	archive, ref := archiveStore(t, "stored bytes")
	m.Archive = archive
	m.Resolve = func(context.Context, string) (placement.World, error) {
		return placement.World{Claim: "world-survival", Node: "w2"}, nil
	}
	return m, ref
}

func TestRestoreAfterItsSafetySnapshotDemandsTheRecordedArchive(t *testing.T) {
	ctx := context.Background()
	m, ref := restorableManager(t)
	if err := m.CreateBackupJob(ctx, backupjob.JobParams{
		Server: "survival", JobName: "backup-survival-1",
		RestoreRef: ref, RestoreBackupID: "bk-1", RestoreSHA256: recordedDigest,
	}); err != nil {
		t.Fatalf("CreateBackupJob: %v", err)
	}
	var snapshot batchv1.Job
	if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: "backup-survival-1"}, &snapshot); err != nil {
		t.Fatalf("snapshot Job: %v", err)
	}
	if err := m.CreateRestoreJob(ctx, restore.JobParams{
		Server: "survival", Namespace: m.Namespace, Image: m.Image,
		BackupRef: snapshot.Annotations[maintenance.AnnotationRestoreRef],
		SHA256:    snapshot.Annotations[maintenance.AnnotationRestoreSHA256],
	}); err != nil {
		t.Fatalf("CreateRestoreJob: %v", err)
	}
	var job batchv1.Job
	if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: restore.RestoreJobName("survival")}, &job); err != nil {
		t.Fatalf("restore Job: %v", err)
	}
	args := job.Spec.Template.Spec.Containers[0].Args
	if i := slices.Index(args, "--sha256"); i < 0 || !slices.Contains(args[i:], recordedDigest) {
		t.Fatalf("restore arguments = %v, want the recorded digest %s", args, recordedDigest)
	}
}

func TestRestoreNeedsAHoldOnAStoppedWorld(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		desired v1alpha1.DesiredState
		lock    string
		want    error
	}{
		"held":                 {v1alpha1.DesiredStopped, maintenance.LockValue(maintenance.KindRestore, now), nil},
		"server started":       {v1alpha1.DesiredRunning, maintenance.LockValue(maintenance.KindRestore, now), ErrWorldReleased},
		"not held":             {v1alpha1.DesiredStopped, "", ErrWorldReleased},
		"held by another task": {v1alpha1.DesiredStopped, maintenance.LockValue(maintenance.KindBackup, now), ErrWorldReleased},
		"hold about to end":    {v1alpha1.DesiredStopped, maintenance.LockValue(maintenance.KindRestore, now.Add(10*time.Second-maintenance.Grace)), ErrWorldReleased},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			m, ref := restorableManager(t)
			setServer(t, m, tc.desired, tc.lock)
			err := restoreSurvival(ctx, m, ref)
			if !errors.Is(err, tc.want) {
				t.Fatalf("CreateRestoreJob = %v, want %v", err, tc.want)
			}
			var jobs batchv1.JobList
			if err := m.Client.List(ctx, &jobs); err != nil {
				t.Fatalf("list Jobs: %v", err)
			}
			if created := len(jobs.Items) == 1; created != (tc.want == nil) {
				t.Fatalf("restore Jobs = %d after %v", len(jobs.Items), err)
			}
		})
	}
}

func setServer(t *testing.T, m *Manager, desired v1alpha1.DesiredState, lock string) {
	t.Helper()
	ctx := context.Background()
	var s v1alpha1.MinecraftServer
	if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: "survival"}, &s); err != nil {
		t.Fatalf("get server: %v", err)
	}
	s.Spec.DesiredState = desired
	s.Annotations = map[string]string{maintenance.Annotation: lock}
	if err := m.Client.Update(ctx, &s); err != nil {
		t.Fatalf("update server: %v", err)
	}
}

func restoreSurvival(ctx context.Context, m *Manager, ref string) error {
	return m.CreateRestoreJob(ctx, restore.JobParams{
		Server: "survival", Namespace: m.Namespace, Image: m.Image, BackupRef: ref, SHA256: recordedDigest,
	})
}

func TestUnclearJobCreationLeavesNoJobWithoutItsToken(t *testing.T) {
	for name, create := range map[string]func(context.Context, *Manager, string) error{
		"backup": func(ctx context.Context, m *Manager, _ string) error {
			return m.CreateBackupJob(ctx, backupjob.JobParams{Server: "survival", JobName: "backup-survival-1"})
		},
		"restore": restoreSurvival,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			m, ref := restorableManager(t)
			setServer(t, m, v1alpha1.DesiredStopped, maintenance.LockValue(maintenance.KindRestore, time.Now()))
			caller, leave := context.WithCancel(ctx)
			defer leave()
			stored := false
			m.Client = interceptor.NewClient(m.Client.(client.WithWatch), interceptor.Funcs{
				Create: func(ctx context.Context, c client.WithWatch, o client.Object, opts ...client.CreateOption) error {
					err := c.Create(ctx, o, opts...)
					if _, ok := o.(*batchv1.Job); ok && err == nil {
						stored = true
						leave()
						return context.DeadlineExceeded
					}
					return err
				},
				Delete: func(ctx context.Context, c client.WithWatch, o client.Object, opts ...client.DeleteOption) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					return c.Delete(ctx, o, opts...)
				},
			})
			if err := create(caller, m, ref); !errors.Is(err, context.DeadlineExceeded) || !stored {
				t.Fatalf("create = %v, stored = %v", err, stored)
			}
			var jobs batchv1.JobList
			var secrets corev1.SecretList
			if err := errors.Join(m.Client.List(ctx, &jobs), m.Client.List(ctx, &secrets)); err != nil {
				t.Fatalf("list: %v", err)
			}
			if len(jobs.Items) != 0 || len(secrets.Items) != 0 {
				t.Fatalf("left %d Jobs and %d Secrets, want none", len(jobs.Items), len(secrets.Items))
			}
		})
	}
}

func TestUnclearRestoreCreationKeepsTheRunningRestore(t *testing.T) {
	ctx := context.Background()
	m, ref := restorableManager(t)
	setServer(t, m, v1alpha1.DesiredStopped, maintenance.LockValue(maintenance.KindRestore, time.Now()))
	if err := restoreSurvival(ctx, m, ref); err != nil {
		t.Fatalf("first restore: %v", err)
	}
	m.Client = interceptor.NewClient(m.Client.(client.WithWatch), interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, o client.Object, opts ...client.CreateOption) error {
			if _, ok := o.(*batchv1.Job); ok {
				return context.DeadlineExceeded
			}
			return c.Create(ctx, o, opts...)
		},
	})
	if err := restoreSurvival(ctx, m, ref); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second restore = %v, want %v", err, context.DeadlineExceeded)
	}
	var running batchv1.Job
	if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: restore.RestoreJobName("survival")}, &running); err != nil {
		t.Fatalf("the running restore: %v", err)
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

// failRestore ends the only Job of m as a restore that found its archive damaged.
func failRestore(t *testing.T, m *Manager) {
	t.Helper()
	ctx := context.Background()
	job := onlyActiveJob(t, m)
	if err := m.Client.Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: job.Name + "-x", Namespace: m.Namespace, Labels: map[string]string{batchv1.JobNameLabel: job.Name}},
		Status: corev1.PodStatus{Phase: corev1.PodFailed, ContainerStatuses: []corev1.ContainerStatus{{
			Name: "restore", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 3}},
		}}},
	}); err != nil {
		t.Fatalf("create Pod: %v", err)
	}
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}
	if err := m.Client.Status().Update(ctx, job); err != nil {
		t.Fatalf("fail the restore: %v", err)
	}
}

func TestFailoverReportsTheArchiveItCannotRestore(t *testing.T) {
	for name, content := range map[string]string{"missing": "", "damaged": "damaged"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			m := lostWorkerManager(t)
			archive, ref := archiveStore(t, content)
			m.Archive = archive
			var damaged []string
			m.Damaged = func(_ context.Context, ref string) error {
				damaged = append(damaged, ref)
				return nil
			}
			if _, err := m.BeginFailover(ctx, "survival", "w2", "usr-1", archivetransfer.Receipt{Ref: ref, SHA256: recordedDigest}); err != nil {
				t.Fatalf("BeginFailover: %v", err)
			}
			// The first pass ends the fencing step, the second one prepares the restore.
			reconcileMigration(t, m)
			reconcileMigration(t, m)
			if content != "" {
				failRestore(t, m)
				reconcileMigration(t, m)
			}
			op, err := m.Migration(ctx, "survival", "")
			if err != nil || op.State != OpStateFailed {
				t.Fatalf("operation = %+v, %v; want it failed", op, err)
			}
			if !slices.Equal(damaged, []string{ref}) {
				t.Errorf("reported archives = %v, want %s", damaged, ref)
			}
		})
	}
}
