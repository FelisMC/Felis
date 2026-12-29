//go:build pgint

package pgint

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/reaper"
)

func newSchedule(server, owner, step string, next *time.Time) *api.Schedule {
	return &api.Schedule{Server: server, OwnerID: owner, Label: "每晚", Steps: []api.ScheduleStep{{Type: step}}, MinuteOfDay: 240,
		Weekdays: 0x7f, Timezone: "Asia/Shanghai", WarnMinutes: 5, Enabled: next != nil, NextRunAt: next,
		CreatedBy: "pgint"}
}

func mustCreateSchedule(t *testing.T, s *api.Schedule) *api.Schedule {
	t.Helper()
	if err := repo.CreateSchedule(context.Background(), s, 20); err != nil {
		t.Fatalf("CreateSchedule(%v on %s): %v", s.Steps, s.Server, err)
	}
	return s
}

func mustGetSchedule(t *testing.T, server string, id int64) *api.Schedule {
	t.Helper()
	s, err := repo.GetSchedule(context.Background(), server, id)
	if err != nil {
		t.Fatalf("GetSchedule(%d): %v", id, err)
	}
	return s
}

// runView is the run columns of a schedule, for exact comparisons.
func runView(s *api.Schedule) string {
	ts := func(p *time.Time) string {
		if p == nil {
			return "-"
		}
		return p.UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf("state=%d:%q resume=%v step=%s last=%s result=%q detail=%q next=%s warned=%s enabled=%v runs=%d",
		s.RunStep, s.RunState, s.RunResume, ts(s.RunStepAt), ts(s.LastRunAt), s.LastResult, s.LastDetail,
		ts(s.NextRunAt), ts(s.WarnedFor), s.Enabled, s.RunCount)
}

func applied(t *testing.T, what string, ok bool, err error, want bool) {
	t.Helper()
	if err != nil || ok != want {
		t.Fatalf("%s = %v, %v; want applied=%v", what, ok, err, want)
	}
}

var claimed = api.RunPos{Step: 0, Phase: "claimed"}

func mustClaim(t *testing.T, id int64, due, next *time.Time, now time.Time) (bool, error) {
	t.Helper()
	return repo.ClaimScheduleRun(context.Background(), id, due, next, now)
}

func TestScheduleStoreRunCAS(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "sch-cas")
	name := "scc-" + suffix(t)
	seedOwnedServer(t, name, u.ID, false)
	t0 := mustNow().Truncate(time.Second)
	due, next, later := t0.Add(-time.Minute), t0.Add(23*time.Hour), t0.Add(47*time.Hour)
	s := mustCreateSchedule(t, newSchedule(name, u.ID, api.StepBackup, &due))
	ts := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }

	// Warned once for the run due then.
	ok, err := repo.WarnScheduleRun(ctx, s.ID, next)
	applied(t, "warn for another due time", ok, err, false)
	ok, err = repo.WarnScheduleRun(ctx, s.ID, due)
	applied(t, "warn", ok, err, true)
	ok, err = repo.WarnScheduleRun(ctx, s.ID, due)
	applied(t, "second warn", ok, err, false)

	// A claim for another due time loses; the right one wins once.
	ok, err = mustClaim(t, s.ID, &next, &later, t0)
	applied(t, "claim a stale due time", ok, err, false)
	ok, err = mustClaim(t, s.ID, &due, &next, t0)
	applied(t, "claim", ok, err, true)
	ok, err = mustClaim(t, s.ID, &due, &next, t0)
	applied(t, "second claim", ok, err, false)
	ok, err = mustClaim(t, s.ID, nil, nil, t0)
	applied(t, "claim on request during a run", ok, err, false)
	if got, want := runView(mustGetSchedule(t, name, s.ID)),
		fmt.Sprintf(`state=0:"claimed" resume=false step=%s last=%s result="" detail="" next=%s warned=- enabled=true runs=1`, ts(t0), ts(t0), ts(next)); got != want {
		t.Fatalf("after claim %s\nwant %s", got, want)
	}

	// Advance from the wrong step loses; the right one keeps the outcome so far unless it brings one.
	t1 := t0.Add(time.Minute)
	stopping, starting := api.RunPos{Step: 0, Phase: "backup_stopping"}, api.RunPos{Step: 0, Phase: "starting"}
	ok, err = repo.AdvanceScheduleRun(ctx, s.ID, stopping, api.RunPos{Step: 0, Phase: "backup_restart"}, true, "", "", t1)
	applied(t, "advance from the wrong phase", ok, err, false)
	ok, err = repo.AdvanceScheduleRun(ctx, s.ID, api.RunPos{Step: 1, Phase: "claimed"}, stopping, true, "", "", t1)
	applied(t, "advance from the wrong step", ok, err, false)
	ok, err = repo.AdvanceScheduleRun(ctx, s.ID, claimed, stopping, true, "", "", t1)
	applied(t, "advance", ok, err, true)
	t2 := t1.Add(time.Minute)
	ok, err = repo.AdvanceScheduleRun(ctx, s.ID, stopping, starting, true, api.ScheduleFailed, "the backup failed: x", t2)
	applied(t, "advance with an outcome", ok, err, true)
	t3 := t2.Add(time.Minute)
	ok, err = repo.AdvanceScheduleRun(ctx, s.ID, starting, starting, true, "", "", t3)
	applied(t, "advance without one", ok, err, true)
	if got, want := runView(mustGetSchedule(t, name, s.ID)),
		fmt.Sprintf(`state=0:"starting" resume=true step=%s last=%s result="failed" detail="the backup failed: x" next=%s warned=- enabled=true runs=1`, ts(t3), ts(t0), ts(next)); got != want {
		t.Fatalf("after advancing %s\nwant %s", got, want)
	}
	if _, err := db.ExecContext(ctx, `UPDATE server_schedules SET run_step_at = NULL WHERE id = $1`, s.ID); err == nil ||
		!strings.Contains(err.Error(), "check") {
		t.Fatalf("a run step without its time = %v, want a check violation", err)
	}

	// Finish from the wrong step, or from none, loses.
	ok, err = repo.FinishScheduleRun(ctx, s.ID, stopping, api.ScheduleOK, "", nil, t3)
	applied(t, "finish from the wrong phase", ok, err, false)
	ok, err = repo.FinishScheduleRun(ctx, s.ID, starting, api.ScheduleFailed, "done", &later, t3)
	applied(t, "finish", ok, err, true)
	ok, err = repo.FinishScheduleRun(ctx, s.ID, api.RunPos{}, api.ScheduleOK, "", nil, t3)
	applied(t, "finish an idle schedule", ok, err, false)
	if got, want := runView(mustGetSchedule(t, name, s.ID)),
		fmt.Sprintf(`state=0:"" resume=false step=- last=%s result="failed" detail="done" next=%s warned=- enabled=true runs=1`, ts(t0), ts(next)); got != want {
		t.Fatalf("after finishing %s\nwant %s", got, want)
	}

	// A run on request leaves the next run alone and works while disabled.
	ok, err = mustClaim(t, s.ID, nil, nil, t3)
	applied(t, "claim on request", ok, err, true)
	if g := mustGetSchedule(t, name, s.ID); g.NextRunAt == nil || !g.NextRunAt.Equal(next) || g.RunState != "claimed" || g.LastResult != "" || g.RunCount != 2 {
		t.Fatalf("after a claim on request %s", runView(g))
	}
	ok, err = repo.DisableSchedule(ctx, s.ID, "x")
	applied(t, "disable during a run", ok, err, false)
	ok, err = repo.WarnScheduleRun(ctx, s.ID, next)
	applied(t, "warn during a run", ok, err, false)
	ok, err = mustClaim(t, s.ID, &next, &later, t3)
	applied(t, "claim the due run during a run on request", ok, err, false)
	ok, err = repo.MissScheduleRun(ctx, s.ID, next, &later, "x")
	applied(t, "miss during a run", ok, err, false)
	ok, err = repo.FinishScheduleRun(ctx, s.ID, claimed, api.ScheduleOK, "", nil, t3)
	applied(t, "finish the run on request", ok, err, true)

	// Missed: only the run due then, recorded at its due time.
	ok, err = repo.MissScheduleRun(ctx, s.ID, due, &later, "x")
	applied(t, "miss a stale due time", ok, err, false)
	ok, err = repo.WarnScheduleRun(ctx, s.ID, next)
	applied(t, "warn the next run", ok, err, true)
	ok, err = repo.MissScheduleRun(ctx, s.ID, next, &later, "felis-api was down")
	applied(t, "miss", ok, err, true)
	if got, want := runView(mustGetSchedule(t, name, s.ID)),
		fmt.Sprintf(`state=0:"" resume=false step=- last=%s result="missed" detail="felis-api was down" next=%s warned=- enabled=true runs=2`, ts(next), ts(later)); got != want {
		t.Fatalf("after a miss %s\nwant %s", got, want)
	}

	// Disabled: once, and a disabled schedule is neither claimed nor missed.
	ok, err = repo.DisableSchedule(ctx, s.ID, "new owner")
	applied(t, "disable", ok, err, true)
	ok, err = repo.DisableSchedule(ctx, s.ID, "again")
	applied(t, "second disable", ok, err, false)
	if got, want := runView(mustGetSchedule(t, name, s.ID)),
		fmt.Sprintf(`state=0:"" resume=false step=- last=%s result="skipped" detail="new owner" next=- warned=- enabled=false runs=2`, ts(next)); got != want {
		t.Fatalf("after disabling %s\nwant %s", got, want)
	}
	if _, err := db.ExecContext(ctx, `UPDATE server_schedules SET next_run_at = $2 WHERE id = $1`, s.ID, later); err != nil {
		t.Fatal(err)
	}
	ok, err = mustClaim(t, s.ID, &later, &later, t3)
	applied(t, "claim a disabled schedule's due run", ok, err, false)
	ok, err = repo.MissScheduleRun(ctx, s.ID, later, &later, "x")
	applied(t, "miss a disabled schedule's run", ok, err, false)
	ok, err = repo.WarnScheduleRun(ctx, s.ID, later)
	applied(t, "warn a disabled schedule's run", ok, err, false)
}

