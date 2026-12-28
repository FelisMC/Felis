package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/maintenance"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// liveCluster records persistent freezes and the progress observed by recovery.
type liveCluster struct {
	*fakeCluster
	freezes                        map[string]*LiveFreeze
	progress                       map[string]LiveProgress
	acquireErr, saveErr, deleteErr error
	deleted, dropped               []string
	deleteHasDeadline              []bool
	releaseErr                     error
	released                       []string
	podUID                         string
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
	return c.deleteErr
}
func (c *liveCluster) DropLiveBackupJob(_ context.Context, job, cause string) error {
	c.dropped = append(c.dropped, job+"/"+cause)
	return nil
}
func (c *liveCluster) ReleaseLiveBackupWorld(_ context.Context, job string) error {
	if c.releaseErr != nil {
		return c.releaseErr
	}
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

func (b *liveBackuper) BackupLive(_ context.Context, name, formerOwner, reason string) (string, error) {
	if b.err != nil {
		return "", b.err
	}
	b.gotFormerOwn = formerOwner
	b.live = append(b.live, name)
	b.reasons = append(b.reasons, reason)
	return "backup-" + name + "-live", nil
}

func (b *liveBackuper) BackupScheduled(ctx context.Context, name, formerOwner string) error {
	return b.Backup(ctx, name, formerOwner)
}

func (b *liveBackuper) BackupReplica(ctx context.Context, name, formerOwner string) error {
	return b.Backup(ctx, name, formerOwner)
}

// handoverCluster gives a server to another owner just before its world is locked.
type handoverCluster struct {
	*liveCluster
	repo *fakeRepo
}

func (c handoverCluster) AcquireMaintenance(ctx context.Context, name, kind string) (string, error) {
	c.repo.byName[name].OwnerID = "u-new"
	return c.liveCluster.AcquireMaintenance(ctx, name, kind)
}

func (c handoverCluster) AcquireLiveBackup(ctx context.Context, name string) (LiveFreeze, error) {
	c.repo.byName[name].OwnerID = "u-new"
	return c.liveCluster.AcquireLiveBackup(ctx, name)
}

type liveFixture struct {
	a       *API
	repo    *fakeRepo
	cl      *liveCluster
	console *scriptedConsole
	backup  *liveBackuper
}

func newLiveFixture() *liveFixture {
	f := &liveFixture{repo: newFakeRepo(), cl: newLiveCluster(), console: &scriptedConsole{replies: map[string]string{"save-off": "Automatic saving is now disabled"}, fail: map[string]bool{}}, backup: &liveBackuper{}}
	f.repo.byName["survival"] = &ServerRecord{Name: "survival", OwnerID: "owner1"}
	f.cl.byName["survival"] = &ServerInfo{Name: "survival", Phase: "Running", Ready: true, DesiredState: string(v1alpha1.DesiredRunning)}
	f.a = newTestAPI(f.repo, f.cl)
	f.a.Console = f.console
	f.a.Backuper = f.backup
	f.a.External = staticExternal{p: &Principal{UserID: "owner1", Role: "user"}}
	return f
}

func TestABackupBelongsToTheOwnerOfTheLockedWorld(t *testing.T) {
	ctx := context.Background()
	manual := func(a *API) error {
		if w := do(a.ExternalHandler(), "POST", "/api/v1/servers/survival/backup", "", nil); w.Code != http.StatusAccepted {
			return fmt.Errorf("%d %s", w.Code, w.Body.String())
		}
		return nil
	}
	scheduled := func(a *API) error {
		s := &BackupScheduler{API: a, Store: dueServers{{Name: "survival"}}, Jobs: idleJobs{}, Every: time.Hour}
		return s.Tick(ctx)
	}
	for _, tc := range []struct {
		name    string
		running bool
		start   func(*API) error
	}{
		{"manual, stopped", false, manual},
		{"manual, running", true, manual},
		{"scheduled, stopped", false, scheduled},
		{"scheduled, running", true, scheduled},
		{"replica, stopped", false, func(a *API) error { return a.startReplicaAtRest(ctx, "survival") }},
		{"replica, running", true, func(a *API) error { return a.startReplicaLive(ctx, "survival") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLiveFixture()
			f.a.Cluster = handoverCluster{f.cl, f.repo}
			if tc.running {
				f.cl.maintErr["survival"] = ErrNotStopped
			} else {
				f.cl.byName["survival"] = &ServerInfo{Name: "survival", Phase: string(v1alpha1.PhaseStopped), DesiredState: string(v1alpha1.DesiredStopped)}
			}
			if err := tc.start(f.a); err != nil {
				t.Fatal(err)
			}
			if len(f.backup.live)+f.backup.calls != 1 || f.backup.gotFormerOwn != "u-new" {
				t.Fatalf("backups: %d live, %d at rest, the last for %q; want one for u-new", len(f.backup.live), f.backup.calls, f.backup.gotFormerOwn)
			}
		})
	}
}

func TestLobbyAndLoginCanBeBackedUp(t *testing.T) {
	f := newLiveFixture()
	f.a.External = staticExternal{p: &Principal{UserID: "admin1", Role: "admin", ViaAdminAccess: true}}
	f.cl.byName["lobby"] = &ServerInfo{Name: "lobby", Phase: "Running", Ready: true, DesiredState: string(v1alpha1.DesiredRunning)}
	f.cl.byName["login"] = &ServerInfo{Name: "login", Phase: string(v1alpha1.PhaseStopped), DesiredState: string(v1alpha1.DesiredStopped)}
	for _, name := range []string{"lobby", "login"} {
		if w := do(f.a.ExternalHandler(), "POST", "/api/v1/servers/"+name+"/backup", "", nil); w.Code != http.StatusAccepted {
			t.Fatalf("backup of %s = %d %s, want it accepted", name, w.Code, w.Body.String())
		}
	}
	if !slices.Equal(f.backup.live, []string{"lobby"}) || f.backup.calls != 1 || f.backup.gotName != "login" || f.backup.gotFormerOwn != "" {
		t.Fatalf("live backups %v and %d at rest of %q for %q; want the running lobby, the stopped login space and no owner",
			f.backup.live, f.backup.calls, f.backup.gotName, f.backup.gotFormerOwn)
	}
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
			if err := f.a.startLiveBackup(context.Background(), "survival", ""); err == nil {
				t.Fatal("a failed start reported success")
			}
			if f.cl.freezes["survival"] != nil {
				t.Error("the freeze outlived the failure")
			}
			if !f.console.unsent && f.console.got[len(f.console.got)-1] != "save-on" {
				t.Errorf("saving was left off: %v", f.console.got)
			}
			if (name == "freeze not written" || name == "job not created") && len(f.cl.deleted) != 1 {
				t.Errorf("an unrecorded Job was left copying: %v", f.cl.deleted)
			}
		})
	}
}

