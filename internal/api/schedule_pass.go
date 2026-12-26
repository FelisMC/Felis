package api

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"
)

const (
	scheduleWorkers = 8
	// schedulePassWait bounds how long slow servers hold up the next pass.
	schedulePassWait     = 10 * time.Second
	scheduleRecheckEvery = time.Minute
	// clockSettleWait bounds how long an unsynchronized clock puts off the missed runs.
	clockSettleWait = 15 * time.Minute
	// rerunGuard keeps a small backward clock step from repeating a run.
	rerunGuard = 2 * time.Minute
	// nodeBackupLimit is how many backups may run on a node before a scheduled one waits.
	nodeBackupLimit = 2
)

// scheduleTicks is what the runner keeps in memory between passes.
type scheduleTicks struct {
	busy        sync.Map // server → true while a pass works on it
	phases      sync.Map // schedule id → phaseStart
	fullNodes   sync.Map // node → true once this pass found no place for another backup on it
	recheckedAt time.Time
	unsyncedAt  time.Time
	unreached   []string // servers the last pass had no time for, in the order they wait in

	mu       sync.Mutex
	starting map[string]string // server → node of each scheduled backup that is being started
}

// RunSchedules ticks the servers side by side and isolates failures, so one schedule does not hold up another server's.
func (a *API) RunSchedules(ctx context.Context) error {
	if a.Schedules == nil {
		return nil
	}
	settling := a.clockSettling()
	if !settling {
		a.recheckNextRuns(ctx)
	}
	due, err := a.Schedules.DueSchedules(ctx, a.now().Add(scheduleWarnHorizon*time.Minute))
	if err != nil {
		return fmt.Errorf("list the due schedules: %w", err)
	}

	wait, cancel := context.WithTimeout(ctx, schedulePassWait)
	defer cancel()
	slots := make(chan struct{}, scheduleWorkers)
	takeSlot := func() bool {
		select {
		case slots <- struct{}{}:
			return true
		case <-wait.Done():
			return false
		}
	}
	groups := passOrder(byServer(due), a.ticks.unreached)
	a.ticks.unreached = nil
	a.ticks.fullNodes.Clear()
	for i, tasks := range groups {
		server := tasks[0].Server
		if _, busy := a.ticks.busy.Load(server); busy {
			continue
		}
		if !takeSlot() {
			for _, left := range groups[i:] {
				a.ticks.unreached = append(a.ticks.unreached, left[0].Server)
			}
			return nil
		}
		a.ticks.busy.Store(server, true)
		go func() {
			defer func() {
				a.ticks.busy.Delete(server)
				<-slots
			}()
			a.tickServer(ctx, tasks, settling)
		}()
	}
	for range scheduleWorkers {
		if !takeSlot() {
			return nil
		}
	}
	return nil
}

// byServer groups the schedules by server and keeps their order.
func byServer(due []DueSchedule) [][]*DueSchedule {
	at := map[string]int{}
	var groups [][]*DueSchedule
	for i := range due {
		d := &due[i]
		n, seen := at[d.Server]
		if !seen {
			n = len(groups)
			at[d.Server], groups = n, append(groups, nil)
		}
		groups[n] = append(groups[n], d)
	}
	return groups
}

// passOrder puts the servers of unreached first and takes turns between servers with a run under way and the others.
func passOrder(groups [][]*DueSchedule, unreached []string) [][]*DueSchedule {
	place := map[string]int{}
	for i, server := range unreached {
		place[server] = i - len(unreached)
	}
	slices.SortStableFunc(groups, func(x, y []*DueSchedule) int {
		return cmp.Compare(place[x[0].Server], place[y[0].Server])
	})
	var working, waiting [][]*DueSchedule
	for _, tasks := range groups {
		if slices.ContainsFunc(tasks, (*DueSchedule).underWay) {
			working = append(working, tasks)
			continue
		}
		waiting = append(waiting, tasks)
	}
	ordered := make([][]*DueSchedule, 0, len(groups))
	for i := range max(len(working), len(waiting)) {
		if i < len(working) {
			ordered = append(ordered, working[i])
		}
		if i < len(waiting) {
			ordered = append(ordered, waiting[i])
		}
	}
	return ordered
}

// underWay reports a run that is past waiting for its turn or holds its server down.
func (s *Schedule) underWay() bool {
	return s.RunResume || s.RunState != "" && s.RunState != phaseQueued
}

func (a *API) tickServer(ctx context.Context, tasks []*DueSchedule, settling bool) {
	for _, d := range tasks {
		if err := a.tickSchedule(ctx, d, settling); err != nil {
			log.Printf("api: schedule %d of %s: %v", d.ID, d.Server, err)
		}
	}
}

// clockSettling reports, for a limited time, a clock that is not synchronized yet.
func (a *API) clockSettling() bool {
	if a.ClockUnsynced == nil || !a.ClockUnsynced() {
		a.ticks.unsyncedAt = time.Time{}
		return false
	}
	now := a.now()
	if a.ticks.unsyncedAt.IsZero() {
		a.ticks.unsyncedAt = now
	}
	return now.Sub(a.ticks.unsyncedAt) < clockSettleWait
}