func TestStoppingByHandKeepsAFailureAndMovesAPassedRun(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "sch-off")
	name := "sco-" + suffix(t)
	seedOwnedServer(t, name, u.ID, false)
	now := mustNow().Truncate(time.Second)
	due, passed := now.Add(-2*time.Hour), now.Add(-time.Minute)
	takenDown := func(phase, result, detail string) int64 {
		t.Helper()
		s := mustCreateSchedule(t, newSchedule(name, u.ID, api.StepRestart, &due))
		ok, err := mustClaim(t, s.ID, &due, &passed, due)
		applied(t, "claim", ok, err, true)
		ok, err = repo.AdvanceScheduleRun(ctx, s.ID, claimed, api.RunPos{Step: 0, Phase: phase}, true, result, detail, due)
		applied(t, "take the server down", ok, err, true)
		return s.ID
	}
	stopping, failed := takenDown("stopping", "", ""), takenDown("returning", api.ScheduleFailed, "the backup failed: "+strings.Repeat("x", 480))

	if err := repo.CallOffRestarts(ctx, name, "stopped by hand"); err != nil {
		t.Fatalf("CallOffRestarts: %v", err)
	}
	for id, result := range map[int64]string{stopping: api.ScheduleSkipped, failed: api.ScheduleFailed} {
		g := mustGetSchedule(t, name, id)
		if g.RunState != "" || g.RunResume || g.LastResult != result || !strings.Contains(g.LastDetail, "stopped by hand") {
			t.Fatalf("called-off run: %s, want it ended as %s", runView(g), result)
		}
		if !g.Enabled || g.NextRunAt == nil || !g.NextRunAt.After(now) {
			t.Fatalf("called-off run: %s, want the next run after %s", runView(g), now)
		}
	}
	if g := mustGetSchedule(t, name, failed); !strings.Contains(g.LastDetail, "the backup failed: x") {
		t.Fatalf("detail of the failed run = %q, want its failure kept", g.LastDetail)
	}
}

