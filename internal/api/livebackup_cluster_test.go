package api

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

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

func runningServer() *v1alpha1.MinecraftServer {
	ms := stoppedServer()
	ms.Spec.DesiredState = v1alpha1.DesiredRunning
	ms.Status.Phase, ms.Status.Ready = v1alpha1.PhaseRunning, true
	return ms
}

func gamePodOf(uid string, restarts int32) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "survival-0", Namespace: "minecraft", UID: types.UID(uid),
			Labels: map[string]string{v1alpha1.LabelServer: "survival", v1alpha1.LabelComponent: gamePodComponent}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "server", RestartCount: restarts}}},
	}
}

func TestAcquireLiveBackupTellsASilentConsoleFromABackupInProgress(t *testing.T) {
	for _, c := range []struct {
		held LiveFreeze
		want error
	}{
		{LiveFreeze{Started: lockNow.Add(-time.Minute)}, ErrMaintenanceInProgress},
		{LiveFreeze{Started: lockNow.Add(-10 * time.Minute)}, errLiveBackupConsole},
		{LiveFreeze{Started: lockNow.Add(-10 * time.Minute), Job: "backup-survival-1"}, ErrMaintenanceInProgress},
	} {
		raw, err := json.Marshal(c.held)
		if err != nil {
			t.Fatal(err)
		}
		ms := runningServer()
		ms.Annotations = map[string]string{v1alpha1.AnnotationLiveBackup: string(raw)}
		k, _ := lockCluster(t, ms, gamePodOf("pod-1", 0))
		if _, err := k.AcquireLiveBackup(context.Background(), "survival"); !errors.Is(err, c.want) {
			t.Errorf("held %s: %v, want %v", raw, err, c.want)
		}
	}
}

func TestTornUploadIsWithdrawnOnceItIsRecorded(t *testing.T) {
	ctx := context.Background()
	ms := stoppedServer()
	ms.Annotations = map[string]string{v1alpha1.AnnotationLiveBackup: `{"job":"backup-survival-1","started":"2026-09-24T11:59:00Z","podUID":"pod-1","restarts":0}`}
	upload := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "backup-survival-1", Namespace: "minecraft",
			Labels:      map[string]string{maintenance.LabelServer: "survival", maintenance.LabelManagedBy: "felis-backup", maintenance.LabelArchivePending: "true"},
			Annotations: map[string]string{archivetransfer.Annotation: `{"Ticket":{"id":"0123456789abcdef"},"Owner":"owner1","Reason":"manual"}`}},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}},
	}
	k, c := lockCluster(t, ms, upload)
	repo := newFakeRepo()
	a := newTestAPI(repo, k)
	a.Console = &scriptedConsole{}
	if err := a.SettleLiveBackups(ctx); err != nil {
		t.Fatal(err)
	}
	if ann, _ := annotations(t, c); ann[v1alpha1.AnnotationLiveBackup] == "" {
		t.Fatal("the freeze ended while the torn upload still waited for its record")
	}

	repo.backups = []fakeBackup{{view: BackupView{ID: "bk-0123456789abcdef", ServerName: "survival", Status: "present"}}}
	recorded := client.RawPatch(types.MergePatchType, []byte(`{"metadata":{"labels":{"`+maintenance.LabelArchivePending+`":null}}}`))
	if err := c.Patch(ctx, upload, recorded); err != nil {
		t.Fatal(err)
	}
	if err := a.SettleLiveBackups(ctx); err != nil {
		t.Fatal(err)
	}
	if ann, _ := annotations(t, c); ann[v1alpha1.AnnotationLiveBackup] != "" || repo.backups[0].view.Status == "present" {
		t.Errorf("freeze %q, torn backup is %s; want both gone", ann[v1alpha1.AnnotationLiveBackup], repo.backups[0].view.Status)
	}
}

