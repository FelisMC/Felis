package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
)

var _ ServerSchedules = (*PGRepo)(nil)

func TestScheduleSaveFromAStaleReadIsRefused(t *testing.T) {
	a, _, _, _ := seedCollaboratorFixture(t, "Stopped", false)
	h := a.ExternalHandler()
	body := func(label, revision string) string {
		return `{"label":"` + label + `","steps":[{"type":"stop"}],"minute_of_day":240,"weekdays":127,` +
			`"timezone":"Asia/Shanghai","enabled":false` + revision + `}`
	}
	w := do(h, "POST", "/api/v1/servers/survival/schedules", body("nightly", ""), jsonHeader)
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", w.Code, w.Body)
	}
	var loaded struct {
		ID        int64           `json:"id"`
		UpdatedAt json.RawMessage `json:"updated_at"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &loaded); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/servers/survival/schedules/%d", loaded.ID)
	revision := `,"updated_at":` + string(loaded.UpdatedAt)

	if w := do(h, "PUT", path, body("edited in tab B", revision), jsonHeader); w.Code != http.StatusOK {
		t.Fatalf("first save = %d %s", w.Code, w.Body)
	}
	if w := do(h, "PUT", path, body("nightly", revision), jsonHeader); w.Code != http.StatusConflict || decodeErr(t, w) != "schedule_changed" {
		t.Fatalf("save from the same older read = %d %s, want 409 schedule_changed", w.Code, w.Body)
	}
	if got, _ := a.Schedules.GetSchedule(context.Background(), "survival", loaded.ID); got.Label != "edited in tab B" {
		t.Fatalf("label after the refused save = %q, want tab B's edit", got.Label)
	}
}

func TestScheduleOfAnAuthorWithoutAccessDoesNotRun(t *testing.T) {
	a, _, _, _ := seedCollaboratorFixture(t, "Running", false)
	schedules := a.Schedules.(*fakeSchedules)
	schedules.owners["survival"] = "u-srv-owner"
	schedules.barred = map[string]bool{"u-op": true}
	due := a.now()
	add := func(author string) int64 {
		return schedules.put(Schedule{Server: "survival", OwnerID: "u-srv-owner", AuthorID: author,
			Steps: []ScheduleStep{{Type: StepStop}}, Weekdays: 0x7f, Timezone: "UTC", Enabled: true, NextRunAt: &due})
	}
	barred, allowed := add("u-op"), add("u-mgr")
	if err := a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := schedules.rows[barred]; got.Enabled || got.RunCount != 0 || got.LastResult != ScheduleSkipped {
		t.Fatalf("a schedule saved by an account without access: %+v, want it switched off without a run", got)
	}
	if got := schedules.rows[allowed]; got.RunCount != 1 {
		t.Fatalf("a schedule saved by an account with access: %+v, want one run", got)
	}
}

func TestManualRunOfAnAuthorWithoutAccessIsRefused(t *testing.T) {
	a, _, cl, _ := seedCollaboratorFixture(t, "Running", false)
	schedules := a.Schedules.(*fakeSchedules)
	schedules.owners["survival"] = "u-srv-owner"
	schedules.barred = map[string]bool{"u-op": true}
	id := schedules.put(Schedule{Server: "survival", OwnerID: "u-srv-owner", AuthorID: "u-op",
		Steps: []ScheduleStep{{Type: StepRestart}}, Weekdays: 0x7f, Timezone: "UTC"})

	w := do(a.ExternalHandler(), "POST", fmt.Sprintf("/api/v1/servers/survival/schedules/%d/run", id), "", nil)
	if w.Code != http.StatusConflict || decodeErr(t, w) != "schedule_author_gone" {
		t.Fatalf("manual run = %d %s, want 409 schedule_author_gone", w.Code, w.Body)
	}
	if state, touched := cl.desired["survival"]; touched || schedules.rows[id].RunCount != 0 {
		t.Fatalf("the refused run set the server to %q and counts %d runs", state, schedules.rows[id].RunCount)
	}
}

// addDue adds a schedule of survival that is due now.
func (f *liveFixture) addDue(schedules *fakeSchedules, types ...string) int64 {
	steps := make([]ScheduleStep, len(types))
	for i, step := range types {
		steps[i].Type = step
	}
	return schedules.put(Schedule{Server: "survival", OwnerID: "owner1", Steps: steps,
		Weekdays: 0x7f, Timezone: "UTC", Enabled: true, NextRunAt: new(f.a.now())})
}

func TestSchedulesOfOneServerTakeTurns(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	schedules.owners["survival"] = "owner1"
	f.a.Schedules = schedules
	restart, backup := f.addDue(schedules, StepStop, StepStart), f.addDue(schedules, StepBackup)

	tick := func() {
		t.Helper()
		if err := f.a.RunSchedules(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	survival := f.cl.byName["survival"]
	f.a.Cluster = &hookedCluster{f.cl, func() { survival.DesiredState = string(v1alpha1.DesiredRunning) }}
	survival.DesiredState = string(v1alpha1.DesiredStopped)
	tick()
	if len(f.backup.live) != 0 || f.backup.calls != 0 {
		t.Fatal("the backup began while the restart was stopping the server")
	}

	survival.Phase, survival.Ready = string(v1alpha1.PhaseStopped), false
	tick()
	tick()
	if got := schedules.rows[restart]; got.LastResult != "" || f.cl.desired["survival"] != v1alpha1.DesiredRunning {
		t.Fatalf("restart before the server is ready: %+v, server asked to be %q", got, f.cl.desired["survival"])
	}
	if len(f.backup.live) != 0 || f.backup.calls != 0 {
		t.Fatal("the backup began while the restart was starting the server")
	}
	survival.Phase, survival.Ready = string(v1alpha1.PhaseRunning), true
	tick()
	if got := schedules.rows[restart]; got.RunState != "" || got.LastResult != ScheduleOK {
		t.Fatalf("restart once the server is ready: %+v", got)
	}
	if got := schedules.rows[backup]; len(f.backup.live)+f.backup.calls != 1 || got.LastResult == ScheduleFailed {
		t.Fatalf("backup after the restart: %+v, %d live and %d stopped backups", got, len(f.backup.live), f.backup.calls)
	}
}

// addBackingUp adds a schedule of survival whose backup step, the one at index step, has a running Job.
func (f *liveFixture) addBackingUp(schedules *fakeSchedules, step int, takenDown bool, types ...string) int64 {
	now := f.a.now()
	f.a.JobStatus = &fakeJobStatus{jobs: []AsyncJob{{Kind: "backup", State: string(JobStateRunning), Scheduled: true, StartedAt: now}}}
	id := f.addDue(schedules, types...)
	run := schedules.rows[id]
	run.NextRunAt = new(now.Add(24 * time.Hour))
	run.RunStep, run.RunState, run.RunResume, run.RunStepAt = step, phaseBackingUp, takenDown, &now
	return id
}

func TestOnlyABackupWaitsForABackupThatHasCopiedTheWorld(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	schedules.owners["survival"] = "owner1"
	f.a.Schedules = schedules
	archiving := f.addBackingUp(schedules, 0, false, StepBackup)
	f.addDue(schedules, StepStop)
	second := f.addDue(schedules, StepBackup)

	f.cl.fileAccessErr = &MaintenanceBusyError{Kind: "backup"}
	if err := f.a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	if state, touched := f.cl.desired["survival"]; touched {
		t.Fatalf("the server was asked to be %q while the backup copied its world", state)
	}
	f.cl.fileAccessErr = nil
	if err := f.a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := schedules.rows[archiving].RunState; got != phaseBackingUp || f.cl.desired["survival"] != v1alpha1.DesiredStopped {
		t.Fatalf("server asked to be %q with the first backup %q, want it stopped while that one archives", f.cl.desired["survival"], got)
	}
	if got := schedules.rows[second]; len(f.backup.live)+f.backup.calls != 0 || got.RunState != phaseQueued {
		t.Fatalf("second backup %q with %d backups started, want it to wait for the first", got.RunState, len(f.backup.live)+f.backup.calls)
	}
}

func TestAStopWaitsForABackupThatStartsTheServerAgain(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	schedules.owners["survival"] = "owner1"
	f.a.Schedules = schedules
	survival := f.cl.byName["survival"]
	survival.Phase, survival.Ready, survival.DesiredState = string(v1alpha1.PhaseStopped), false, string(v1alpha1.DesiredStopped)
	f.addBackingUp(schedules, 1, true, StepStop, StepBackup, StepStart)
	stop := f.addDue(schedules, StepStop)
	if err := f.a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := schedules.rows[stop]; got.RunState != phaseQueued {
		t.Fatalf("the stop ended as %q %q before the other task started the server again, want it to wait", got.LastResult, got.LastDetail)
	}
}

func TestAWeeklyTaskGoesOnAfterAClockChangeSkippedItsHour(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	schedules.owners["survival"] = "owner1"
	f.a.Schedules = schedules
	// Chile skips the first hour of 6 September 2026, a Sunday, so the run comes at 23:30 on Saturday.
	due := time.Date(2026, 9, 6, 3, 30, 0, 0, time.UTC)
	f.a.Now = func() time.Time { return due.Add(5 * time.Second) }
	weekly := Schedule{Server: "survival", OwnerID: "owner1", Steps: []ScheduleStep{{Type: StepBackup}},
		Weekdays: 1 << time.Sunday, MinuteOfDay: 30, Timezone: "America/Santiago", Enabled: true}
	withoutNext := schedules.put(weekly)
	weekly.NextRunAt = &due
	onTime := schedules.put(weekly)
	if err := f.a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	for id, runs := range map[int64]int{withoutNext: 0, onTime: 1} {
		if got := schedules.rows[id]; !sameTime(got.NextRunAt, due.AddDate(0, 0, 7)) || got.RunCount != runs {
			t.Fatalf("task %d ran %d times and runs next at %v, want %d and the Sunday after", id, got.RunCount, got.NextRunAt, runs)
		}
	}
}

// dueThen calls then after the due schedules were read, the place of a long live backup of another server.
type dueThen struct {
	*fakeSchedules
	then func()
}

func (d dueThen) DueSchedules(ctx context.Context, horizon time.Time) ([]DueSchedule, error) {
	due, err := d.fakeSchedules.DueSchedules(ctx, horizon)
	d.then()
	return due, err
}

func TestAServerStoppedByHandDuringATickStaysStopped(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	schedules.owners["survival"] = "owner1"
	f.a.Schedules = schedules
	id := f.addDue(schedules, StepStop, StepStart)
	if err := f.a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	survival := f.cl.byName["survival"]
	survival.Phase, survival.Ready, survival.DesiredState = string(v1alpha1.PhaseStopped), false, string(v1alpha1.DesiredStopped)
	f.cl.wakeErr["survival"] = &MaintenanceBusyError{Kind: "backup"}
	if err := f.a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := schedules.rows[id].RunState; got != phaseStarting {
		t.Fatalf("the restart is %q while the world is busy, want it to wait for the start", got)
	}
	delete(f.cl.wakeErr, "survival")

	f.a.Schedules = dueThen{schedules, func() { f.stopByHand(t) }}
	if err := f.a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.cl.desired["survival"]; got != v1alpha1.DesiredStopped || len(f.cl.started) > 0 {
		t.Fatalf("server asked to be %q after its owner stopped it, starts %v; want Stopped and no start", got, f.cl.started)
	}
	if got := schedules.rows[id]; got.RunState != "" || got.LastResult != ScheduleSkipped {
		t.Fatalf("the called-off run: state %q, result %q, want it ended as skipped", got.RunState, got.LastResult)
	}
}

// stopByHand stops survival through the API, as its owner does.
func (f *liveFixture) stopByHand(t *testing.T) {
	t.Helper()
	if w := do(f.a.ExternalHandler(), "POST", "/api/v1/servers/survival/stop", "", nil); w.Code != http.StatusAccepted {
		t.Errorf("stop = %d %s", w.Code, w.Body)
	}
	f.cl.byName["survival"].DesiredState = string(v1alpha1.DesiredStopped)
}

// hookedConsole calls before ahead of its first command.
type hookedConsole struct {
	*scriptedConsole
	before func()
}

func (c *hookedConsole) RunCommand(ctx context.Context, name, command string) (string, error) {
	if before := c.before; before != nil {
		c.before = nil
		before()
	}
	return c.scriptedConsole.RunCommand(ctx, name, command)
}

func TestAServerStoppedDuringItsBackupAttemptStaysStopped(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	schedules.owners["survival"] = "owner1"
	f.a.Schedules = schedules
	id := f.addDue(schedules, StepBackup)
	now := f.a.now()
	f.a.Now = func() time.Time { return now }
	tick := func() {
		t.Helper()
		if err := f.a.RunSchedules(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	f.console.unsent = true
	tick()
	now = now.Add(10 * time.Minute)
	f.a.Console = &hookedConsole{f.console, func() { f.stopByHand(t) }}
	tick()
	survival := f.cl.byName["survival"]
	survival.Phase, survival.Ready = string(v1alpha1.PhaseStopped), false
	tick()
	tick()
	if got := schedules.rows[id]; f.backup.calls != 1 || got.LastResult != ScheduleOK {
		t.Fatalf("%d backups of the stopped server, run %q %q, want one good backup", f.backup.calls, got.LastResult, got.LastDetail)
	}
	if got := f.cl.desired["survival"]; got != v1alpha1.DesiredStopped {
		t.Fatalf("server asked to be %q after its owner stopped it, want Stopped", got)
	}
}

// hookedCluster calls before ahead of the first request to start a server.
type hookedCluster struct {
	*liveCluster
	before func()
}

func (c *hookedCluster) SetDesiredState(ctx context.Context, name string, s v1alpha1.DesiredState) error {
	if before := c.before; before != nil && s == v1alpha1.DesiredRunning {
		c.before = nil
		before()
	}
	return c.liveCluster.SetDesiredState(ctx, name, s)
}

func TestAStopByHandWinsOverAScheduledStartInProgress(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	schedules.owners["survival"] = "owner1"
	f.a.Schedules = schedules
	f.a.Cluster = &hookedCluster{f.cl, func() { f.stopByHand(t) }}
	id := f.addDue(schedules, StepStop, StepStart)
	if err := f.a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	survival := f.cl.byName["survival"]
	survival.Phase, survival.Ready, survival.DesiredState = string(v1alpha1.PhaseStopped), false, string(v1alpha1.DesiredStopped)
	if err := f.a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := schedules.rows[id]; got.RunState != "" || got.LastResult != ScheduleSkipped {
		t.Fatalf("the called-off run: state %q, result %q, want it ended as skipped", got.RunState, got.LastResult)
	}
	if got := f.cl.desired["survival"]; got != v1alpha1.DesiredStopped {
		t.Fatalf("server asked to be %q after its owner stopped it, want Stopped", got)
	}
}

// heldCluster answers a check of the server's start with startErr.
type heldCluster struct {
	*liveCluster
	startErr error
}

func (c *heldCluster) CheckStart(context.Context, string) error { return c.startErr }

func (c *heldCluster) RestartPending(context.Context, string) (bool, error) { return false, nil }

func TestScheduledRestartWaitsForABusyWorldWithTheServerRunning(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	schedules.owners["survival"] = "owner1"
	f.a.Schedules = schedules
	held := &heldCluster{f.cl, &MaintenanceBusyError{Kind: "backup"}}
	f.a.Cluster = held
	id := f.addDue(schedules, StepRestart)
	tick := func() {
		t.Helper()
		if err := f.a.RunSchedules(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	tick()
	if state, touched := f.cl.desired["survival"]; touched || schedules.rows[id].LastResult != "" {
		t.Fatalf("a busy world set the server to %q and ended the run as %q", state, schedules.rows[id].LastResult)
	}
	held.startErr = nil
	tick()
	tick()
	if got := schedules.rows[id]; !slices.Equal(f.cl.retried, []string{"survival"}) || got.LastResult != ScheduleOK {
		t.Fatalf("restarts once the world was free = %v, run %q %q, want one", f.cl.retried, got.LastResult, got.LastDetail)
	}
	if got := f.cl.desired["survival"]; got != v1alpha1.DesiredRunning {
		t.Fatalf("the restart asked the server to be %q, want it kept Running", got)
	}
}

// waitingConsole answers survival only once creative received a command.
type waitingConsole struct {
	*scriptedConsole
	creative chan struct{}
}

func (c waitingConsole) RunCommand(_ context.Context, name, _ string) (string, error) {
	if name == "creative" {
		close(c.creative)
		return "", nil
	}
	select {
	case <-c.creative:
		return "", nil
	case <-time.After(5 * time.Second):
		return "", ErrConsoleUnavailable
	}
}

func TestASlowServerDoesNotHoldUpAnother(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	f.a.Repo.(*fakeRepo).byName["creative"] = &ServerRecord{Name: "creative", OwnerID: "owner1"}
	creative := *f.cl.byName["survival"]
	creative.Name = "creative"
	f.cl.byName["creative"] = &creative
	f.a.Schedules, f.a.Console = schedules, waitingConsole{f.console, make(chan struct{})}
	var ids []int64
	for _, server := range []string{"survival", "creative"} {
		schedules.owners[server] = "owner1"
		ids = append(ids, schedules.put(Schedule{Server: server, OwnerID: "owner1", Steps: []ScheduleStep{{Type: StepCommand, Command: "list"}},
			Weekdays: 0x7f, Timezone: "UTC", Enabled: true, NextRunAt: new(f.a.now())}))
	}
	if err := f.a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if got := schedules.rows[id]; got.LastResult != ScheduleOK {
			t.Fatalf("command of %s: %q %q, want both servers served side by side", got.Server, got.LastResult, got.LastDetail)
		}
	}
}

func TestScheduledBackupWaitsForABusyWorldWithoutStoppingTheServer(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	schedules.owners["survival"] = "owner1"
	f.a.Schedules = schedules
	id := f.addDue(schedules, StepBackup)

	f.cl.acquireErr = ErrMaintenanceInProgress
	if err := f.a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	if state, touched := f.cl.desired["survival"]; touched || schedules.rows[id].LastResult != "" {
		t.Fatalf("a busy world set the server to %q and ended the run as %q", state, schedules.rows[id].LastResult)
	}
	f.cl.acquireErr = nil
	if err := f.a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.backup.live) != 1 {
		t.Fatalf("live backups once the world was free = %v, want one", f.backup.live)
	}
}

func TestScheduledBackupStopsTheServerOnlyWhenTheConsoleStaysSilent(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	schedules.owners["survival"] = "owner1"
	f.a.Schedules = schedules
	id := f.addDue(schedules, StepBackup)
	now := f.a.now()
	f.a.Now = func() time.Time { return now }
	tick := func() {
		t.Helper()
		if err := f.a.RunSchedules(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	f.cl.acquireErr = ErrMaintenanceInProgress
	tick()
	now = now.Add(10 * time.Minute)
	f.cl.acquireErr, f.console.unsent = nil, true
	tick()
	if state, touched := f.cl.desired["survival"]; touched {
		t.Fatalf("one unanswered console command set the server to %q", state)
	}
	now = now.Add(10 * time.Minute)
	tick()
	if f.cl.desired["survival"] != v1alpha1.DesiredStopped {
		t.Fatal("the server was not stopped for its backup after 10 minutes without a console")
	}

	survival := f.cl.byName["survival"]
	survival.Phase, survival.Ready, survival.DesiredState = string(v1alpha1.PhaseStopped), false, string(v1alpha1.DesiredStopped)
	tick()
	if f.backup.calls != 1 {
		t.Fatalf("backups of the stopped server = %d, want 1", f.backup.calls)
	}
	tick()
	got := schedules.rows[id]
	if f.cl.desired["survival"] != v1alpha1.DesiredRunning || got.LastResult != ScheduleOK || got.LastDetail != "the server was stopped for the backup" {
		t.Fatalf("after the backup: server asked to be %q, run %q %q", f.cl.desired["survival"], got.LastResult, got.LastDetail)
	}
}

func TestCommandThatWaitedIsSentOnceWhenItsResultCannotBeStored(t *testing.T) {
	const command = "give Steve diamond 64"
	f, schedules := newLiveFixture(), newFakeSchedules()
	schedules.owners["survival"] = "owner1"
	f.a.Schedules = schedules
	now := f.a.now()
	f.a.Now = func() time.Time { return now }
	id := schedules.put(Schedule{Server: "survival", OwnerID: "owner1", Steps: []ScheduleStep{{Type: StepCommand, Command: command}},
		Weekdays: 0x7f, Timezone: "UTC", Enabled: true, NextRunAt: &now})
	tick := func(after time.Duration) {
		t.Helper()
		now = now.Add(after)
		if err := f.a.RunSchedules(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	f.cl.fileAccessErr = ErrMaintenanceInProgress
	tick(0)
	if len(f.console.got) != 0 {
		t.Fatalf("commands sent while a backup copies the world = %q, want none", f.console.got)
	}
	f.cl.fileAccessErr, schedules.finishErr = nil, errors.New("the database refuses writes")
	tick(15 * time.Second)
	tick(15 * time.Second)
	schedules.finishErr = nil
	tick(10 * time.Minute)
	if !slices.Equal(f.console.got, []string{command}) {
		t.Fatalf("commands sent = %q, want %q once", f.console.got, command)
	}
	if got := schedules.rows[id]; got.RunState != "" || got.LastResult != ScheduleFailed {
		t.Fatalf("run whose result was lost: state %q, result %q, want it ended as failed", got.RunState, got.LastResult)
	}
}

// fakeSchedules copies records and keys its compare-and-set transitions on the run position like PGRepo.
type fakeSchedules struct {
	mu        sync.Mutex // guards what the runner's workers use side by side
	rows      map[int64]*Schedule
	owners    map[string]string // server -> its owner now, for DueSchedules
	barred    map[string]bool   // accounts that lost access to every server
	finishErr error
	nextID    int64
	claims    int
}

func newFakeSchedules() *fakeSchedules {
	return &fakeSchedules{rows: map[int64]*Schedule{}, owners: map[string]string{}}
}

func cloneSchedule(s *Schedule) *Schedule {
	c := *s
	c.Steps = slices.Clone(s.Steps)
	for _, p := range []**time.Time{&c.RunOnceAt, &c.NextRunAt, &c.WarnedFor, &c.RunStepAt, &c.LastRunAt} {
		if *p != nil {
			*p = new(**p)
		}
	}
	return &c
}

func sameTime(p *time.Time, t time.Time) bool { return p != nil && p.Equal(t) }

func (f *fakeSchedules) put(s Schedule) int64 {
	f.nextID++
	s.ID = f.nextID
	f.rows[s.ID] = cloneSchedule(&s)
	return s.ID
}

func (f *fakeSchedules) ListSchedules(_ context.Context, server string) ([]Schedule, error) {
	var out []Schedule
	for _, r := range f.rows {
		if r.Server == server {
			out = append(out, *cloneSchedule(r))
		}
	}
	slices.SortFunc(out, func(a, b Schedule) int { return int(a.ID - b.ID) })
	return out, nil
}

func (f *fakeSchedules) GetSchedule(_ context.Context, server string, id int64) (*Schedule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[id]
	if !ok || r.Server != server {
		return nil, ErrNotFound
	}
	return cloneSchedule(r), nil
}

func (f *fakeSchedules) CreateSchedule(_ context.Context, s *Schedule, limit int) error {
	n := 0
	for _, r := range f.rows {
		if r.Server == s.Server {
			n++
		}
	}
	if n >= limit {
		return ErrScheduleLimit
	}
	s.CreatedAt = time.Unix(1_700_000_000, 0)
	s.UpdatedAt = s.CreatedAt
	s.ID = f.put(*s)
	return nil
}

// changeable returns the schedule unless a run is in progress; waiting also admits a run that waits.
func (f *fakeSchedules) changeable(server string, id int64, waiting bool) (*Schedule, error) {
	r, ok := f.rows[id]
	switch {
	case !ok || r.Server != server:
		return nil, ErrNotFound
	case r.RunState == "", waiting && slices.Contains([]string{phaseQueued, phaseDelaying, phaseRestartNotice}, r.RunState):
		return r, nil
	}
	return nil, ErrScheduleRunning
}

func (f *fakeSchedules) UpdateSchedule(_ context.Context, s *Schedule) error {
	stored, ok := f.rows[s.ID]
	r, err := f.changeable(s.Server, s.ID, ok && stored.Enabled && !s.Enabled)
	if err != nil {
		return err
	}
	if !s.UpdatedAt.Equal(r.UpdatedAt) {
		return ErrScheduleChanged
	}
	r.UpdatedAt = r.UpdatedAt.Add(time.Second)
	s.UpdatedAt = r.UpdatedAt
	if r.RunState != "" {
		r.RunStep, r.RunState, r.LastResult, r.LastDetail = 0, "", ScheduleSkipped, switchedOffDetail
		if r.RunResume {
			r.RunState = phaseReturning
		}
	} else if strings.HasPrefix(r.LastDetail, staleScheduleDetail) || strings.HasPrefix(r.LastDetail, authorGoneScheduleDetail) {
		r.LastDetail = ""
	}
	s.RunStep, s.RunState, s.LastResult, s.LastDetail = r.RunStep, r.RunState, r.LastResult, r.LastDetail
	if s.Enabled && !r.Enabled {
		r.RunCount = 0
	}
	c := cloneSchedule(s)
	r.OwnerID, r.AuthorID, r.Label, r.Steps = c.OwnerID, c.AuthorID, c.Label, c.Steps
	r.EveryMinutes, r.MinuteOfDay, r.Weekdays, r.Timezone = c.EveryMinutes, c.MinuteOfDay, c.Weekdays, c.Timezone
	r.RunOnceAt, r.MaxRuns, r.WarnMinutes = c.RunOnceAt, c.MaxRuns, c.WarnMinutes
	r.Enabled, r.NextRunAt, r.WarnedFor = c.Enabled, c.NextRunAt, nil
	return nil
}

func (f *fakeSchedules) DeleteSchedule(_ context.Context, server string, id int64) error {
	r, err := f.changeable(server, id, true)
	if err != nil {
		return err
	}
	if r.RunResume {
		return ErrScheduleRunning
	}
	delete(f.rows, id)
	return nil
}

func (f *fakeSchedules) RepeatingAfter(_ context.Context, now time.Time) ([]Schedule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Schedule
	for _, r := range f.rows {
		if r.RunState != "" || !r.Enabled || r.RunOnceAt != nil {
			continue
		}
		if r.NextRunAt == nil && !r.final() || r.NextRunAt != nil && r.NextRunAt.After(now) {
			out = append(out, *cloneSchedule(r))
		}
	}
	return out, nil
}

func (f *fakeSchedules) RescheduleRun(_ context.Context, id int64, from *time.Time, to time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[id]
	if !ok || r.RunState != "" || !r.Enabled || (r.NextRunAt == nil) != (from == nil) || from != nil && !r.NextRunAt.Equal(*from) {
		return false, nil
	}
	r.NextRunAt, r.WarnedFor = new(to), nil
	return true, nil
}

func (f *fakeSchedules) RestoreMissedOnce(_ context.Context, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rows {
		if r.RunState == "" && !r.Enabled && r.LastResult == ScheduleMissed && r.RunOnceAt != nil && r.RunOnceAt.After(now) && r.UpdatedAt.After(*r.RunOnceAt) {
			r.Enabled, r.NextRunAt, r.WarnedFor = true, new(*r.RunOnceAt), nil
			r.LastRunAt, r.LastResult, r.LastDetail, r.UpdatedAt = nil, "", "", now
		}
	}
	return nil
}

func (f *fakeSchedules) withAccess(r *Schedule) DueSchedule {
	return DueSchedule{Schedule: *cloneSchedule(r), ServerOwner: f.owners[r.Server], AuthorLostAccess: f.barred[r.AuthorID]}
}

func (f *fakeSchedules) ScheduleToRun(_ context.Context, server string, id int64) (*DueSchedule, error) {
	r, ok := f.rows[id]
	if !ok || r.Server != server {
		return nil, ErrNotFound
	}
	return new(f.withAccess(r)), nil
}

func (f *fakeSchedules) OtherRunsWorking(_ context.Context, server string, id int64) ([]Schedule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Schedule
	for _, r := range f.rows {
		if r.Server == server && r.ID != id && !slices.Contains([]string{"", phaseQueued, phaseDelaying}, r.RunState) {
			out = append(out, *cloneSchedule(r))
		}
	}
	return out, nil
}

func (f *fakeSchedules) DownForBackup(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var servers []string
	for _, r := range f.rows {
		if slices.Contains([]string{phaseTakingDown, phaseStopping, phaseBackupStopping, phaseBackupWaiting}, r.RunState) && backsUpWhileDown(r) {
			servers = append(servers, r.Server)
		}
	}
	return servers, nil
}

func (f *fakeSchedules) DueSchedules(_ context.Context, horizon time.Time) ([]DueSchedule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []DueSchedule
	for _, r := range f.rows {
		if r.RunState != "" || (r.Enabled && r.NextRunAt != nil && !r.NextRunAt.After(horizon)) {
			out = append(out, f.withAccess(r))
		}
	}
	slices.SortFunc(out, func(a, b DueSchedule) int {
		if (a.RunState == "") != (b.RunState == "") {
			if a.RunState != "" {
				return -1
			}
			return 1
		}
		if a.NextRunAt != nil && b.NextRunAt != nil && !a.NextRunAt.Equal(*b.NextRunAt) {
			return a.NextRunAt.Compare(*b.NextRunAt)
		}
		return int(a.ID - b.ID)
	})
	return out, nil
}

func (r *Schedule) final() bool {
	return r.RunOnceAt != nil || (r.MaxRuns > 0 && r.RunCount >= r.MaxRuns)
}

func (f *fakeSchedules) ClaimScheduleRun(_ context.Context, id int64, due, next *time.Time, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[id]
	if !ok || r.RunState != "" {
		return false, nil
	}
	if due != nil {
		if !r.Enabled || !sameTime(r.NextRunAt, *due) {
			return false, nil
		}
		r.NextRunAt, r.WarnedFor = nil, nil
		if next != nil {
			r.NextRunAt = new(*next)
		}
	}
	f.claims++
	r.RunCount++
	if r.final() {
		r.NextRunAt = nil
	}
	r.RunStep, r.RunState, r.RunResume, r.RunStepAt = 0, phaseClaimed, false, new(now)
	r.LastRunAt, r.LastResult, r.LastDetail = new(now), "", ""
	return true, nil
}

func (f *fakeSchedules) at(id int64, pos RunPos) (*Schedule, bool) {
	r, ok := f.rows[id]
	if !ok || pos.Phase == "" || r.RunStep != pos.Step || r.RunState != pos.Phase {
		return nil, false
	}
	return r, true
}

func (f *fakeSchedules) AdvanceScheduleRun(_ context.Context, id int64, from, to RunPos, resume bool, result, detail string, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.at(id, from)
	if !ok {
		return false, nil
	}
	r.RunStep, r.RunState, r.RunResume, r.RunStepAt = to.Step, to.Phase, resume, new(now)
	r.LastResult, r.LastDetail = cmp.Or(result, r.LastResult), cmp.Or(detail, r.LastDetail)
	return true, nil
}

func (f *fakeSchedules) FinishScheduleRun(_ context.Context, id int64, from RunPos, result, detail string, next *time.Time, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.finishErr != nil {
		return false, f.finishErr
	}
	r, ok := f.at(id, from)
	if !ok {
		return false, nil
	}
	switch {
	case r.final():
		if r.Enabled {
			r.UpdatedAt = r.UpdatedAt.Add(time.Second)
		}
		r.Enabled, r.NextRunAt = false, nil
	case r.Enabled && r.NextRunAt != nil && r.NextRunAt.Before(now):
		r.NextRunAt = nil
		if next != nil {
			r.NextRunAt = new(*next)
		}
	}
	r.RunStep, r.RunState, r.RunResume, r.RunStepAt = 0, "", false, nil
	r.LastResult, r.LastDetail = result, detail
	return true, nil
}

func (f *fakeSchedules) CallOffRestarts(_ context.Context, server, detail string) error {
	for _, r := range f.rows {
		if r.Server == server && r.RunState != "" && (r.RunResume || startsAgain(r)) {
			r.RunStep, r.RunState, r.RunResume, r.RunStepAt = 0, "", false, nil
			r.LastResult, r.LastDetail = ScheduleSkipped, detail
		}
	}
	return nil
}

func (f *fakeSchedules) MissScheduleRun(_ context.Context, id int64, due time.Time, next *time.Time, detail string) (bool, error) {
	r, ok := f.rows[id]
	if !ok || r.RunState != "" || !r.Enabled || !sameTime(r.NextRunAt, due) {
		return false, nil
	}
	r.NextRunAt, r.WarnedFor, r.Enabled = nil, nil, next != nil
	if next != nil {
		r.NextRunAt = new(*next)
	}
	r.LastRunAt, r.LastResult, r.LastDetail = new(due), ScheduleMissed, detail
	if next == nil {
		r.UpdatedAt = r.UpdatedAt.Add(time.Second)
	}
	return true, nil
}

func (f *fakeSchedules) WarnScheduleRun(_ context.Context, id int64, due time.Time) (bool, error) {
	r, ok := f.rows[id]
	if !ok || r.RunState != "" || !r.Enabled || !sameTime(r.NextRunAt, due) || sameTime(r.WarnedFor, due) {
		return false, nil
	}
	r.WarnedFor = new(due)
	return true, nil
}

func (f *fakeSchedules) UnmailedFailures(context.Context) ([]Schedule, error) { return nil, nil }

func (f *fakeSchedules) SettleFailures(context.Context, []int64, bool) error { return nil }

func (f *fakeSchedules) DisableSchedule(_ context.Context, id int64, detail string) (bool, error) {
	r, ok := f.rows[id]
	if !ok || r.RunState != "" || !r.Enabled {
		return false, nil
	}
	r.Enabled, r.NextRunAt, r.WarnedFor = false, nil, nil
	r.LastResult, r.LastDetail = ScheduleSkipped, detail
	r.UpdatedAt = r.UpdatedAt.Add(time.Second)
	return true, nil
}