func TestStoppingByHandEndsOnlyTheRunsThatStartTheServer(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "sch-hand")
	name := "sch-" + suffix(t)
	seedOwnedServer(t, name, u.ID, false)
	now := mustNow().Truncate(time.Second)
	delaying := func(then string) int64 {
		t.Helper()
		s := newSchedule(name, u.ID, api.StepDelay, nil)
		s.Steps = append(s.Steps, api.ScheduleStep{Type: then})
		mustCreateSchedule(t, s)
		ok, err := mustClaim(t, s.ID, nil, nil, now)
		applied(t, "claim", ok, err, true)
		ok, err = repo.AdvanceScheduleRun(ctx, s.ID, claimed, api.RunPos{Step: 0, Phase: "delaying"}, false, "", "", now)
		applied(t, "wait", ok, err, true)
		return s.ID
	}
	starts, copies := delaying(api.StepStart), delaying(api.StepBackup)

	if err := repo.CallOffRestarts(ctx, name, "stopped by hand"); err != nil {
		t.Fatalf("CallOffRestarts: %v", err)
	}
	if g := mustGetSchedule(t, name, starts); g.RunState != "" || g.LastResult != api.ScheduleSkipped {
		t.Fatalf("run with a later start: %s, want it ended as skipped", runView(g))
	}
	if g := mustGetSchedule(t, name, copies); g.RunState != "delaying" {
		t.Fatalf("run with a later backup: %s, want it to go on", runView(g))
	}
}