func TestTornBackupOfAnUnrecordedJobIsWithdrawn(t *testing.T) {
	started := lockNow.Add(-10 * time.Minute)
	raw, err := json.Marshal(LiveFreeze{Started: started, PodUID: "pod-1"})
	if err != nil {
		t.Fatal(err)
	}
	ms := runningServer()
	ms.Annotations = map[string]string{v1alpha1.AnnotationLiveBackup: string(raw)}
	finished := func(name string, created time.Time) *batchv1.Job {
		return &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "minecraft", CreationTimestamp: metav1.NewTime(created),
				Labels: map[string]string{backupjob.LabelServer: "survival", backupjob.LabelLive: "true"}},
			Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}},
		}
	}
	k, c := lockCluster(t, ms, gamePodOf("pod-2", 0), finished("backup-survival-1", started.Add(-time.Hour)), finished("backup-survival-2", started.Add(time.Second)))
	repo := newFakeRepo()
	repo.backups = []fakeBackup{
		{view: BackupView{ID: backupjob.BackupID("backup-survival-1"), ServerName: "survival", Status: "present"}},
		{view: BackupView{ID: backupjob.BackupID("backup-survival-2"), ServerName: "survival", Status: "present"}},
	}
	a := newTestAPI(repo, k)
	a.Now = func() time.Time { return lockNow }
	a.Console = &scriptedConsole{}
	for range 2 {
		if err := a.SettleLiveBackups(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if old, torn := repo.backups[0].view.Status, repo.backups[1].view.Status; old != "present" || torn == "present" {
		t.Errorf("earlier backup is %s, backup of the restarted game is %s; want only the second withdrawn", old, torn)
	}
	if ann, _ := annotations(t, c); ann[v1alpha1.AnnotationLiveBackup] != "" {
		t.Error("the freeze outlived the settled Job")
	}
}

func TestAcquireLiveBackupAdmitsOnlyARunningFreeServer(t *testing.T) {
	ctx := context.Background()
	k, c := lockCluster(t, runningServer(), gamePodOf("pod-1", 2))
	f, err := k.AcquireLiveBackup(ctx, "survival")
	if err != nil {
		t.Fatal(err)
	}
	if f.PodUID != "pod-1" || f.Restarts != 2 || !f.Started.Equal(lockNow) {
		t.Errorf("freeze = %+v", f)
	}
	ann, _ := annotations(t, c)
	if ann[v1alpha1.AnnotationLiveBackup] == "" {
		t.Fatalf("annotations = %v", ann)
	}
	if _, err := k.AcquireLiveBackup(ctx, "survival"); err == nil {
		t.Error("a second live backup was admitted beside the first")
	}
	for _, passed := range []time.Duration{0, 15*time.Second + liveFlushTimeout} {
		k.now = func() time.Time { return lockNow.Add(passed) }
		var busy *MaintenanceBusyError
		if _, err := k.AcquireMaintenance(ctx, "survival", maintenance.KindAssignment); !errors.As(err, &busy) || busy.Kind != maintenance.KindBackup {
			t.Errorf("a change of owner %s after a backup began to save the world: %v, want it refused", passed, err)
		}
	}

	for name, objs := range map[string][]client.Object{
		"stopped":     {stoppedServer()},
		"stopping":    {stoppedServer(), gamePodOf("pod-1", 0)},
		"no game pod": {runningServer()},
		"restart pending": {func() client.Object {
			ms := runningServer()
			ms.Annotations = map[string]string{v1alpha1.AnnotationRestart: "now"}
			return ms
		}(), gamePodOf("pod-1", 0)},
		"a restore runs": {runningServer(), gamePodOf("pod-1", 0), runningRestore(t)},
	} {
		k, c := lockCluster(t, objs...)
		if _, err := k.AcquireLiveBackup(ctx, "survival"); err == nil {
			t.Errorf("%s: admitted", name)
		}
		if ann, _ := annotations(t, c); ann[v1alpha1.AnnotationLiveBackup] != "" {
			t.Errorf("%s: a refused backup recorded a freeze", name)
		}
	}
	k, _ = lockCluster(t, stoppedServer())
	if _, err := k.AcquireLiveBackup(ctx, "survival"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("stopped server: %v, want ErrNotRunning", err)
	}
}
