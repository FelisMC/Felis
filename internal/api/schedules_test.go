package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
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
func (f *liveFixture) addDue(schedules *fakeSchedules, step string) int64 {
	return schedules.put(Schedule{Server: "survival", OwnerID: "owner1", Steps: []ScheduleStep{{Type: step}},
		Weekdays: 0x7f, Timezone: "UTC", Enabled: true, NextRunAt: new(f.a.now())})
}

func TestSchedulesOfOneServerTakeTurns(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	schedules.owners["survival"] = "owner1"
	f.a.Schedules = schedules
	restart, backup := f.addDue(schedules, StepRestart), f.addDue(schedules, StepBackup)

	tick := func() {
		t.Helper()
		if err := f.a.RunSchedules(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	survival := f.cl.byName["survival"]
	survival.DesiredState = string(v1alpha1.DesiredStopped)
	tick()
	if len(f.backup.live) != 0 || f.backup.calls != 0 {
		t.Fatal("the backup began while the restart was stopping the server")
	}

	survival.Phase, survival.Ready = string(v1alpha1.PhaseStopped), false
	tick()
	if got := schedules.rows[restart]; got.RunState != "" || got.LastResult != ScheduleOK || f.cl.desired["survival"] != v1alpha1.DesiredRunning {
		t.Fatalf("restart after the server stopped: %+v, server asked to be %q", got, f.cl.desired["survival"])
	}
	survival.Phase, survival.Ready, survival.DesiredState = string(v1alpha1.PhaseRunning), true, string(v1alpha1.DesiredRunning)
	tick()
	if got := schedules.rows[backup]; len(f.backup.live)+f.backup.calls != 1 || got.LastResult == ScheduleFailed {
		t.Fatalf("backup after the restart: %+v, %d live and %d stopped backups", got, len(f.backup.live), f.backup.calls)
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
	id := f.addDue(schedules, StepRestart)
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

	f.a.Schedules = dueThen{schedules, func() {
		if w := do(f.a.ExternalHandler(), "POST", "/api/v1/servers/survival/stop", "", nil); w.Code != http.StatusAccepted {
			t.Fatalf("stop = %d %s", w.Code, w.Body)
		}
	}}
	if err := f.a.RunSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.cl.desired["survival"]; got != v1alpha1.DesiredStopped {
		t.Fatalf("server asked to be %q after its owner stopped it, want Stopped", got)
	}
	if got := schedules.rows[id]; got.RunState != "" || got.LastResult != ScheduleSkipped {
		t.Fatalf("the called-off run: state %q, result %q, want it ended as skipped", got.RunState, got.LastResult)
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

func (f *fakeSchedules) idle(server string, id int64) (*Schedule, error) {
	r, ok := f.rows[id]
	switch {
	case !ok || r.Server != server:
		return nil, ErrNotFound
	case r.RunState != "":
		return nil, ErrScheduleRunning
	}
	return r, nil
}

func (f *fakeSchedules) UpdateSchedule(_ context.Context, s *Schedule) error {
	r, err := f.idle(s.Server, s.ID)
	if err != nil {
		return err
	}
	if !s.UpdatedAt.Equal(r.UpdatedAt) {
		return ErrScheduleChanged
	}
	r.UpdatedAt = r.UpdatedAt.Add(time.Second)
	s.UpdatedAt = r.UpdatedAt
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
	if _, err := f.idle(server, id); err != nil {
		return err
	}
	delete(f.rows, id)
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

func (f *fakeSchedules) OtherRunWorking(_ context.Context, server string, id int64) (bool, error) {
	for _, r := range f.rows {
		if r.Server == server && r.ID != id && !slices.Contains([]string{"", phaseQueued, phaseDelaying}, r.RunState) {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeSchedules) DueSchedules(_ context.Context, horizon time.Time) ([]DueSchedule, error) {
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
	r, ok := f.at(id, from)
	if !ok {
		return false, nil
	}
	r.RunStep, r.RunState, r.RunResume, r.RunStepAt = to.Step, to.Phase, resume, new(now)
	r.LastResult, r.LastDetail = cmp.Or(result, r.LastResult), cmp.Or(detail, r.LastDetail)
	return true, nil
}

func (f *fakeSchedules) FinishScheduleRun(_ context.Context, id int64, from RunPos, result, detail string, next *time.Time, now time.Time) (bool, error) {
	if f.finishErr != nil {
		return false, f.finishErr
	}
	r, ok := f.at(id, from)
	if !ok {
		return false, nil
	}
	switch {
	case r.final():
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
		if r.Server == server && r.RunResume {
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
