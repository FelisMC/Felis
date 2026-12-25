package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/maintenance"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// liveCluster records persistent freezes and the progress observed by recovery.
type liveCluster struct {
	*fakeCluster
	freezes             map[string]*LiveFreeze
	progress            map[string]LiveProgress
	acquireErr, saveErr error
	deleted, dropped    []string
	deleteHasDeadline   []bool
	released            []string
	podUID              string
}

func newLiveCluster() *liveCluster {
	return &liveCluster{fakeCluster: newFakeCluster(), freezes: map[string]*LiveFreeze{}, progress: map[string]LiveProgress{}, podUID: "pod-1"}
}

func (c *liveCluster) AcquireLiveBackup(_ context.Context, name string) (LiveFreeze, error) {
	if c.acquireErr != nil {
		return LiveFreeze{}, c.acquireErr
	}
	if _, held := c.freezes[name]; held {
		return LiveFreeze{}, ErrMaintenanceInProgress
	}
	f := LiveFreeze{Server: name, Started: time.Unix(1_700_000_000, 0), PodUID: c.podUID}
	c.freezes[name] = &f
	return f, nil
}
func (c *liveCluster) SaveLiveBackup(_ context.Context, f LiveFreeze) error {
	if c.saveErr != nil {
		return c.saveErr
	}
	c.freezes[f.Server] = &f
	return nil
}
func (c *liveCluster) ClearLiveBackup(_ context.Context, name string) error {
	delete(c.freezes, name)
	return nil
}
func (c *liveCluster) ListLiveBackups(context.Context) ([]LiveFreeze, error) {
	var out []LiveFreeze
	for _, f := range c.freezes {
		out = append(out, *f)
	}
	return out, nil
}
func (c *liveCluster) LiveBackupProgress(_ context.Context, f LiveFreeze) (LiveProgress, error) {
	return c.progress[f.Server], nil
}
func (c *liveCluster) DeleteLiveBackupJob(ctx context.Context, name, job string) error {
	c.deleted = append(c.deleted, name+"/"+job)
	_, ok := ctx.Deadline()
	c.deleteHasDeadline = append(c.deleteHasDeadline, ok)
	return nil
}
func (c *liveCluster) DropLiveBackupJob(_ context.Context, job, cause string) error {
	c.dropped = append(c.dropped, job+"/"+cause)
	return nil
}
func (c *liveCluster) ReleaseLiveBackupWorld(_ context.Context, job string) error {
	c.released = append(c.released, job)
	return nil
}

// scriptedConsole answers each command from a table and records the order they came in.
type scriptedConsole struct {
	replies map[string]string
	fail    map[string]bool
	unsent  bool
	got     []string
}

func (s *scriptedConsole) RunCommand(_ context.Context, name, command string) (string, error) {
	if s.unsent {
		return "", errConsoleUnsent
	}
	s.got = append(s.got, command)
	if s.fail[command] {
		return "", ErrConsoleUnavailable
	}
	return s.replies[command], nil
}

type liveBackuper struct {
	fakeBackuper
	live    []string
	reasons []string
	err     error
}

func (b *liveBackuper) BackupLive(_ context.Context, name, _, reason string) (string, error) {
	if b.err != nil {
		return "", b.err
	}
	b.live = append(b.live, name)
	b.reasons = append(b.reasons, reason)
	return "backup-" + name + "-live", nil
}

func (b *liveBackuper) BackupScheduled(ctx context.Context, name, formerOwner string) error {
	return b.Backup(ctx, name, formerOwner)
}

type liveFixture struct {
	a       *API
	cl      *liveCluster
	console *scriptedConsole
	backup  *liveBackuper
}

func newLiveFixture() *liveFixture {
	f := &liveFixture{cl: newLiveCluster(), console: &scriptedConsole{replies: map[string]string{"save-off": "Automatic saving is now disabled"}, fail: map[string]bool{}}, backup: &liveBackuper{}}
	repo := newFakeRepo()
	repo.byName["survival"] = &ServerRecord{Name: "survival", OwnerID: "owner1"}
	f.cl.byName["survival"] = &ServerInfo{Name: "survival", Phase: "Running", Ready: true, DesiredState: string(v1alpha1.DesiredRunning)}
	f.a = newTestAPI(repo, f.cl)
	f.a.Console = f.console
	f.a.Backuper = f.backup
	f.a.External = staticExternal{p: &Principal{UserID: "owner1", Role: "user"}}
	return f
}

