package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"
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

// fakeSchedules copies records and keys its compare-and-set transitions on the run position like PGRepo.
type fakeSchedules struct {
	rows   map[int64]*Schedule
	owners map[string]string // server -> its owner now, for DueSchedules
	barred map[string]bool   // accounts that lost access to every server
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

func (f *fakeSchedules) DueSchedules(_ context.Context, horizon time.Time) ([]DueSchedule, error) {
	var out []DueSchedule
	for _, r := range f.rows {
		if r.RunState != "" || (r.Enabled && r.NextRunAt != nil && !r.NextRunAt.After(horizon)) {
			out = append(out, DueSchedule{Schedule: *cloneSchedule(r), ServerOwner: f.owners[r.Server], AuthorLostAccess: f.barred[r.AuthorID]})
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
	r.UpdatedAt = r.UpdatedAt.Add(time.Second)
	return true, nil
}