func TestSwitchingOffEndsAWaitingRunAndReturnsTheServer(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "sch-wait")
	name := "sch-" + suffix(t)
	seedOwnedServer(t, name, u.ID, false)
	now := mustNow().Truncate(time.Second)
	next := now.Add(time.Hour)
	for tookDown, want := range map[bool]string{false: "", true: "returning"} {
		s := mustCreateSchedule(t, newSchedule(name, u.ID, api.StepBackup, &next))
		ok, err := mustClaim(t, s.ID, nil, nil, now)
		applied(t, "claim", ok, err, true)
		ok, err = repo.AdvanceScheduleRun(ctx, s.ID, claimed, api.RunPos{Step: 0, Phase: "queued"}, tookDown, "", "", now)
		applied(t, "wait", ok, err, true)

		edit := mustGetSchedule(t, name, s.ID)
		if err := repo.UpdateSchedule(ctx, edit); !errors.Is(err, api.ErrScheduleRunning) {
			t.Fatalf("save that keeps the task on during a run = %v, want ErrScheduleRunning", err)
		}
		edit.Enabled, edit.NextRunAt = false, nil
		if err := repo.UpdateSchedule(ctx, edit); err != nil {
			t.Fatalf("switch off: %v", err)
		}
		g := mustGetSchedule(t, name, s.ID)
		if g.Enabled || g.RunState != want || g.RunResume != tookDown || g.LastResult != api.ScheduleSkipped {
			t.Fatalf("switched off after taking the server down=%v: %s, want state %q", tookDown, runView(g), want)
		}
	}
}

func TestEditingADisabledTaskDoesNotEndItsWaitingRun(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "sch-edit")
	name := "sch-" + suffix(t)
	seedOwnedServer(t, name, u.ID, false)
	now := mustNow().Truncate(time.Second)
	s := mustCreateSchedule(t, newSchedule(name, u.ID, api.StepBackup, nil))
	opened := mustGetSchedule(t, name, s.ID)
	ok, err := mustClaim(t, s.ID, nil, nil, now)
	applied(t, "claim", ok, err, true)
	ok, err = repo.AdvanceScheduleRun(ctx, s.ID, claimed, api.RunPos{Step: 0, Phase: "queued"}, false, "", "", now)
	applied(t, "wait", ok, err, true)

	opened.Label = "renamed in another tab"
	if err := repo.UpdateSchedule(ctx, opened); !errors.Is(err, api.ErrScheduleRunning) {
		t.Fatalf("save of a disabled task during its run = %v, want ErrScheduleRunning", err)
	}
	if g := mustGetSchedule(t, name, s.ID); g.RunState != "queued" {
		t.Fatalf("run after the refused save: %s, want it to go on", runView(g))
	}
}