func TestLiveBackupFreezesCopiesAndThaws(t *testing.T) {
	f := newLiveFixture()
	w := do(f.a.ExternalHandler(), "POST", "/api/v1/servers/survival/backup", "", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("backup of a running server = %d %s", w.Code, w.Body.String())
	}
	if got := strings.Join(f.console.got, ","); got != "save-off,version,save-all flush" {
		t.Fatalf("console = %s, want saving off before the flush", got)
	}
	if len(f.backup.live) != 1 || f.backup.reasons[0] != "" || f.backup.calls != 0 {
		t.Fatalf("jobs: live %v (reasons %v), stopped-server backups %d", f.backup.live, f.backup.reasons, f.backup.calls)
	}
	frozen := f.cl.freezes["survival"]
	if frozen == nil || frozen.Job != "backup-survival-live" || frozen.WasOff {
		t.Fatalf("freeze = %+v", frozen)
	}

	f.cl.progress["survival"] = LiveProgress{PodUID: "pod-1", JobExists: true}
	if err := f.a.SettleLiveBackups(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.cl.freezes["survival"] == nil || slices.Contains(f.console.got, "save-on") || len(f.cl.released) != 0 {
		t.Fatalf("saving or the world came back before the copy was done: console %v, released %v", f.console.got, f.cl.released)
	}

	f.cl.progress["survival"] = LiveProgress{PodUID: "pod-1", JobExists: true, StagingDone: true}
	if err := f.a.SettleLiveBackups(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.console.got[len(f.console.got)-1] != "save-on" || f.cl.freezes["survival"] != nil || len(f.cl.deleted) != 0 {
		t.Fatalf("after the copy: console %v, freeze %+v, deleted %v", f.console.got, f.cl.freezes["survival"], f.cl.deleted)
	}
	if strings.Join(f.cl.released, ",") != "backup-survival-live" {
		t.Fatalf("released %v; the archiving Job should stop holding the world once its copy is done", f.cl.released)
	}
}

func TestLiveBackupUndoesAFailedStart(t *testing.T) {
	for name, setup := range map[string]func(*liveFixture){
		"save-off unanswered": func(f *liveFixture) { f.console.fail["save-off"] = true },
		"console unreachable": func(f *liveFixture) { f.console.unsent = true },
		"flush timed out":     func(f *liveFixture) { f.console.fail["save-all flush"] = true },
		"job not created":     func(f *liveFixture) { f.backup.err = errors.New("cluster down") },
		"freeze not written":  func(f *liveFixture) { f.cl.saveErr = errors.New("conflict") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newLiveFixture()
			setup(f)
			if err := f.a.startLiveBackup(context.Background(), "survival", "owner1", ""); err == nil {
				t.Fatal("a failed start reported success")
			}
			if f.cl.freezes["survival"] != nil {
				t.Error("the freeze outlived the failure")
			}
			if !f.console.unsent && f.console.got[len(f.console.got)-1] != "save-on" {
				t.Errorf("saving was left off: %v", f.console.got)
			}
			if name == "freeze not written" && len(f.cl.deleted) != 1 {
				t.Errorf("an unrecorded Job was left copying: %v", f.cl.deleted)
			}
		})
	}
}

func TestLiveBackupThatCannotRestoreSavingIsRetried(t *testing.T) {
	f := newLiveFixture()
	f.console.fail["save-all flush"], f.console.fail["save-on"] = true, true
	if err := f.a.startLiveBackup(context.Background(), "survival", "owner1", ""); err == nil {
		t.Fatal("a failed start reported success")
	}
	frozen := f.cl.freezes["survival"]
	if frozen == nil {
		t.Fatal("saving is still off and nothing is left to turn it back on")
	}
	f.console.fail["save-on"] = false
	frozen.Started = f.a.now().Add(-liveUnrecordedGrace - time.Second)
	frozen.PodUID = "pod-1"
	f.cl.progress["survival"] = LiveProgress{PodUID: "pod-1"}
	if err := f.a.SettleLiveBackups(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.console.got[len(f.console.got)-1] != "save-on" || f.cl.freezes["survival"] != nil {
		t.Fatalf("after the retry: console %v, freeze %+v", f.console.got, f.cl.freezes["survival"])
	}
}

func TestSettleLiveBackupDropsATornCopy(t *testing.T) {
	f := newLiveFixture()
	f.cl.freezes["survival"] = &LiveFreeze{Server: "survival", Job: "j1", Started: f.a.now(), PodUID: "pod-1"}
	f.cl.progress["survival"] = LiveProgress{PodUID: "pod-2", JobExists: true}
	if err := f.a.SettleLiveBackups(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.cl.dropped, ",") != "j1/server_stopped" || f.cl.freezes["survival"] != nil || len(f.console.got) != 0 {
		t.Fatalf("restarted game: dropped %v, freeze %+v, console %v", f.cl.dropped, f.cl.freezes["survival"], f.console.got)
	}

	f = newLiveFixture()
	f.cl.freezes["survival"] = &LiveFreeze{Server: "survival", Job: "j2", Started: f.a.now().Add(-liveFreezeCap - time.Second), PodUID: "pod-1"}
	f.cl.progress["survival"] = LiveProgress{PodUID: "pod-1", JobExists: true}
	if err := f.a.SettleLiveBackups(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.cl.dropped, ",") != "j2/copy_timeout" || f.cl.freezes["survival"] != nil || strings.Join(f.console.got, ",") != "save-on" {
		t.Fatalf("a copy past the cap: dropped %v, freeze %+v, console %v", f.cl.dropped, f.cl.freezes["survival"], f.console.got)
	}
}

func TestAbandonedBackupIsReportedAndCanBeRepeated(t *testing.T) {
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "backup-survival-1", Namespace: "minecraft",
		Labels: map[string]string{maintenance.LabelServer: "survival", maintenance.LabelManagedBy: "felis-backup"}}}
	k, c := lockCluster(t, stoppedServer(), job)
	if err := k.DropLiveBackupJob(context.Background(), job.Name, maintenance.BackupDroppedServerStopped); err != nil {
		t.Fatal(err)
	}
	jobs, err := NewK8sJobStatus(c, "minecraft").LatestJobs(context.Background(), "survival")
	if err != nil || len(jobs) != 1 || jobs[0].State != string(JobStateFailed) || jobs[0].Message == "" {
		t.Fatalf("jobs after the drop = %+v, %v; want one failed job with its reason", jobs, err)
	}

	f := newLiveFixture()
	f.a.BackupCooldown = 10 * time.Minute
	backup := func() int {
		return do(f.a.ExternalHandler(), "POST", "/api/v1/servers/survival/backup", "", nil).Code
	}
	if code := backup(); code != http.StatusAccepted {
		t.Fatalf("first backup = %d", code)
	}
	delete(f.cl.freezes, "survival")
	if code := backup(); code != http.StatusTooManyRequests {
		t.Fatalf("a second backup right after an accepted one = %d; want the cooldown", code)
	}
	f.a.JobStatus = &fakeJobStatus{jobs: []AsyncJob{{Kind: "backup", State: string(JobStateFailed), StartedAt: time.Now()}}}
	if code := backup(); code != http.StatusAccepted {
		t.Fatalf("a backup after the abandoned one = %d; want it accepted", code)
	}
}

