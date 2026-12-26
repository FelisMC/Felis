package reaper

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/maintenance"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// The fake API server honours resourceVersion on the optimistic-lock patches the lock is written with.

func holdServer(desired v1alpha1.DesiredState, phase v1alpha1.Phase) *v1alpha1.MinecraftServer {
	return &v1alpha1.MinecraftServer{
		ObjectMeta: metav1.ObjectMeta{Name: "survival", Namespace: "minecraft"},
		Spec:       v1alpha1.MinecraftServerSpec{DesiredState: desired},
		Status:     v1alpha1.MinecraftServerStatus{Phase: phase},
	}
}

// fakeClock is a clock the tests and the heartbeat goroutine share.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func holdCluster(t *testing.T, objs ...client.Object) (*K8sCluster, client.Client, *fakeClock) {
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
	clk := &fakeClock{t: time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)}
	k := NewK8sCluster(c, "minecraft")
	k.now = clk.now
	k.beat = time.Hour
	return k, c, clk
}

func serverState(t *testing.T, c client.Client) (map[string]string, v1alpha1.DesiredState) {
	t.Helper()
	var ms v1alpha1.MinecraftServer
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "minecraft", Name: "survival"}, &ms); err != nil {
		t.Fatalf("get: %v", err)
	}
	return ms.Annotations, ms.Spec.DesiredState
}

func TestHoldWorldStopsARunningServer(t *testing.T) {
	k, c, _ := holdCluster(t, holdServer(v1alpha1.DesiredRunning, v1alpha1.PhaseRunning))
	_, _, err := k.HoldWorld(context.Background(), "survival")
	if !errors.Is(err, ErrNotQuiet) {
		t.Fatalf("HoldWorld = %v, want ErrNotQuiet", err)
	}
	ann, desired := serverState(t, c)
	if desired != v1alpha1.DesiredStopped || ann[maintenance.Annotation] != "" {
		t.Fatalf("desired=%q annotations=%v: want told to stop and no lock yet", desired, ann)
	}
}

func TestHoldWorldWaitsUntilQuiet(t *testing.T) {
	ready := holdServer(v1alpha1.DesiredStopped, v1alpha1.PhaseStopped)
	ready.Status.Ready = true
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "survival-0", Namespace: "minecraft",
		Labels: map[string]string{v1alpha1.LabelServer: "survival", v1alpha1.LabelComponent: gamePodComponent}}}
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "restore-survival", Namespace: "minecraft",
		Labels: map[string]string{maintenance.LabelServer: "survival", maintenance.LabelManagedBy: "felis-restore"}}}
	locked := holdServer(v1alpha1.DesiredStopped, v1alpha1.PhaseStopped)
	locked.Annotations = map[string]string{
		maintenance.Annotation: maintenance.LockValue(maintenance.KindBackup, time.Date(2026, 9, 24, 11, 59, 30, 0, time.UTC)),
	}
	for _, tc := range []struct {
		name string
		objs []client.Object
		why  string
	}{
		{"stopping", []client.Object{holdServer(v1alpha1.DesiredStopped, v1alpha1.PhaseStopping)}, "still stopping"},
		{"ready", []client.Object{ready}, "still stopping"},
		{"game pod", []client.Object{holdServer(v1alpha1.DesiredStopped, v1alpha1.PhaseStopped), pod}, "game pod"},
		{"restore job", []client.Object{holdServer(v1alpha1.DesiredStopped, v1alpha1.PhaseStopped), job}, "a restore"},
		{"admission lock", []client.Object{locked}, "a backup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, c, _ := holdCluster(t, tc.objs...)
			before, _ := serverState(t, c)
			_, _, err := k.HoldWorld(context.Background(), "survival")
			if !errors.Is(err, ErrNotQuiet) || !strings.Contains(err.Error(), tc.why) {
				t.Fatalf("HoldWorld = %v, want ErrNotQuiet naming %q", err, tc.why)
			}
			if after, _ := serverState(t, c); after[maintenance.Annotation] != before[maintenance.Annotation] {
				t.Fatalf("lock changed to %q", after[maintenance.Annotation])
			}
		})
	}
}