func TestAOneTimeTaskMissedByAWrongClockRunsAtItsTime(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "sch-clock")
	name := "sch-" + suffix(t)
	seedOwnedServer(t, name, u.ID, false)
	now := mustNow().Truncate(time.Second)
	due := now.Add(2 * time.Hour)
	missedEarly := func() int64 {
		t.Helper()
		s := newSchedule(name, u.ID, api.StepStop, &due)
		s.RunOnceAt = &due
		mustCreateSchedule(t, s)
		ok, err := repo.MissScheduleRun(ctx, s.ID, due, nil, "missed")
		applied(t, "miss", ok, err, true)
		mustExec(t, `UPDATE server_schedules SET updated_at = $2 WHERE id = $1`, s.ID, due.Add(time.Hour))
		return s.ID
	}
	lost, keptOff := missedEarly(), missedEarly()
	if err := repo.UpdateSchedule(ctx, mustGetSchedule(t, name, keptOff)); err != nil {
		t.Fatalf("save the second task switched off: %v", err)
	}

	if err := repo.RestoreMissedOnce(ctx, now); err != nil {
		t.Fatalf("RestoreMissedOnce: %v", err)
	}
	if g := mustGetSchedule(t, name, lost); !g.Enabled || g.NextRunAt == nil || !g.NextRunAt.Equal(due) || g.LastResult != "" {
		t.Fatalf("task missed before its time: %s, want it on and due at %s", runView(g), due)
	}
	if g := mustGetSchedule(t, name, keptOff); g.Enabled {
		t.Fatalf("task saved switched off since: %s, want it to stay off", runView(g))
	}
}

func TestOnlyATaskWithRunsLeftGetsItsMissingNextRun(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "sch-lost")
	name := "sch-" + suffix(t)
	seedOwnedServer(t, name, u.ID, false)
	now := mustNow().Truncate(time.Second)
	withoutNext := func(change func(*api.Schedule)) int64 {
		t.Helper()
		s := newSchedule(name, u.ID, api.StepStop, &now)
		change(s)
		mustCreateSchedule(t, s)
		mustExec(t, `UPDATE server_schedules SET next_run_at = NULL, run_count = 3 WHERE id = $1`, s.ID)
		return s.ID
	}
	repeating := withoutNext(func(*api.Schedule) {})
	withoutNext(func(s *api.Schedule) { s.MaxRuns = 3 })
	withoutNext(func(s *api.Schedule) { s.RunOnceAt = &now })

	idle, err := repo.RepeatingAfter(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	var listed []int64
	for _, s := range idle {
		if s.Server == name {
			listed = append(listed, s.ID)
		}
	}
	if !slices.Equal(listed, []int64{repeating}) {
		t.Fatalf("tasks to give a next run = %v, want only %d, which has runs left", listed, repeating)
	}

	next := now.Add(time.Hour)
	ok, err := repo.RescheduleRun(ctx, repeating, nil, next)
	applied(t, "set the missing next run", ok, err, true)
	ok, err = repo.RescheduleRun(ctx, repeating, nil, next.Add(time.Hour))
	applied(t, "set it a second time", ok, err, false)
	if g := mustGetSchedule(t, name, repeating); g.NextRunAt == nil || !g.NextRunAt.Equal(next) {
		t.Fatalf("task after its repair: %s, want its next run at %s", runView(g), next)
	}
}

