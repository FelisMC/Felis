package api

import (
	"context"
	"slices"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
)

var _ ServerSchedules = (*PGRepo)(nil)

// fakeSchedules copies records and keys its compare-and-set transitions on the run position like PGRepo.
type fakeSchedules struct {
	rows   map[int64]*Schedule
	owners map[string]string // server -> its owner now, for DueSchedules
	nextID int64
	claims int
}

func newFakeSchedules() *fakeSchedules {
	return &fakeSchedules{rows: map[int64]*Schedule{}, owners: map[string]string{}}
}

func cloneSchedule(s *Schedule) *Schedule {
	c := *s
	c.Steps = slices.Clone(s.Steps)
	for _, p := range []**time.Time{&c.RunOnceAt, &c.NextRunAt, &c.WarnedFor, &c.RunStepAt, &c.LastRunAt} {
		if *p != nil {
			*p = ptrTime(**p)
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

// row reads a schedule back for a test's assertions.
func (f *fakeSchedules) row(t *testing.T, id int64) *Schedule {
	t.Helper()
	r, ok := f.rows[id]
	if !ok {
		t.Fatalf("schedule %d is gone", id)
	}
	return cloneSchedule(r)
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

func (f *fakeSchedules) DueSchedules(_ context.Context, horizon time.Time) ([]DueSchedule, error) {
	var out []DueSchedule
	for _, r := range f.rows {
		if r.RunState != "" || (r.Enabled && r.NextRunAt != nil && !r.NextRunAt.After(horizon)) {
			out = append(out, DueSchedule{Schedule: *cloneSchedule(r), ServerOwner: f.owners[r.Server]})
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
			r.NextRunAt = ptrTime(*next)
		}
	}
	f.claims++
	r.RunCount++
	if r.final() {
		r.NextRunAt = nil
	}
	r.RunStep, r.RunState, r.RunResume, r.RunStepAt = 0, phaseClaimed, false, ptrTime(now)
	r.LastRunAt, r.LastResult, r.LastDetail = ptrTime(now), "", ""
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
	r.RunStep, r.RunState, r.RunResume, r.RunStepAt = to.Step, to.Phase, resume, ptrTime(now)
	if result != "" {
		r.LastResult, r.LastDetail = result, detail
	}
	return true, nil
}

func (f *fakeSchedules) FinishScheduleRun(_ context.Context, id int64, from RunPos, result, detail string, next *time.Time, now time.Time) (bool, error) {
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
			r.NextRunAt = ptrTime(*next)
		}
	}
	r.RunStep, r.RunState, r.RunResume, r.RunStepAt = 0, "", false, nil
	r.LastResult, r.LastDetail = result, detail
	return true, nil
}

func (f *fakeSchedules) MissScheduleRun(_ context.Context, id int64, due time.Time, next *time.Time, detail string) (bool, error) {
	r, ok := f.rows[id]
	if !ok || r.RunState != "" || !r.Enabled || !sameTime(r.NextRunAt, due) {
		return false, nil
	}
	r.NextRunAt, r.WarnedFor, r.Enabled = nil, nil, next != nil
	if next != nil {
		r.NextRunAt = ptrTime(*next)
	}
	r.LastRunAt, r.LastResult, r.LastDetail = ptrTime(due), ScheduleMissed, detail
	return true, nil
}

func (f *fakeSchedules) WarnScheduleRun(_ context.Context, id int64, due time.Time) (bool, error) {
	r, ok := f.rows[id]
	if !ok || r.RunState != "" || !r.Enabled || !sameTime(r.NextRunAt, due) || sameTime(r.WarnedFor, due) {
		return false, nil
	}
	r.WarnedFor = ptrTime(due)
	return true, nil
}

func (f *fakeSchedules) DisableSchedule(_ context.Context, id int64, detail string) (bool, error) {
	r, ok := f.rows[id]
	if !ok || r.RunState != "" || !r.Enabled {
		return false, nil
	}
	r.Enabled, r.NextRunAt, r.WarnedFor = false, nil, nil
	r.LastResult, r.LastDetail = ScheduleSkipped, detail
	return true, nil
}

// schedRig fixes time at 2026-09-28 03:00 UTC with a running survival server owned by owner1.
type schedRig struct {
	a     *API
	repo  *fakeRepo
	cl    *fakeCluster
	st    *fakeSchedules
	con   *fakeConsole
	b     *fakeScheduledBackuper
	jobs  *fakeJobStatus
	clock time.Time
}

var schedT0 = time.Date(2026, 9, 28, 3, 0, 0, 0, time.UTC)

func newSchedRig(t *testing.T) *schedRig {
	t.Helper()
	r := &schedRig{repo: newFakeRepo(), cl: newFakeCluster(), st: newFakeSchedules(), con: &fakeConsole{},
		b: &fakeScheduledBackuper{}, jobs: &fakeJobStatus{}, clock: schedT0}
	r.repo.byName["survival"] = &ServerRecord{Name: "survival", OwnerID: "owner1"}
	r.cl.byName["survival"] = &ServerInfo{Name: "survival", Phase: string(v1alpha1.PhaseRunning), Ready: true,
		DesiredState: string(v1alpha1.DesiredRunning)}
	r.st.owners["survival"] = "owner1"
	r.a = newTestAPI(r.repo, r.cl)
	r.a.Now = func() time.Time { return r.clock }
	r.a.Schedules, r.a.Console, r.a.Backuper, r.a.JobStatus = r.st, r.con, r.b, r.jobs
	return r
}

// schedule stores a schedule of survival owned by owner1, due at due; a command step says hi.
func (r *schedRig) schedule(types []string, due time.Time, edit ...func(*Schedule)) int64 {
	s := Schedule{Server: "survival", OwnerID: "owner1", MinuteOfDay: due.Hour()*60 + due.Minute(),
		Weekdays: 0x7f, Timezone: "UTC", Enabled: true, NextRunAt: ptrTime(due), CreatedBy: "owner1@example.net"}
	for _, ty := range types {
		st := ScheduleStep{Type: ty}
		switch ty {
		case StepCommand:
			st.Command = "say hi"
		case StepDelay:
			st.Seconds = 60
		}
		s.Steps = append(s.Steps, st)
	}
	for _, e := range edit {
		e(&s)
	}
	return r.st.put(s)
}

func (r *schedRig) tick(t *testing.T) {
	t.Helper()
	if err := r.a.RunSchedules(context.Background()); err != nil {
		t.Fatalf("RunSchedules: %v", err)
	}
}