func TestSettleLiveBackupKeepsTryingSaveOn(t *testing.T) {
	f := newLiveFixture()
	f.cl.freezes["survival"] = &LiveFreeze{Server: "survival", Job: "j1", Started: f.a.now(), PodUID: "pod-1"}
	f.cl.progress["survival"] = LiveProgress{PodUID: "pod-1", JobExists: true, JobFinished: true, StagingDone: true}
	f.console.fail["save-on"] = true
	if err := f.a.SettleLiveBackups(context.Background()); err == nil || f.cl.freezes["survival"] == nil {
		t.Fatalf("a refused save-on dropped the freeze (err %v)", err)
	}
	f.console.fail["save-on"] = false
	if err := f.a.SettleLiveBackups(context.Background()); err != nil || f.cl.freezes["survival"] != nil {
		t.Fatalf("the retry = %v, freeze %+v", err, f.cl.freezes["survival"])
	}
}

func TestSettleLiveBackupRecoversAnUnrecordedJob(t *testing.T) {
	f := newLiveFixture()
	f.cl.freezes["survival"] = &LiveFreeze{Server: "survival", Started: f.a.now(), PodUID: "pod-1"}
	f.cl.progress["survival"] = LiveProgress{PodUID: "pod-1"}
	if err := f.a.SettleLiveBackups(context.Background()); err != nil || f.cl.freezes["survival"] == nil {
		t.Fatalf("a fresh freeze without its Job was settled early (err %v)", err)
	}
	f.cl.freezes["survival"].Started = f.a.now().Add(-liveUnrecordedGrace - time.Second)
	if err := f.a.SettleLiveBackups(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.cl.deleted) != 1 || f.cl.deleted[0] != "survival/" || f.cl.freezes["survival"] != nil || strings.Join(f.console.got, ",") != "save-on" {
		t.Fatalf("deleted %v, freeze %+v, console %v", f.cl.deleted, f.cl.freezes["survival"], f.console.got)
	}
}

func TestLiveBackupRefusesAServerInTransit(t *testing.T) {
	f := newLiveFixture()
	f.cl.byName["survival"].Ready = false
	w := do(f.a.ExternalHandler(), "POST", "/api/v1/servers/survival/backup", "", nil)
	if w.Code != http.StatusConflict || decodeErr(t, w) != "not_stopped" || len(f.console.got) != 0 {
		t.Fatalf("a starting server = %d %s (console %v)", w.Code, w.Body.String(), f.console.got)
	}
}