func TestAFailingTaskIsMailedOncePerStreakAndDay(t *testing.T) {
	ctx := context.Background()
	u, successor := newUser(t, "user", "sch-mail"), newUser(t, "user", "sch-heir")
	name := "sch-" + suffix(t)
	seedOwnedServer(t, name, u.ID, false)
	due := mustNow().Truncate(time.Second)
	s := mustCreateSchedule(t, newSchedule(name, u.ID, api.StepBackup, &due))
	finish := func(result string) {
		t.Helper()
		ok, err := mustClaim(t, s.ID, nil, nil, due)
		applied(t, "claim", ok, err, true)
		ok, err = repo.FinishScheduleRun(ctx, s.ID, claimed, result, "", nil, due)
		applied(t, "finish as "+result, ok, err, true)
	}
	awaits := func(when string, want bool) {
		t.Helper()
		waiting, err := repo.UnmailedFailures(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.ContainsFunc(waiting, func(w api.Schedule) bool { return w.ID == s.ID }); got != want {
			t.Fatalf("%s: awaits a mail = %v, want %v", when, got, want)
		}
	}
	settle := func(mailed bool) {
		t.Helper()
		if err := repo.SettleFailures(ctx, []int64{s.ID}, mailed); err != nil {
			t.Fatal(err)
		}
	}

	finish(api.ScheduleFailed)
	awaits("first failure", true)
	settle(false)
	awaits("failure while notifications are off", false)
	finish(api.ScheduleFailed)
	awaits("next failure after notifications were off", true)
	settle(true)
	finish(api.ScheduleFailed)
	awaits("later failure of a mailed streak", false)
	finish(api.ScheduleOK)
	finish(api.ScheduleFailed)
	awaits("new streak on the day of the last mail", false)
	mustExec(t, `UPDATE server_schedules SET failure_mailed_at = now() - interval '25 hours' WHERE id = $1`, s.ID)
	finish(api.ScheduleFailed)
	awaits("streak that outlasts the day of the last mail", true)

	mustExec(t, `UPDATE servers SET owner_id = $2 WHERE name = $1`, name, successor.ID)
	awaits("server handed to another owner", false)
	mustExec(t, `UPDATE servers SET owner_id = $2 WHERE name = $1`, name, u.ID)
	finish(api.ScheduleOK)
	awaits("success before the mail was sent", false)

	current := mustGetSchedule(t, name, s.ID)
	next := due.Add(time.Hour)
	ok, err := repo.MissScheduleRun(ctx, s.ID, *current.NextRunAt, &next, "")
	applied(t, "miss", ok, err, true)
	awaits("missed run", true)
}

func TestASaveFromBeforeTheLastRunDoesNotSwitchTheTaskOn(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "sch-last")
	name := "sch-" + suffix(t)
	seedOwnedServer(t, name, u.ID, false)
	due := mustNow().Truncate(time.Second)
	once := newSchedule(name, u.ID, api.StepStop, &due)
	once.RunOnceAt = &due
	mustCreateSchedule(t, once)

	opened := mustGetSchedule(t, name, once.ID)
	ok, err := mustClaim(t, once.ID, &due, nil, due)
	applied(t, "claim", ok, err, true)
	ok, err = repo.FinishScheduleRun(ctx, once.ID, claimed, api.ScheduleOK, "", nil, due)
	applied(t, "finish", ok, err, true)
	if err := repo.UpdateSchedule(ctx, opened); !errors.Is(err, api.ErrScheduleChanged) {
		t.Fatalf("save from before the run = %v, want ErrScheduleChanged", err)
	}
	if g := mustGetSchedule(t, name, once.ID); g.Enabled {
		t.Fatalf("one-time task after its run: %s, want it switched off", runView(g))
	}
}

func TestAStaleScheduleSaveLeavesTheNewerEdit(t *testing.T) {
	ctx := context.Background()
	owner := newUser(t, "user", "ss-own")
	srv := "ss-" + suffix(t)
	seedOwnedServer(t, srv, owner.ID, false)
	created := mustCreateSchedule(t, newSchedule(srv, owner.ID, api.StepStop, nil))

	tabA, tabB := mustGetSchedule(t, srv, created.ID), mustGetSchedule(t, srv, created.ID)
	tabB.Label = "edited in tab B"
	if err := repo.UpdateSchedule(ctx, tabB); err != nil {
		t.Fatalf("first save: %v", err)
	}
	tabA.Enabled = true
	if err := repo.UpdateSchedule(ctx, tabA); !errors.Is(err, api.ErrScheduleChanged) {
		t.Fatalf("save from the older read = %v, want ErrScheduleChanged", err)
	}
	if got := mustGetSchedule(t, srv, created.ID); got.Label != "edited in tab B" || got.Enabled {
		t.Fatalf("after the refused save: label=%q enabled=%v, want tab B's edit kept and still disabled", got.Label, got.Enabled)
	}

	tabB.Label = "saved again from tab B"
	if err := repo.UpdateSchedule(ctx, tabB); err != nil {
		t.Fatalf("second save with the revision the first returned: %v", err)
	}
}