// recheckNextRuns sets missing next runs and corrects those that were computed or recorded as missed while the clock was ahead.
func (a *API) recheckNextRuns(ctx context.Context) {
	now := a.now()
	if last := a.ticks.recheckedAt; !last.IsZero() && now.Sub(last).Abs() < scheduleRecheckEvery {
		return
	}
	a.ticks.recheckedAt = now
	if err := a.Schedules.RestoreMissedOnce(ctx, now); err != nil {
		log.Printf("api: switch on the one-time schedules missed before their time: %v", err)
	}
	idle, err := a.Schedules.RepeatingAfter(ctx, now)
	if err != nil {
		log.Printf("api: list the schedules to recheck: %v", err)
		return
	}
	for i := range idle {
		s := &idle[i]
		next := s.upcoming(now)
		if next == nil || justRan(s, *next, now) || (s.NextRunAt != nil && !s.NextRunAt.After(*next)) {
			continue
		}
		if _, err := a.Schedules.RescheduleRun(ctx, s.ID, s.NextRunAt, *next); err != nil {
			log.Printf("api: schedule %d of %s: correct its next run: %v", s.ID, s.Server, err)
		}
	}
}

// justRan reports that the run due at next has started, although the clock now stands a little before it.
func justRan(s *Schedule, next, now time.Time) bool {
	return s.LastResult != ScheduleMissed && s.LastRunAt != nil &&
		!s.LastRunAt.Before(next) && s.LastRunAt.Sub(now) <= rerunGuard
}

// phaseStart marks when this process first saw a run phase, which had lasted base by then.
type phaseStart struct {
	stepAt, seen time.Time
	base         time.Duration
}

// phaseWaited is how long the run has been in its phase; clock steps after this process first saw the phase do not change it.
func (a *API) phaseWaited(s *Schedule, now time.Time) time.Duration {
	if v, ok := a.ticks.phases.Load(s.ID); ok {
		// The database stores microseconds.
		if p := v.(phaseStart); p.stepAt.Sub(*s.RunStepAt).Abs() < time.Millisecond {
			return p.base + now.Sub(p.seen)
		}
	}
	p := phaseStart{stepAt: *s.RunStepAt, seen: now, base: max(0, now.Sub(*s.RunStepAt))}
	a.ticks.phases.Store(s.ID, p)
	return p.base
}

// awaitBackupTurn keeps the step queued without a time limit while node has no place for another backup; release is nil then.
func (a *API) awaitBackupTurn(ctx context.Context, s *Schedule, pos RunPos, node string) (release func(), err error) {
	release, ok, err := a.takeBackupTurn(ctx, s.Server, node)
	if err != nil {
		return nil, a.retryLookup(ctx, s, pos, "look up the running backups", err)
	}
	if !ok {
		return nil, a.moveRun(ctx, s, pos, RunPos{s.RunStep, phaseQueued}, "", "")
	}
	return release, nil
}

// takeBackupTurn reserves a place among the backups on node until release is called; ok is false while there is none.
func (a *API) takeBackupTurn(ctx context.Context, server, node string) (release func(), ok bool, err error) {
	jobs, counts := a.JobStatus.(backupLister)
	if !counts {
		return func() {}, true, nil
	}
	a.ticks.mu.Lock()
	defer a.ticks.mu.Unlock()
	if _, full := a.ticks.fullNodes.Load(node); full {
		return nil, false, nil
	}
	// A backup that is being started may not have paused its world yet.
	if _, _, live := a.liveBackupParts(); live && a.startingOn(node, server) {
		return nil, false, nil
	}
	full, err := a.nodeFull(ctx, jobs, server, node)
	if err != nil {
		return nil, false, err
	}
	if full {
		a.ticks.fullNodes.Store(node, true)
		return nil, false, nil
	}
	if a.ticks.starting == nil {
		a.ticks.starting = map[string]string{}
	}
	a.ticks.starting[server] = node
	return func() {
		a.ticks.mu.Lock()
		defer a.ticks.mu.Unlock()
		delete(a.ticks.starting, server)
	}, true, nil
}

// startingOn reports that the backup of a server other than except is being started on node; the caller holds ticks.mu.
func (a *API) startingOn(node, except string) bool {
	for server, on := range a.ticks.starting {
		if server != except && on == node {
			return true
		}
	}
	return false
}

// nodeFull reports that node has no place for a backup of server; the caller holds ticks.mu.
func (a *API) nodeFull(ctx context.Context, jobs backupLister, server, node string) (bool, error) {
	if lc, _, live := a.liveBackupParts(); live {
		if copying, err := a.copyingOn(ctx, lc, node); err != nil || copying {
			return copying, err
		}
	}
	// Read before the Jobs, because a run leaves this list only after its Job exists.
	down, err := a.Schedules.DownForBackup(ctx)
	if err != nil {
		return false, err
	}
	running, err := jobs.BackingUp(ctx)
	if err != nil {
		return false, err
	}
	servers, err := a.Cluster.ListServers(ctx)
	if err != nil {
		return false, err
	}
	taken := 0
	for i := range servers {
		other := &servers[i]
		if other.Name == server || other.NodeName != node {
			continue
		}
		_, starting := a.ticks.starting[other.Name]
		if starting || slices.Contains(down, other.Name) || slices.Contains(running, other.Name) {
			taken++
		}
	}
	return taken >= nodeBackupLimit, nil
}