func TestHoldWorldLocksAndReleases(t *testing.T) {
	k, c, clk := holdCluster(t, holdServer(v1alpha1.DesiredStopped, v1alpha1.PhaseStopped))
	held, release, err := k.HoldWorld(context.Background(), "survival")
	if err != nil {
		t.Fatalf("HoldWorld: %v", err)
	}
	ann, _ := serverState(t, c)
	if kind, ok := maintenance.Holder("survival", ann, nil, clk.now()); !ok || kind != maintenance.KindReap {
		t.Fatalf("Holder = (%q, %v) with %v, want the reaper", kind, ok, ann)
	}
	release()
	if held.Err() == nil {
		t.Fatal("held context still live after release")
	}
	if ann, _ := serverState(t, c); ann[maintenance.Annotation] != "" {
		t.Fatalf("lock left behind: %v", ann)
	}
}

func TestHoldWorldKeepsLockFresh(t *testing.T) {
	k, c, clk := holdCluster(t, holdServer(v1alpha1.DesiredStopped, v1alpha1.PhaseStopped))
	k.beat = 5 * time.Millisecond
	held, release, err := k.HoldWorld(context.Background(), "survival")
	if err != nil {
		t.Fatalf("HoldWorld: %v", err)
	}
	defer release()
	clk.add(10 * maintenance.Grace)
	want := maintenance.LockValue(maintenance.KindReap, clk.now())
	deadline := time.Now().Add(5 * time.Second)
	for {
		if ann, _ := serverState(t, c); ann[maintenance.Annotation] == want {
			break
		}
		if time.Now().After(deadline) {
			ann, _ := serverState(t, c)
			t.Fatalf("lock = %q, want rewritten to %q", ann[maintenance.Annotation], want)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if held.Err() != nil {
		t.Fatalf("held ended: %v", context.Cause(held))
	}
}

func TestHoldWorldEndsWhenLockIsLost(t *testing.T) {
	k, c, _ := holdCluster(t, holdServer(v1alpha1.DesiredStopped, v1alpha1.PhaseStopped))
	k.beat = 5 * time.Millisecond
	held, release, err := k.HoldWorld(context.Background(), "survival")
	if err != nil {
		t.Fatalf("HoldWorld: %v", err)
	}
	var ms v1alpha1.MinecraftServer
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "minecraft", Name: "survival"}, &ms); err != nil {
		t.Fatalf("get: %v", err)
	}
	patch := client.MergeFrom(ms.DeepCopy())
	ms.Annotations[maintenance.Annotation] = maintenance.LockValue(maintenance.KindRestore, time.Now())
	if err := c.Patch(context.Background(), &ms, patch); err != nil {
		t.Fatalf("patch: %v", err)
	}
	select {
	case <-held.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("held context still live after the lock was taken over")
	}
	if !errors.Is(context.Cause(held), errLockLost) {
		t.Fatalf("cause = %v, want errLockLost", context.Cause(held))
	}
	release()
	if ann, _ := serverState(t, c); !strings.HasPrefix(ann[maintenance.Annotation], maintenance.KindRestore+"@") {
		t.Fatalf("release removed another holder's lock: %v", ann)
	}
}

func TestDeleteServerRemovesOnlyTheInspectedServer(t *testing.T) {
	ms := holdServer(v1alpha1.DesiredStopped, v1alpha1.PhaseStopped)
	ms.UID = "uid-1"
	k, c, _ := holdCluster(t, ms)
	ctx := context.Background()

	crd, err := k.Inspect(ctx, "survival")
	if err != nil || crd.UID != "uid-1" {
		t.Fatalf("Inspect = %+v, %v; want uid-1", crd, err)
	}

	if err := k.DeleteServer(ctx, "survival", "uid-0"); err == nil {
		t.Fatal("DeleteServer with another uid succeeded")
	}
	var got v1alpha1.MinecraftServer
	if err := c.Get(ctx, types.NamespacedName{Namespace: "minecraft", Name: "survival"}, &got); err != nil {
		t.Fatalf("the server of another uid was deleted: %v", err)
	}

	if err := k.DeleteServer(ctx, "survival", crd.UID); err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}
	if err := c.Get(ctx, types.NamespacedName{Namespace: "minecraft", Name: "survival"}, &got); err == nil {
		t.Fatal("the server is still there")
	}
	if err := k.DeleteServer(ctx, "survival", crd.UID); err != nil {
		t.Fatalf("DeleteServer of a server already gone = %v, want nil", err)
	}
}