func TestAStoredRestartCommandIsReadAsARestartStep(t *testing.T) {
	owner := newUser(t, "user", "src-own")
	srv := "src-" + suffix(t)
	seedOwnedServer(t, srv, owner.ID, false)
	stored := newSchedule(srv, owner.ID, api.StepCommand, nil)
	stored.Steps[0].Command = "/restart"
	stored.EveryMinutes, stored.MinuteOfDay = 30, 0
	created := mustCreateSchedule(t, stored)

	got := mustGetSchedule(t, srv, created.ID)
	if len(got.Steps) != 1 || got.Steps[0] != (api.ScheduleStep{Type: api.StepRestart}) || got.EveryMinutes != 60 {
		t.Fatalf("read back: steps=%+v every=%d, want one restart step every 60 minutes", got.Steps, got.EveryMinutes)
	}
}

func TestSchedulesStopWhenTheirAuthorLosesAccess(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	owner := newUser(t, "user", "sa-own")
	removed := newUser(t, "user", "sa-rm")
	editor := newUser(t, "user", "sa-ed")
	deleted := newUser(t, "user", "sa-del")
	demoted := newUser(t, "user", "sa-dem")
	disabled := newUser(t, "user", "sa-dis")
	formerAdmin := newUser(t, "admin", "sa-adm")
	srv := "sa-" + sfx
	seedOwnedServer(t, srv, owner.ID, false)
	for _, u := range []*api.UserView{removed, editor, deleted, demoted, disabled} {
		if _, err := repo.UpsertServerCollaborator(ctx, srv, owner.ID, u.ID, api.CollabRoleManager, owner.ID); err != nil {
			t.Fatal(err)
		}
	}
	next := mustNow().Add(time.Hour).Truncate(time.Second)
	authored := func(author string) *api.Schedule {
		s := newSchedule(srv, owner.ID, api.StepStop, &next)
		s.AuthorID = author
		return mustCreateSchedule(t, s)
	}
	byOwner, byRemoved, byDeleted := authored(owner.ID), authored(removed.ID), authored(deleted.ID)
	byDemoted, byDisabled, byFormerAdmin := authored(demoted.ID), authored(disabled.ID), authored(formerAdmin.ID)
	t0 := mustNow().Truncate(time.Second)
	ok, err := mustClaim(t, byDemoted.ID, nil, nil, t0)
	applied(t, "claim", ok, err, true)
	ok, err = repo.AdvanceScheduleRun(ctx, byDemoted.ID, claimed, api.RunPos{Step: 0, Phase: "stopping"}, true, "", "", t0)
	applied(t, "take the server down", ok, err, true)
	// The owner wrote this one, but a collaborator's later edit makes it theirs.
	edited := authored(owner.ID)
	edited.AuthorID = editor.ID
	if err := repo.UpdateSchedule(ctx, edited); err != nil {
		t.Fatal(err)
	}

	noPorts := func(context.Context, string) error { return nil }
	for _, step := range []func() error{
		func() error { return repo.DeleteServerCollaborator(ctx, srv, removed.ID) },
		func() error { return repo.DeleteServerCollaborator(ctx, srv, editor.ID) },
		func() error { return repo.DeleteUser(ctx, deleted.ID, "pgint", noPorts) },
		func() error { return repo.SetUserDisabled(ctx, disabled.ID, true) },
		func() error {
			_, err := repo.UpsertServerCollaborator(ctx, srv, owner.ID, demoted.ID, api.CollabRoleOperator, owner.ID)
			return err
		},
		func() error {
			_, err := repo.UpdateUser(ctx, formerAdmin.ID, api.UpdateUserInput{Role: new("user")}, "pgint")
			return err
		},
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if g := mustGetSchedule(t, srv, byDemoted.ID); g.RunState != "returning" || !g.RunResume {
		t.Fatalf("a called-off run that took its server down: %s, want it to start the server again", runView(g))
	}
	for _, s := range []*api.Schedule{byRemoved, edited, byDeleted, byDemoted, byDisabled, byFormerAdmin} {
		g := mustGetSchedule(t, srv, s.ID)
		if g.Enabled || g.NextRunAt != nil || g.LastResult != api.ScheduleSkipped || !strings.Contains(g.LastDetail, "lost access") {
			t.Fatalf("schedule %d of an author who lost access: enabled=%v next=%v result=%q detail=%q",
				s.ID, g.Enabled, g.NextRunAt, g.LastResult, g.LastDetail)
		}
	}
	if g := mustGetSchedule(t, srv, byOwner.ID); !g.Enabled || g.NextRunAt == nil {
		t.Fatalf("the owner's own schedule stopped: enabled=%v next=%v", g.Enabled, g.NextRunAt)
	}
}

func TestDueSchedulesTellWhoseAuthorLostAccess(t *testing.T) {
	ctx := context.Background()
	owner := newUser(t, "user", "sd-own")
	manager := newUser(t, "user", "sd-mgr")
	demoted := newUser(t, "user", "sd-dem")
	disabled := newUser(t, "user", "sd-dis")
	admin := newUser(t, "admin", "sd-adm")
	formerAdmin := newUser(t, "admin", "sd-fad")
	srv := "sd-" + suffix(t)
	seedOwnedServer(t, srv, owner.ID, false)
	for _, u := range []*api.UserView{manager, demoted, disabled} {
		if _, err := repo.UpsertServerCollaborator(ctx, srv, owner.ID, u.ID, api.CollabRoleManager, owner.ID); err != nil {
			t.Fatal(err)
		}
	}
	due := mustNow().Truncate(time.Second)
	want := map[int64]bool{}
	for author, lost := range map[string]bool{
		"": false, owner.ID: false, manager.ID: false, admin.ID: false,
		demoted.ID: true, disabled.ID: true, formerAdmin.ID: true,
	} {
		s := newSchedule(srv, owner.ID, api.StepStop, &due)
		s.AuthorID = author
		want[mustCreateSchedule(t, s).ID] = lost
	}
	mustExec(t, `UPDATE server_collaborators SET role = 'operator' WHERE server_name = $1 AND user_id = $2`, srv, demoted.ID)
	mustExec(t, `UPDATE users SET disabled = true WHERE id = $1`, disabled.ID)
	mustExec(t, `UPDATE users SET role = 'user' WHERE id = $1`, formerAdmin.ID)

	rows, err := repo.DueSchedules(ctx, due)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]bool{}
	for _, d := range rows {
		if d.Server == srv {
			got[d.ID] = d.AuthorLostAccess
		}
	}
	if !maps.Equal(got, want) {
		t.Fatalf("authors who lost access = %v, want %v", got, want)
	}
}