func TestLiveBackupKeepsSavingOffUntilItsJobIsGone(t *testing.T) {
	f := newLiveFixture()
	f.backup.err, f.cl.deleteErr = errors.New("answer lost"), errors.New("cluster down")
	if err := f.a.startLiveBackup(context.Background(), "survival", ""); err == nil {
		t.Fatal("a failed start reported success")
	}
	frozen := f.cl.freezes["survival"]
	if frozen == nil || slices.Contains(f.console.got, "save-on") || strings.Join(f.cl.deleted, ",") != "survival/" {
		t.Fatalf("a Job may still copy the world: freeze %+v, console %v, deleted %v", frozen, f.console.got, f.cl.deleted)
	}

	f.cl.deleteErr = nil
	frozen.Started = f.a.now().Add(-liveUnrecordedGrace - time.Second)
	f.cl.progress["survival"] = LiveProgress{PodUID: "pod-1"}
	if err := f.a.SettleLiveBackups(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.cl.freezes["survival"] != nil || f.console.got[len(f.console.got)-1] != "save-on" || len(f.cl.deleted) != 2 {
		t.Fatalf("after the retry: freeze %+v, console %v, deleted %v", f.cl.freezes["survival"], f.console.got, f.cl.deleted)
	}
}

func TestLiveBackupThatCannotRestoreSavingIsRetried(t *testing.T) {
	f := newLiveFixture()
	f.console.fail["save-all flush"], f.console.fail["save-on"] = true, true
	if err := f.a.startLiveBackup(context.Background(), "survival", ""); err == nil {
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
	for name, progress := range map[string]LiveProgress{
		"restarted while copying":         {PodUID: "pod-2", JobExists: true},
		"restarted after the copy":        {PodUID: "pod-2", JobExists: true, StagingDone: true},
		"restarted, archive recorded":     {PodUID: "pod-2", JobExists: true, StagingDone: true, JobFinished: true},
		"stopped before the confirmation": {JobExists: true, StagingDone: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLiveFixture()
			torn := backupjob.BackupID("j1")
			f.repo.backups = []fakeBackup{
				{view: BackupView{ID: "bk-old", ServerName: "survival", Status: "present"}},
				{view: BackupView{ID: torn, ServerName: "survival", Status: "present"}},
			}
			f.cl.freezes["survival"] = &LiveFreeze{Server: "survival", Job: "j1", Started: f.a.now(), PodUID: "pod-1"}
			f.cl.progress["survival"] = progress
			if err := f.a.SettleLiveBackups(context.Background()); err != nil {
				t.Fatal(err)
			}
			progress.Dropped, progress.JobFinished = maintenance.BackupDroppedServerStopped, true
			f.cl.progress["survival"] = progress
			if err := f.a.SettleLiveBackups(context.Background()); err != nil {
				t.Fatal(err)
			}
			if strings.Join(f.cl.dropped, ",") != "j1/server_stopped" || len(f.cl.released) != 0 || f.cl.freezes["survival"] != nil || len(f.console.got) != 0 {
				t.Errorf("dropped %v, released %v, freeze %+v, console %v", f.cl.dropped, f.cl.released, f.cl.freezes["survival"], f.console.got)
			}
			if old, got := f.repo.backups[0].view.Status, f.repo.backups[1].view.Status; old != "present" || got == "present" {
				t.Errorf("older backup is %s, torn backup is %s; want only the torn one withdrawn", old, got)
			}
		})
	}

	f := newLiveFixture()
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

func TestSettleLiveBackupNeedsAnAnswerAfterTheCopy(t *testing.T) {
	for command, wasOff := range map[string]bool{"save-on": false, "list": true} {
		t.Run(command, func(t *testing.T) {
			f := newLiveFixture()
			f.cl.freezes["survival"] = &LiveFreeze{Server: "survival", Job: "j1", Started: f.a.now(), PodUID: "pod-1", WasOff: wasOff}
			f.cl.progress["survival"] = LiveProgress{PodUID: "pod-1", JobExists: true, StagingDone: true}
			f.console.fail[command] = true
			if err := f.a.SettleLiveBackups(context.Background()); err == nil || len(f.cl.released) != 0 || f.cl.freezes["survival"] == nil {
				t.Fatalf("a silent game confirmed the copy: err %v, released %v", err, f.cl.released)
			}

			f.cl.progress["survival"] = LiveProgress{PodUID: "pod-1", Restarts: 1, JobExists: true, StagingDone: true}
			if err := f.a.SettleLiveBackups(context.Background()); err != nil {
				t.Fatal(err)
			}
			if strings.Join(f.cl.dropped, ",") != "j1/server_stopped" || len(f.cl.released) != 0 {
				t.Fatalf("after the restart: dropped %v, released %v", f.cl.dropped, f.cl.released)
			}
		})
	}
}

func TestSettleLiveBackupDropsACopyMadeWhileTheGameSaved(t *testing.T) {
	f := newLiveFixture()
	f.repo.backups = []fakeBackup{{view: BackupView{ID: backupjob.BackupID("j1"), ServerName: "survival", Status: "present"}}}
	f.cl.freezes["survival"] = &LiveFreeze{Server: "survival", Job: "j1", Started: f.a.now(), PodUID: "pod-1"}
	f.cl.progress["survival"] = LiveProgress{PodUID: "pod-1", JobExists: true, StagingDone: true, Recording: true}
	// A game that shuts down turns saving on before its last save and still answers its console.
	f.console.replies["save-on"] = "Saving is already turned on"
	if err := f.a.SettleLiveBackups(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.cl.dropped, ",") != "j1/saving_resumed" || len(f.cl.released) != 0 || f.cl.freezes["survival"] == nil {
		t.Fatalf("dropped %v, released %v, freeze %+v; want the copy dropped and still watched", f.cl.dropped, f.cl.released, f.cl.freezes["survival"])
	}

	f.cl.progress["survival"] = LiveProgress{PodUID: "pod-1", JobExists: true, StagingDone: true, JobFinished: true, Dropped: maintenance.BackupDroppedSavingResumed}
	if err := f.a.SettleLiveBackups(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.repo.backups[0].view.Status == "present" || f.cl.freezes["survival"] != nil || len(f.repo.settings) != 0 {
		t.Errorf("backup is %s, freeze %+v, settings %v; want no trace of the torn copy", f.repo.backups[0].view.Status, f.cl.freezes["survival"], f.repo.settings)
	}
}

// The game answers that saving was still off only once, so the answer must outlast a failed write behind it.
func TestConfirmedCopyOutlastsAFailedWrite(t *testing.T) {
	copied := LiveProgress{PodUID: "pod-1", JobExists: true, StagingDone: true}
	released := copied
	released.Released = true
	for name, tc := range map[string]struct {
		fail, repair func(*liveFixture)
		next         LiveProgress
	}{
		"Job not labelled": {
			func(f *liveFixture) { f.cl.releaseErr = errors.New("cluster down") },
			func(f *liveFixture) { f.cl.releaseErr = nil }, copied,
		},
		"confirmation not stored": {
			func(f *liveFixture) { f.repo.failGetSetting = errors.New("database down") },
			func(f *liveFixture) { f.repo.failGetSetting = nil }, released,
		},
		"API replaced before the confirmation was stored": {
			func(f *liveFixture) { f.repo.failGetSetting = errors.New("database down") },
			func(f *liveFixture) {
				f.repo.failGetSetting = nil
				f.a = newTestAPI(f.repo, f.cl)
				f.a.Console = f.console
			}, released,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLiveFixture()
			f.cl.freezes["survival"] = &LiveFreeze{Server: "survival", Job: "j1", Started: f.a.now(), PodUID: "pod-1"}
			f.cl.progress["survival"] = copied
			tc.fail(f)
			if err := f.a.SettleLiveBackups(context.Background()); err == nil || f.cl.freezes["survival"] == nil || len(f.repo.settings) != 0 {
				t.Fatalf("err %v, freeze %+v, settings %v; want the failed write reported and still pending", err, f.cl.freezes["survival"], f.repo.settings)
			}

			tc.repair(f)
			f.console.replies["save-on"] = "Saving is already turned on"
			f.cl.progress["survival"] = tc.next
			if err := f.a.SettleLiveBackups(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(f.cl.dropped) != 0 || f.cl.freezes["survival"] != nil || strings.Join(f.cl.released, ",") != "j1" {
				t.Errorf("dropped %v, freeze %+v, released %v; want the good copy kept", f.cl.dropped, f.cl.freezes["survival"], f.cl.released)
			}
			if !strings.Contains(string(f.repo.settings[backupjob.ConfirmedKey]), backupjob.BackupID("j1")) {
				t.Errorf("settings = %v; want the waiting Job told that it may record the backup", f.repo.settings)
			}
		})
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