func TestOldCopiesAreOnlyTheVolumesAMigrationReplacedAWeekAgo(t *testing.T) {
	now := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	claim := func(suffix string, daysOld int) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "world-survival-" + suffix, Namespace: "minecraft",
			Labels:            map[string]string{maintenance.LabelServer: "survival"},
			CreationTimestamp: metav1.NewTime(now.AddDate(0, 0, -daysOld))}}
	}
	for _, tc := range []struct {
		name       string
		current    string
		startedAgo int // days, 0 = never
		locked     bool
		claims     []client.Object
		want       []string
	}{
		{"never moved", "", 1, false, []client.Object{claim("0", 30)}, nil},
		{"moved a week ago", "world-survival-m2", 6, false, []client.Object{claim("0", 30), claim("m1", 20), claim("m2", 8), claim("m3", 2)},
			[]string{"world-survival-m1", "world-survival-0"}},
		{"moved three days ago", "world-survival-m1", 2, false, []client.Object{claim("0", 30), claim("m1", 3)}, nil},
		{"never started on the new volume", "world-survival-m1", 0, false, []client.Object{claim("0", 30), claim("m1", 8)}, nil},
		{"being moved again", "world-survival-m1", 6, true, []client.Object{claim("0", 30), claim("m1", 8)}, nil},
		{"replaced by a failover", "world-survival-f1", 6, false, []client.Object{claim("0", 30), claim("f1", 8)}, nil},
		{"moved after a failover", "world-survival-m2", 6, false, []client.Object{claim("0", 30), claim("f1", 20), claim("m1", 15), claim("m2", 8)},
			[]string{"world-survival-m1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ms := holdServer(v1alpha1.DesiredRunning, v1alpha1.PhaseRunning)
			ms.Spec.Storage.ClaimName = tc.current
			if tc.startedAgo > 0 {
				ms.Status.Events = []v1alpha1.ServerEvent{{Type: v1alpha1.EventStarted, At: metav1.NewTime(now.AddDate(0, 0, -tc.startedAgo))}}
			}
			if tc.locked {
				ms.Annotations = map[string]string{maintenance.Annotation: maintenance.LockValue(maintenance.KindMigration, now)}
			}
			k, _, _ := holdCluster(t, append(tc.claims, ms)...)
			got, ranSince, err := k.OldCopies(context.Background(), "survival", 7*Day)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("OldCopies = %v, %v; want %v", got, err, tc.want)
			}
			if len(tc.want) > 0 && !ranSince.Equal(now.AddDate(0, 0, -tc.startedAgo)) {
				t.Fatalf("ran since %v, want its first start", ranSince)
			}
		})
	}
}

func TestDeletePVCKeepsARunningWriteAndFreesTheVolumeOfEverythingElse(t *testing.T) {
	job := func(name, claim, managedBy, mode string, finished bool) *batchv1.Job {
		j := &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "minecraft", UID: types.UID("uid-" + name),
				Labels: map[string]string{maintenance.LabelManagedBy: managedBy, maintenance.LabelFilesMode: mode}},
			Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Volumes: []corev1.Volume{{
				Name: "world", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim}},
			}}}}},
		}
		if finished {
			j.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
		}
		return j
	}
	k, c, _ := holdCluster(t,
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "world-survival-0", Namespace: "minecraft"}},
		job("browser", "world-survival-0", "felis-files", maintenance.FilesModeList, false),
		job("scan", "world-survival-0", "felis-files", maintenance.FilesModeDiskUsage, false),
		job("done-write", "world-survival-0", "felis-files", "upload", true),
		job("write", "world-survival-0", "felis-files", "upload", false),
		job("backup", "world-survival-0", "felis-backup", "", false),
		job("other-browser", "world-other-0", "felis-files", maintenance.FilesModeList, false),
	)
	ctx := context.Background()
	if err := k.DeletePVC(ctx, "world-survival-0"); err != nil {
		t.Fatalf("DeletePVC: %v", err)
	}
	var jobs batchv1.JobList
	if err := c.List(ctx, &jobs, client.InNamespace("minecraft")); err != nil {
		t.Fatalf("list: %v", err)
	}
	var left []string
	for _, j := range jobs.Items {
		left = append(left, j.Name)
	}
	slices.Sort(left)
	if got, want := strings.Join(left, ","), "backup,other-browser,write"; got != want {
		t.Fatalf("Jobs left = %s, want %s", got, want)
	}
}