func TestOwnershipChangeStopsRunningSchedules(t *testing.T) {
	ctx := context.Background()
	t0 := mustNow().Truncate(time.Second)
	next := t0.Add(time.Hour)
	res := api.ResourceSpec{CPUMilli: 100, MemoryMB: 128, StorageMB: 1}
	for _, op := range []string{"release", "claim", "assign"} {
		t.Run(op, func(t *testing.T) {
			oldOwner, newOwner := newUser(t, "user", "sch-own-a"), newUser(t, "user", "sch-own-b")
			name := "sch-own-" + suffix(t)
			if op == "claim" {
				seedOwnerless(t, name, 128)
			} else {
				seedOwnedServer(t, name, oldOwner.ID, false)
			}
			running := mustCreateSchedule(t, newSchedule(name, oldOwner.ID, api.StepDelay, nil))
			ok, err := mustClaim(t, running.ID, nil, nil, t0)
			applied(t, "claim manual run", ok, err, true)
			enabled := mustCreateSchedule(t, newSchedule(name, oldOwner.ID, api.StepStop, &next))

			switch op {
			case "release":
				if err := reaper.NewPGStore(db).ReleaseWorld(ctx, name, t0, func(string) error { return nil }); err != nil {
					t.Fatal(err)
				}
			case "claim":
				if claimed, err := repo.ClaimServer(ctx, name, newOwner.ID); err != nil || !claimed {
					t.Fatalf("ClaimServer = (%v, %v)", claimed, err)
				}
			case "assign":
				if _, _, err := repo.AssignServer(ctx, name, newOwner.ID, nil, res, true); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []int64{running.ID, enabled.ID} {
				g := mustGetSchedule(t, name, id)
				if g.Enabled || g.RunState != "" || g.NextRunAt != nil || g.LastResult != api.ScheduleSkipped {
					t.Fatalf("schedule %d after %s: %+v", id, op, g)
				}
			}
		})
	}
}
