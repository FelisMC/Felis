package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/rcon"
)

// Run positions are persisted so API restarts resume; a failed run starts again a server it took down.

const (
	phaseClaimed  = "claimed"
	phaseQueued   = "queued"
	phaseDelaying = "delaying"
	// phaseTakingDown records that the run may have stopped the server, before it does.
	phaseTakingDown     = "taking_down"
	phaseRestartNotice  = "restart_notice"
	phaseRestarting     = "restarting"
	phaseStopping       = "stopping"
	phaseBackupStopping = "backup_stopping"
	phaseBackupWaiting  = "backup_waiting"
	phaseBackingUp      = "backing_up"
	phaseBackupRestart  = "backup_restart"
	phaseStarting       = "starting"
	phaseSettling       = "settling"
	// phaseReturning starts again a server that a run took down before it failed or was called off.
	phaseReturning = "returning"
)

const (
	scheduleMissGrace = 10 * time.Minute
	// claimedStale must exceed scheduleStepTimeout and an attempt at a live backup.
	claimedStale = 5 * time.Minute
	queueWait    = 2 * time.Hour
	// liveRetryWait is how long a run retries a live backup that nothing else on the server or its node holds up.
	liveRetryWait = 3 * time.Minute
	stopWait      = 15 * time.Minute
	// backupWait must exceed the backup Job deadline.
	backupWait = backup.MaxJobDeadline + 15*time.Minute
	startWait  = 15 * time.Minute
	// returnWait is how long a run keeps trying to start its server again while something other than the world holds it up.
	returnWait = 45 * time.Minute
	// backupJobSkew tolerates clock differences between the API and Kubernetes.
	backupJobSkew       = 2 * time.Minute
	scheduleWarnHorizon = 30
	// calledOffWait bounds how long a hanging game holds up the answer to a change of its schedule.
	calledOffWait = 5 * time.Second
)

const (
	scheduleActor     = "scheduler"
	scheduleRunAction = "schedule.run"
)

const (
	staleScheduleDetail      = "the server has a new owner since this schedule was saved; save it again to use it"
	authorGoneScheduleDetail = "the account that last saved this schedule lost access to the server; save it again to use it"
	missedDetail             = "the task could not be run within 10 minutes of its time"
	switchedOffDetail        = "the task was switched off before the run finished"
	stoppedByHandDetail      = "someone stopped the server before the run finished"
	stoppedForBackupDetail   = "the server was stopped for the backup"
	stayedStoppedDetail      = "; the server stayed stopped because "
	startedAgainDetail       = "; the server was started again"
	hibernatingDetail        = "the server was hibernating"
	notRunningDetail         = "the server was not running"
	commandRejectedDetail    = "the server did not accept a command"
)

// runMoved reports whether the run left the position the pass read, which an earlier task of the server can make minutes old.
func (a *API) runMoved(ctx context.Context, s *Schedule) (bool, error) {
	if s.RunState == "" {
		return false, nil
	}
	current, err := a.Schedules.GetSchedule(ctx, s.Server, s.ID)
	if errors.Is(err, ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return current.RunState != s.RunState || current.RunStep != s.RunStep, nil
}

// tickSchedule records no missed run while the clock settles, because the time may still jump.
func (a *API) tickSchedule(ctx context.Context, d *DueSchedule, settling bool) error {
	s := &d.Schedule
	if moved, err := a.runMoved(ctx, s); err != nil || moved {
		return err
	}
	now := a.now()
	if s.RunState == phaseReturning {
		return a.advanceRun(ctx, s, now)
	}
	if d.ServerOwner != s.OwnerID {
		return a.stopStaleSchedule(ctx, s, staleScheduleDetail)
	}
	if d.AuthorLostAccess {
		return a.stopStaleSchedule(ctx, s, authorGoneScheduleDetail)
	}
	if s.RunState != "" {
		return a.advanceRun(ctx, s, now)
	}
	due := *s.NextRunAt
	if now.Before(due) {
		return a.warnRun(ctx, s, due, now)
	}
	next := s.upcoming(now)
	if now.Sub(due) > scheduleMissGrace {
		if settling {
			return nil
		}
		_, err := a.Schedules.MissScheduleRun(ctx, s.ID, due, next, missedDetail)
		return err
	}
	ok, err := a.Schedules.ClaimScheduleRun(ctx, s.ID, &due, next, now)
	if err != nil || !ok {
		return err
	}
	a.markClaimed(s, now)
	return a.beginStep(ctx, s)
}

// markClaimed mirrors a successful ClaimScheduleRun in memory and forgets an earlier run with the same count.
func (a *API) markClaimed(s *Schedule, now time.Time) {
	s.RunStep, s.RunState, s.RunResume, s.RunStepAt = 0, phaseClaimed, false, new(now)
	s.RunCount++
	s.LastResult, s.LastDetail = "", ""
	a.liveFailing.Delete(scheduleRun{s.ID, s.RunCount})
}

func (a *API) warnRun(ctx context.Context, s *Schedule, due, now time.Time) error {
	lead := time.Duration(s.WarnMinutes) * time.Minute
	if now.Before(due.Add(-lead)) || a.Console == nil {
		return nil
	}
	info, err := a.Cluster.GetServer(ctx, s.Server)
	if err != nil {
		return err
	}
	if !info.Ready {
		return nil
	}
	ok, err := a.Schedules.WarnScheduleRun(ctx, s.ID, due)
	if err != nil || !ok {
		return err
	}
	// A late warning reports the remaining time instead of the configured lead time.
	minutes := int(math.Ceil(due.Sub(now).Minutes()))
	_, _, live := a.liveBackupParts()
	if _, err := a.Console.RunCommand(ctx, s.Server, rcon.Tellraw(scheduleWarning(s.warnStep(), minutes, live))); err != nil {
		return fmt.Errorf("warn the players: %w", err)
	}
	return nil
}

func scheduleWarning(step string, minutes int, live bool) string {
	switch step {
	case StepRestart:
		return fmt.Sprintf("[Felis] 服务器将在 %d 分钟后重启 / Server restarts in %d min", minutes, minutes)
	case StepStop, StepKill:
		return fmt.Sprintf("[Felis] 服务器将在 %d 分钟后关闭 / Server stops in %d min", minutes, minutes)
	case StepBackup:
		if live {
			return fmt.Sprintf("[Felis] %d 分钟后进行备份，存档会暂停几秒钟 / A backup runs in %d min; saving pauses for a few seconds", minutes, minutes)
		}
		fallthrough
	default:
		return fmt.Sprintf("[Felis] 服务器将在 %d 分钟后暂停做备份，完成后自动恢复 / Server pauses for a backup in %d min and comes back after", minutes, minutes)
	}
}

// tellCalledOff tells the players that the step they were told of does not come, unless the schedule as it is now still brings it.
func (a *API) tellCalledOff(ctx context.Context, was, now *Schedule) {
	step := was.announcedStep()
	sameRun := was.NextRunAt != nil && now.NextRunAt != nil && now.NextRunAt.Equal(*was.NextRunAt)
	if step == "" || a.Console == nil || sameRun && now.warnStep() == step {
		return
	}
	text := v1alpha1.StopCalledOffText
	switch step {
	case StepRestart:
		text = v1alpha1.RestartCalledOffText
	case StepBackup:
		text = "[Felis] 备份已取消 / The backup was called off"
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), calledOffWait)
	defer cancel()
	if _, err := a.Console.RunCommand(ctx, was.Server, rcon.Tellraw(text)); err != nil && !errors.Is(err, rcon.ErrDial) {
		log.Printf("api: schedule %d: tell the players of %s that it was called off: %v", was.ID, was.Server, err)
	}
}

func (a *API) beginCommandStep(ctx context.Context, s *Schedule, pos RunPos, step ScheduleStep, info *ServerInfo) error {
	if !info.Ready {
		if info.hibernated() {
			return a.stepDone(ctx, s, pos, addNote(s.LastDetail, hibernatingDetail))
		}
		return a.endRun(ctx, s, pos, ScheduleSkipped, notRunningDetail)
	}
	if a.Console == nil {
		return a.failRun(ctx, s, pos, "the console is not configured")
	}
	// A command such as save-on would break into a backup that is copying the world.
	switch err := a.Cluster.CheckFileAccess(ctx, s.Server); {
	case errors.Is(err, ErrMaintenanceInProgress):
		return a.waitTurn(ctx, s, pos)
	case err != nil:
		return a.retryLookup(ctx, s, pos, "check what the world is used for", err)
	}
	pos, ok, err := a.claimStep(ctx, s, pos)
	if err != nil || !ok {
		return err
	}
	out, err := a.runStepCommand(ctx, s.Server, step.Command)
	switch {
	case err == nil:
		return a.commandAnswered(ctx, s, pos, stripFormatting(out))
	case errors.Is(err, rcon.ErrDial):
		return a.failRun(ctx, s, pos, "the server console could not be reached")
	case consoleOutcomeUnknown(err):
		return a.failRun(ctx, s, pos, "the server did not answer the command in time; the command may have run")
	}
	return a.failRun(ctx, s, pos, "the command failed: "+err.Error())
}

// commandAnswered records a rejected command, which leaves the later steps running and the run failed.
func (a *API) commandAnswered(ctx context.Context, s *Schedule, pos RunPos, reply string) error {
	detail := s.LastDetail
	if rejectedCommand(reply) {
		detail = addNote(detail, commandRejectedDetail)
	}
	return a.stepDone(ctx, s, pos, addReply(detail, reply))
}

func (a *API) runStepCommand(ctx context.Context, server, command string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, scheduleStepTimeout)
	defer cancel()
	return a.Console.RunCommand(ctx, server, command)
}

// claimStep moves the run to claimed, the phase that is never begun again; ok is false when it lost its place.
func (a *API) claimStep(ctx context.Context, s *Schedule, pos RunPos) (claimed RunPos, ok bool, err error) {
	if pos.Phase == phaseClaimed {
		return pos, true, nil
	}
	claimed = RunPos{s.RunStep, phaseClaimed}
	if err := a.moveRun(ctx, s, pos, claimed, "", ""); err != nil || s.RunState != phaseClaimed {
		return pos, false, err
	}
	return claimed, true, nil
}

func (a *API) beginPowerDownStep(ctx context.Context, s *Schedule, pos RunPos, step ScheduleStep, info *ServerInfo, running bool) error {
	if !running && step.Type == StepRestart {
		why := notRunningDetail
		if info.hibernated() {
			why = hibernatingDetail
		}
		return a.stepDone(ctx, s, pos, addNote(s.LastDetail, why))
	}
	if !running && !info.hibernated() {
		return a.alreadyThere(ctx, s, pos, "the server was already stopped")
	}
	if startsAgain(s) {
		if why := startRefusal(info); why != "" {
			return a.failRun(ctx, s, pos, why)
		}
		if waiting, err := a.waitUntilStartable(ctx, s, pos); err != nil || waiting {
			return err
		}
	}
	if backsUpWhileDown(s) {
		release, err := a.awaitBackupTurn(ctx, s, pos, info.NodeName)
		if release == nil {
			return err
		}
		defer release()
	}
	if step.Type == StepRestart && serverIsRunning(*info) {
		return a.beginRestart(ctx, s, pos, info)
	}
	if step.Type != StepRestart && lastStep(s) {
		if err := a.takeDown(ctx, s.Server, step.Type); err != nil {
			return a.failRun(ctx, s, pos, "could not stop the server: "+err.Error())
		}
		return a.stepDone(ctx, s, pos, "")
	}
	return a.downThen(ctx, s, pos)
}

func (a *API) beginBackupStep(ctx context.Context, s *Schedule, pos RunPos, info *ServerInfo, running bool) error {
	if _, ok := a.Backuper.(BackgroundBackuper); !ok {
		return a.failRun(ctx, s, pos, "backups are not configured")
	}
	if a.backupStoreCap(ctx) > 0 {
		owner, done, err := a.currentScheduleOwner(ctx, s, pos)
		if done {
			return err
		}
		if err := a.backupStoreAllowance(ctx, owner); err != nil {
			if he, ok := err.(*apiError); ok && he.status == http.StatusInsufficientStorage {
				return a.failRun(ctx, s, pos, he.msg)
			}
			return a.retryLookup(ctx, s, pos, "read the backup store size", err)
		}
	}
	exists, err := a.Cluster.WorldVolumeExists(ctx, s.Server)
	if err != nil {
		return a.retryLookup(ctx, s, pos, "look up the world volume", err)
	}
	if !exists {
		return a.endRun(ctx, s, pos, ScheduleSkipped, "the server has no world yet")
	}
	// A run that already stopped the server backs it up at once.
	if !s.RunResume {
		release, err := a.awaitBackupTurn(ctx, s, pos, info.NodeName)
		if release == nil {
			return err
		}
		defer release()
	}
	if running {
		return a.backUpRunning(ctx, s, pos, info)
	}
	if err := a.moveRun(ctx, s, pos, RunPos{s.RunStep, phaseBackupWaiting}, "", ""); err != nil || s.RunState != phaseBackupWaiting {
		return err
	}
	return a.advanceStopping(ctx, s, RunPos{s.RunStep, phaseBackupWaiting}, 0)
}

// waitTurn keeps the step queued; the next tick begins it again.
func (a *API) waitTurn(ctx context.Context, s *Schedule, pos RunPos) error {
	if pos.Phase == phaseQueued {
		return nil
	}
	return a.moveRun(ctx, s, pos, RunPos{s.RunStep, phaseQueued}, "", "")
}

// retryLookup keeps a step that has not acted yet queued after a failed lookup, also while felis-api shuts down.
func (a *API) retryLookup(ctx context.Context, s *Schedule, pos RunPos, what string, err error) error {
	log.Printf("api: schedule %d of %s waits: could not %s: %v", s.ID, s.Server, what, err)
	ctx, cancel := detachedCleanupCtx(ctx)
	defer cancel()
	return a.waitTurn(ctx, s, pos)
}

// awaitOtherRuns keeps the step queued behind the server's other runs; once a backup has copied the world, only a further backup still waits for it.
func (a *API) awaitOtherRuns(ctx context.Context, s *Schedule, pos RunPos) (waiting bool, err error) {
	others, err := a.Schedules.OtherRunsWorking(ctx, s.Server, s.ID)
	if err != nil {
		return true, a.retryLookup(ctx, s, pos, "look up the server's other tasks", err)
	}
	if len(others) == 0 {
		return false, nil
	}
	backsUp := backsUpWhileDown(s)
	if backsUp && !s.RunResume && slices.ContainsFunc(others, backingUp) {
		// Queued again, the run waits without a time limit.
		return true, a.moveRun(ctx, s, pos, RunPos{s.RunStep, phaseQueued}, "", "")
	}
	if backsUp || slices.ContainsFunc(others, needsServer) {
		return true, a.waitTurn(ctx, s, pos)
	}
	switch err := a.Cluster.CheckFileAccess(ctx, s.Server); {
	case errors.Is(err, ErrMaintenanceInProgress):
		return true, a.waitTurn(ctx, s, pos)
	case err != nil && !errors.Is(err, ErrNotFound):
		return true, a.retryLookup(ctx, s, pos, "check what the world is used for", err)
	}
	return false, nil
}

// backingUp reports a run that waits for its backup Job.
func backingUp(s Schedule) bool {
	return s.RunState == phaseBackingUp || s.RunState == phaseBackupRestart
}

// needsServer reports a run that does more with the server than wait for its backup Job.
func needsServer(s Schedule) bool {
	return s.RunState != phaseBackingUp || s.RunResume || startsAgain(&s)
}

// beginStep begins the step the run is at, from claimed or queued.
func (a *API) beginStep(ctx context.Context, s *Schedule) error {
	pos := RunPos{s.RunStep, s.RunState}
	step := s.Steps[s.RunStep]
	if step.Type == StepDelay {
		return a.moveRun(ctx, s, pos, RunPos{s.RunStep, phaseDelaying}, "", "")
	}
	if step.Type != StepCommand {
		if waiting, err := a.awaitOtherRuns(ctx, s, pos); err != nil || waiting {
			return err
		}
	}
	info, err := a.Cluster.GetServer(ctx, s.Server)
	if errors.Is(err, ErrNotFound) {
		return a.endRun(ctx, s, pos, ScheduleSkipped, "the server no longer exists")
	}
	if err != nil {
		return a.retryLookup(ctx, s, pos, "read the server", err)
	}
	running := info.DesiredState == string(v1alpha1.DesiredRunning)

	switch step.Type {
	case StepCommand:
		return a.beginCommandStep(ctx, s, pos, step, info)
	case StepStop, StepKill, StepRestart:
		return a.beginPowerDownStep(ctx, s, pos, step, info, running)
	case StepStart:
		if running && info.Phase != string(v1alpha1.PhaseFailed) {
			return a.alreadyThere(ctx, s, pos, "the server was already running")
		}
		if err := a.moveRun(ctx, s, pos, RunPos{s.RunStep, phaseStarting}, "", ""); err != nil || s.RunState != phaseStarting {
			return err
		}
		return a.advanceStarting(ctx, s, RunPos{s.RunStep, phaseStarting}, 0)
	case StepBackup:
		return a.beginBackupStep(ctx, s, pos, info, running)
	default:
		return a.failRun(ctx, s, pos, "unknown step "+step.Type)
	}
}

func lastStep(s *Schedule) bool { return s.RunStep == len(s.Steps)-1 }

// alreadyThere ends a one-step run as skipped and moves a longer run past a step whose goal already holds.
func (a *API) alreadyThere(ctx context.Context, s *Schedule, pos RunPos, why string) error {
	if len(s.Steps) == 1 {
		return a.endRun(ctx, s, pos, ScheduleSkipped, why)
	}
	return a.stepDone(ctx, s, pos, "")
}

func (a *API) takeDown(ctx context.Context, server, step string) error {
	if step == StepKill {
		return a.Cluster.KillServer(ctx, server)
	}
	return a.Cluster.SetDesiredState(ctx, server, v1alpha1.DesiredStopped)
}

// downThen records the stop before it looks at the server again, so that a stop by a person either ends the run or is seen here.
func (a *API) downThen(ctx context.Context, s *Schedule, pos RunPos) error {
	s.RunResume = true
	down := RunPos{s.RunStep, phaseTakingDown}
	if err := a.moveRun(ctx, s, pos, down, "", ""); err != nil || s.RunState != phaseTakingDown {
		return err
	}
	info, err := a.Cluster.GetServer(ctx, s.Server)
	if errors.Is(err, ErrNotFound) {
		return a.endRun(ctx, s, down, ScheduleSkipped, "the server no longer exists")
	}
	if err != nil {
		// Nothing was sent, so the step begins again; the move also succeeds while felis-api shuts down.
		s.RunResume = false
		back, cancel := detachedCleanupCtx(ctx)
		defer cancel()
		return errors.Join(err, a.moveRun(back, s, down, RunPos{s.RunStep, phaseQueued}, "", ""))
	}
	if info.DesiredState != string(v1alpha1.DesiredStopped) {
		return a.sendStop(ctx, s, down)
	}
	s.RunResume = false
	if s.Steps[s.RunStep].Type == StepBackup {
		return a.moveRun(ctx, s, down, RunPos{s.RunStep, phaseQueued}, "", "")
	}
	return a.endRun(ctx, s, down, ScheduleSkipped, stoppedByHandDetail)
}

// sendStop stops the server for the current step and waits for it in the step's own phase.
func (a *API) sendStop(ctx context.Context, s *Schedule, pos RunPos) error {
	phase, step := phaseStopping, s.Steps[s.RunStep].Type
	if step == StepBackup {
		phase, step = phaseBackupStopping, StepStop
	}
	if err := a.takeDown(ctx, s.Server, step); err != nil {
		return a.failRun(ctx, s, pos, "could not stop the server: "+err.Error())
	}
	return a.moveRun(ctx, s, pos, RunPos{s.RunStep, phase}, "", "")
}

// startRefusal explains why the disk quota would keep a stopped server down; it is empty when nothing does.
func startRefusal(info *ServerInfo) string {
	switch {
	case !info.DiskFull:
		return ""
	case info.Disk != nil && info.Disk.Unmeasured:
		return diskRefusal(diskUnmeasuredDetail, info.Disk)
	}
	return diskRefusal(diskFullDetail, info.Disk)
}

// startsAgain reports whether the run still starts the server, in a restart step it is at or in a later start step.
func startsAgain(s *Schedule) bool {
	if s.RunStep < 0 || s.RunStep >= len(s.Steps) {
		return false
	}
	return s.Steps[s.RunStep].Type == StepRestart ||
		slices.ContainsFunc(s.Steps[s.RunStep:], func(step ScheduleStep) bool { return step.Type == StepStart })
}

// backsUpWhileDown reports whether the server, once stopped at the current step, stays down until a backup step.
func backsUpWhileDown(s *Schedule) bool {
	for _, step := range s.Steps[s.RunStep:] {
		switch step.Type {
		case StepBackup:
			return true
		case StepStart, StepRestart:
			return false
		}
	}
	return false
}

// stopForBackup does not wait for the world after a silent console, because the hold is then this run's own.
func (a *API) stopForBackup(ctx context.Context, s *Schedule, pos RunPos, info *ServerInfo, silent bool) error {
	if why := startRefusal(info); why != "" {
		return a.failRun(ctx, s, pos, why)
	}
	if !silent {
		if waiting, err := a.waitUntilStartable(ctx, s, pos); err != nil || waiting {
			return err
		}
	}
	return a.downThen(ctx, s, pos)
}

// moveRun advances the run and mirrors the move in s; a lost race leaves s unchanged.
func (a *API) moveRun(ctx context.Context, s *Schedule, from, to RunPos, result, detail string) error {
	now, detail := a.now(), truncateUTF8(detail, maxScheduleDetail)
	ok, err := a.Schedules.AdvanceScheduleRun(ctx, s.ID, from, to, s.RunResume, result, detail, now)
	if err != nil || !ok {
		return err
	}
	s.RunStep, s.RunState, s.RunStepAt = to.Step, to.Phase, new(now)
	s.LastResult, s.LastDetail = cmp.Or(result, s.LastResult), cmp.Or(detail, s.LastDetail)
	a.ticks.phases.Store(s.ID, phaseStart{stepAt: now, seen: now})
	return nil
}

// stepDone ends the run after its last step or begins the next one; an empty detail keeps what the run has recorded.
func (a *API) stepDone(ctx context.Context, s *Schedule, pos RunPos, detail string) error {
	if lastStep(s) {
		detail = cmp.Or(detail, s.LastDetail)
		return a.endRun(ctx, s, pos, runResult(s, detail), detail)
	}
	next := RunPos{s.RunStep + 1, phaseClaimed}
	if err := a.moveRun(ctx, s, pos, next, "", detail); err != nil || s.RunState != phaseClaimed || s.RunStep != next.Step {
		return err
	}
	return a.beginStep(ctx, s)
}

func (a *API) advanceRun(ctx context.Context, s *Schedule, now time.Time) error {
	pos := RunPos{s.RunStep, s.RunState}
	if s.RunStep < 0 || s.RunStep >= len(s.Steps) {
		return a.endRun(ctx, s, pos, ScheduleFailed, "the run points past the last step")
	}
	waited := a.phaseWaited(s, now)
	switch s.RunState {
	case phaseClaimed:
		if waited < claimedStale {
			return nil
		}
		return a.failRun(ctx, s, pos, "felis-api stopped in the middle of this run")
	case phaseQueued:
		if waited >= queueWait {
			return a.failRun(ctx, s, pos, "the server or its node was busy or not ready for 2 hours")
		}
		return a.beginStep(ctx, s)
	case phaseReturning:
		return a.advanceReturning(ctx, s, pos, waited)
	case phaseDelaying:
		if waited < time.Duration(s.Steps[s.RunStep].Seconds)*time.Second {
			return nil
		}
		return a.stepDone(ctx, s, pos, "")
	case phaseTakingDown:
		return a.sendStop(ctx, s, pos)
	case phaseRestartNotice:
		return a.advanceRestartNotice(ctx, s, pos, waited)
	case phaseRestarting:
		return a.advanceRestarting(ctx, s, pos, waited)
	case phaseStopping, phaseBackupStopping, phaseBackupWaiting:
		return a.advanceStopping(ctx, s, pos, waited)
	case phaseBackingUp, phaseBackupRestart:
		return a.advanceBackingUp(ctx, s, pos, waited)
	case phaseStarting:
		return a.advanceStarting(ctx, s, pos, waited)
	case phaseSettling:
		return a.advanceSettling(ctx, s, pos, waited)
	}
	return a.endRun(ctx, s, pos, ScheduleFailed, "unknown run phase "+s.RunState)
}

func (a *API) advanceStopping(ctx context.Context, s *Schedule, pos RunPos, waited time.Duration) error {
	info, err := a.Cluster.GetServer(ctx, s.Server)
	if errors.Is(err, ErrNotFound) {
		return a.endRun(ctx, s, pos, ScheduleSkipped, "the server no longer exists")
	}
	if err != nil {
		return err
	}
	// Preserve a start requested by a person or join while this run was waiting for shutdown.
	if info.DesiredState == string(v1alpha1.DesiredRunning) {
		return a.endRun(ctx, s, pos, ScheduleSkipped, "someone started the server before the run finished")
	}
	if pos.Phase == phaseBackupWaiting && info.frozen() {
		return a.startBackupJob(ctx, s, pos, phaseBackingUp, waited)
	}
	if info.Phase != string(v1alpha1.PhaseStopped) {
		if waited < stopWait {
			return nil
		}
		return a.failRun(ctx, s, pos, "the server did not stop within 15 minutes")
	}
	switch {
	case pos.Phase == phaseBackupStopping:
		return a.startBackupJob(ctx, s, pos, phaseBackupRestart, waited)
	case pos.Phase == phaseBackupWaiting:
		return a.startBackupJob(ctx, s, pos, phaseBackingUp, waited)
	case s.Steps[s.RunStep].Type == StepRestart:
		to := RunPos{s.RunStep, phaseStarting}
		if err := a.moveRun(ctx, s, pos, to, "", ""); err != nil || s.RunState != phaseStarting {
			return err
		}
		return a.advanceStarting(ctx, s, to, 0)
	}
	return a.stepDone(ctx, s, pos, "")
}

// startBackupJob hands the stopped world to a backup Job, then waits in phase then.
func (a *API) startBackupJob(ctx context.Context, s *Schedule, pos RunPos, then string, waited time.Duration) error {
	b, ok := a.Backuper.(BackgroundBackuper)
	if !ok {
		return a.failRun(ctx, s, pos, "backups are not configured")
	}
	lock, err := a.Cluster.AcquireMaintenance(ctx, s.Server, maintenance.KindBackup)
	switch {
	case errors.Is(err, ErrNotStopped):
		if waited < stopWait {
			return nil
		}
		return a.failRun(ctx, s, pos, "the server did not stop within 15 minutes")
	case errors.Is(err, ErrMaintenanceInProgress):
		if waited < stopWait {
			return nil
		}
		return a.failRun(ctx, s, pos, "another operation kept the world busy for 15 minutes")
	case errors.Is(err, ErrNotFound):
		return a.endRun(ctx, s, pos, ScheduleSkipped, "the server no longer exists")
	case err != nil:
		return err
	}
	releaseMaint := func() { a.releaseMaintenance(ctx, s.Server, lock) }
	owner, done, oerr := a.currentScheduleOwner(ctx, s, pos)
	if done {
		releaseMaint()
		return oerr
	}
	err = b.BackupInBackground(ctx, s.Server, owner, backupjob.ReasonTask)
	// The Job holds the world volume after creation; the lock protects only the handoff gap.
	releaseMaint()
	if err != nil {
		return a.failRun(ctx, s, pos, "could not start the backup: "+err.Error())
	}
	log.Printf("api: schedule %d started a backup of %s", s.ID, s.Server)
	return a.moveRun(ctx, s, pos, RunPos{s.RunStep, then}, "", "")
}

func (a *API) advanceBackingUp(ctx context.Context, s *Schedule, pos RunPos, waited time.Duration) error {
	result, detail := ScheduleOK, ""
	if a.JobStatus != nil {
		jobs, err := a.JobStatus.LatestJobs(ctx, s.Server)
		if err != nil {
			return err
		}
		var job *AsyncJob
		for i := range jobs {
			j := &jobs[i]
			if j.Scheduled && !j.StartedAt.Before(s.RunStepAt.Add(-backupJobSkew)) {
				job = j
				break
			}
		}
		switch {
		case job == nil && waited < backupJobSkew:
			return nil
		case job == nil:
			result, detail = ScheduleFailed, "the backup Job is gone before it could be checked; see the Backups page"
		case JobState(job.State) == JobStateRunning && waited < backupWait:
			return nil
		case JobState(job.State) == JobStateRunning:
			result, detail = ScheduleFailed, "the backup did not finish in time"
		case JobState(job.State) == JobStateFailed:
			result, detail = ScheduleFailed, strings.TrimSpace("the backup failed: "+job.Message)
		}
	}
	if pos.Phase == phaseBackupRestart {
		to := RunPos{s.RunStep, phaseStarting}
		failed := ""
		if result == ScheduleFailed {
			failed = result
		}
		if err := a.moveRun(ctx, s, pos, to, failed, detail); err != nil || s.RunState != phaseStarting {
			return err
		}
		return a.advanceStarting(ctx, s, to, 0)
	}
	if result == ScheduleFailed {
		return a.failRun(ctx, s, pos, detail)
	}
	return a.stepDone(ctx, s, pos, "")
}

func (a *API) advanceStarting(ctx context.Context, s *Schedule, pos RunPos, waited time.Duration) error {
	outcome, why, err := a.startForRun(ctx, s)
	if errors.Is(err, ErrNotFound) {
		return a.endRun(ctx, s, pos, ScheduleSkipped, "the server no longer exists")
	}
	if (outcome == startBlocked || outcome == startHeld) && waited < startWait {
		return err
	}
	if outcome == startDone {
		return a.serverStarted(ctx, s, pos)
	}
	if outcome == startRetiring && s.Steps[s.RunStep].Type == StepStart {
		return a.endRun(ctx, s, pos, ScheduleSkipped, why)
	}
	alreadyFailed := s.LastResult == ScheduleFailed
	detail := "could not start the server: " + why
	if outcome == startHeld && s.RunResume {
		if alreadyFailed {
			detail = ""
		}
		return a.bringBack(ctx, s, pos, ScheduleFailed, detail)
	}
	if alreadyFailed {
		detail = joinDetail(s.LastDetail, stayedStoppedDetail+why)
	}
	return a.endRun(ctx, s, pos, ScheduleFailed, detail)
}

// startForRun starts the server and stops it again when a stop by a person ended the run in the meantime.
func (a *API) startForRun(ctx context.Context, s *Schedule) (outcome startOutcome, why string, err error) {
	outcome, why, err = a.startScheduled(ctx, s.Server)
	if outcome != startDone {
		return outcome, why, err
	}
	current, err := a.Schedules.GetSchedule(ctx, s.Server, s.ID)
	if err != nil {
		log.Printf("api: schedule %d: look for a stop of %s by hand: %v", s.ID, s.Server, err)
		return startDone, "", nil
	}
	if current.RunState != "" || !strings.HasSuffix(current.LastDetail, stoppedByHandDetail) {
		return startDone, "", nil
	}
	if err := a.takeDown(ctx, s.Server, StepStop); err != nil {
		log.Printf("api: schedule %d: stop %s again after a stop by hand: %v", s.ID, s.Server, err)
	}
	return startDone, "", nil
}

func (a *API) serverStarted(ctx context.Context, s *Schedule, pos RunPos) error {
	s.RunResume = false
	if s.LastResult == ScheduleFailed {
		return a.endRun(ctx, s, pos, ScheduleFailed, joinDetail(s.LastDetail, startedAgainDetail))
	}
	detail := ""
	if s.Steps[s.RunStep].Type == StepBackup {
		detail = addNote(s.LastDetail, stoppedForBackupDetail)
	}
	to := RunPos{s.RunStep, phaseSettling}
	if err := a.moveRun(ctx, s, pos, to, "", detail); err != nil || s.RunState != phaseSettling {
		return err
	}
	return a.advanceSettling(ctx, s, to, 0)
}

// advanceSettling waits for a started server to be ready; only then does its step count as done.
func (a *API) advanceSettling(ctx context.Context, s *Schedule, pos RunPos, waited time.Duration) error {
	// Read before the status, which the operator updates before it clears the request.
	pending, err := a.restartPending(ctx, s.Server)
	var info *ServerInfo
	if err == nil {
		info, err = a.Cluster.GetServer(ctx, s.Server)
	}
	if errors.Is(err, ErrNotFound) {
		return a.endRun(ctx, s, pos, ScheduleSkipped, "the server no longer exists")
	}
	if err != nil {
		return err
	}
	stopped, autoStop := info.DesiredState == string(v1alpha1.DesiredStopped), ""
	if stopped && info.AutoStop != nil {
		autoStop = info.AutoStop.Reason
	}
	stoppedByHand := stopped && (autoStop == "" || autoStop == v1alpha1.StopExited)
	afterBackup, failure := s.Steps[s.RunStep].Type == StepBackup, ""
	if afterBackup {
		failure = stoppedForBackupDetail + "; "
	}
	switch {
	case info.Ready, info.hibernated(), autoStop == v1alpha1.StopIdle, stoppedByHand && afterBackup:
		return a.stepDone(ctx, s, pos, "")
	case stoppedByHand:
		return a.endRun(ctx, s, pos, ScheduleSkipped, stoppedByHandDetail)
	case waited >= max(startWait, time.Duration(info.StartTimeoutSeconds)*time.Second):
		return a.endRun(ctx, s, pos, ScheduleFailed, failure+"the server did not become ready in time")
	case pending, !stopped && !info.StartGaveUp:
		return nil
	}
	return a.endRun(ctx, s, pos, ScheduleFailed, failure+"the server failed to start")
}

type startOutcome int

const (
	startDone startOutcome = iota
	// startBlocked may clear by itself, so the run tries again until its deadline.
	startBlocked
	// startHeld is a blocked start whose world is in use, possibly for the length of a backup, or could not be looked at.
	startHeld
	startRefused
	startRetiring
)

// startScheduled bypasses the player cooldown; every outcome but startDone comes with a reason, startHeld also with any error to log.
func (a *API) startScheduled(ctx context.Context, name string) (outcome startOutcome, why string, err error) {
	rec, err := a.Repo.ServerByName(ctx, name)
	if err != nil {
		return startHeld, err.Error(), err
	}
	if rec.leaving() {
		return startRetiring, "the server is being given up or deleted", nil
	}
	info, err := a.Cluster.GetServer(ctx, name)
	if err != nil {
		return startHeld, err.Error(), err
	}
	policy, _, err := a.readWakePolicy(ctx)
	if err != nil {
		return startHeld, err.Error(), err
	}
	ok, err := a.withinRunningCap(ctx, info, policy.MaxRunningServers)
	if err != nil {
		return startHeld, err.Error(), err
	}
	if !ok {
		return startBlocked, "the cluster is at its running-server cap", nil
	}
	if info.Phase == string(v1alpha1.PhaseFailed) && info.DesiredState == string(v1alpha1.DesiredRunning) {
		err = a.Cluster.RetryStart(ctx, name)
	} else {
		err = a.Cluster.SetDesiredState(ctx, name, v1alpha1.DesiredRunning)
	}
	var busy *MaintenanceBusyError
	var refused *apiError
	switch {
	case err == nil:
		return startDone, "", nil
	case errors.As(err, &busy):
		return startHeld, "the world is busy with " + maintenanceLabel(busy.Kind), nil
	case errors.As(err, &refused) && refused.code == "disk_full":
		return startRefused, refused.msg, nil
	case errors.As(err, &refused):
		return startBlocked, refused.msg, nil
	}
	return startHeld, err.Error(), err
}

// failRun ends the run as failed, after starting again a server this run took down.
func (a *API) failRun(ctx context.Context, s *Schedule, pos RunPos, detail string) error {
	if s.RunResume {
		return a.bringBack(ctx, s, pos, ScheduleFailed, detail)
	}
	return a.endRun(ctx, s, pos, ScheduleFailed, detail)
}

func (a *API) bringBack(ctx context.Context, s *Schedule, pos RunPos, result, detail string) error {
	to := RunPos{s.RunStep, phaseReturning}
	if err := a.moveRun(ctx, s, pos, to, result, detail); err != nil || s.RunState != phaseReturning {
		return err
	}
	return a.advanceReturning(ctx, s, to, 0)
}

// advanceReturning waits for a held world as long as a backup may hold it.
func (a *API) advanceReturning(ctx context.Context, s *Schedule, pos RunPos, waited time.Duration) error {
	outcome, why, err := a.startForRun(ctx, s)
	switch {
	case errors.Is(err, ErrNotFound):
		return a.endRun(ctx, s, pos, s.LastResult, s.LastDetail)
	case outcome == startHeld && waited < backupWait, outcome == startBlocked && waited < returnWait:
		return err
	case outcome == startDone:
		return a.endRun(ctx, s, pos, s.LastResult, joinDetail(s.LastDetail, startedAgainDetail))
	}
	return a.endRun(ctx, s, pos, s.LastResult, joinDetail(s.LastDetail, stayedStoppedDetail+why))
}

func (a *API) endRun(ctx context.Context, s *Schedule, pos RunPos, result, detail string) error {
	detail = truncateUTF8(detail, maxScheduleDetail)
	now := a.now()
	ok, err := a.Schedules.FinishScheduleRun(ctx, s.ID, pos, result, detail, s.upcoming(now), now)
	if err != nil || !ok {
		return err
	}
	a.liveFailing.Delete(scheduleRun{s.ID, s.RunCount})
	a.ticks.phases.Delete(s.ID)
	a.writeAudit(ctx, AuditEntry{
		Actor: scheduleActor, Source: scheduleActor, Action: scheduleRunAction, ServerName: s.Server,
		Payload: auditPayload(map[string]any{"schedule": s.ID, "step": pos.Step, "result": result, "detail": detail}),
	})
	return nil
}

func stripFormatting(s string) string {
	var b strings.Builder
	skip := false
	for _, c := range s {
		switch {
		case skip:
			skip = false
		case c == '§':
			skip = true
		default:
			b.WriteRune(c)
		}
	}
	return strings.TrimSpace(b.String())
}

// backUpRunning falls back to stop-backup-start only without live backup support, for a failed server or while the console stays silent.
func (a *API) backUpRunning(ctx context.Context, s *Schedule, pos RunPos, info *ServerInfo) error {
	_, done, err := a.currentScheduleOwner(ctx, s, pos)
	if done {
		return err
	}
	if _, _, ok := a.liveBackupParts(); !ok {
		return a.stopForBackup(ctx, s, pos, info, false)
	}
	err = a.startLiveBackup(ctx, s.Server, backupjob.ReasonTask)
	if err == nil {
		log.Printf("api: schedule %d started a backup of %s while it runs", s.ID, s.Server)
		return a.moveRun(ctx, s, pos, RunPos{s.RunStep, phaseBackingUp}, "", "")
	}
	held := liveBackupHeld(err)
	lasting := !held && a.liveFailingFor(s) >= liveRetryWait
	switch {
	case mustStopForBackup(err, info, lasting):
		log.Printf("api: schedule %d could not back %s up while it runs (%v); stopping it for the backup", s.ID, s.Server, err)
		return a.stopForBackup(ctx, s, pos, info, errors.Is(err, errLiveBackupConsole))
	case lasting:
		return a.failRun(ctx, s, pos, "could not start the backup: "+err.Error())
	case !held:
		log.Printf("api: schedule %d waits to back %s up while it runs: %v", s.ID, s.Server, err)
	}
	return a.waitTurn(ctx, s, pos)
}

// liveBackupHeld reports that another operation, the node or the server's own start holds the backup up.
func liveBackupHeld(err error) bool {
	var refused *apiError
	switch {
	case errors.Is(err, errLiveBackupUnavailable), errors.Is(err, errLiveBackupConsole):
		return false
	case errors.Is(err, ErrMaintenanceInProgress), errors.Is(err, ErrNotRunning):
		return true
	}
	return errors.As(err, &refused)
}

// mustStopForBackup reports whether the backup can go on only once the server is stopped.
func mustStopForBackup(err error, info *ServerInfo, lasting bool) bool {
	switch {
	case errors.Is(err, errLiveBackupUnavailable):
		return true
	case errors.Is(err, errLiveBackupConsole):
		return lasting
	}
	return errors.Is(err, ErrNotRunning) && info.Phase == string(v1alpha1.PhaseFailed)
}

type scheduleRun struct {
	id    int64
	count int
}

// liveFailingFor reports how long ago the live backup of this run first failed.
func (a *API) liveFailingFor(s *Schedule) time.Duration {
	now := a.now()
	since, _ := a.liveFailing.LoadOrStore(scheduleRun{s.ID, s.RunCount}, now)
	return now.Sub(since.(time.Time))
}

func (a *API) stopStaleSchedule(ctx context.Context, s *Schedule, detail string) error {
	pos, was := RunPos{s.RunStep, s.RunState}, *s
	if s.RunResume {
		return a.bringBack(ctx, s, pos, ScheduleSkipped, detail)
	}
	if s.RunState != "" {
		s.Enabled = false
		if err := a.endRun(ctx, s, pos, ScheduleSkipped, detail); err != nil {
			return err
		}
	}
	disabled, err := a.Schedules.DisableSchedule(ctx, s.ID, detail)
	if disabled || was.RunState != "" {
		a.tellCalledOff(ctx, &was, &Schedule{})
	}
	return err
}

func (a *API) currentScheduleOwner(ctx context.Context, s *Schedule, pos RunPos) (string, bool, error) {
	rec, err := a.Repo.ServerByName(ctx, s.Server)
	if errors.Is(err, ErrNotFound) {
		return "", true, a.endRun(ctx, s, pos, ScheduleSkipped, "the server no longer exists")
	}
	if err != nil && pos.Phase == phaseClaimed {
		return "", true, a.retryLookup(ctx, s, pos, "look up the owner of the server", err)
	}
	if err != nil {
		return "", true, err
	}
	if rec.OwnerID != s.OwnerID {
		return "", true, a.stopStaleSchedule(ctx, s, staleScheduleDetail)
	}
	return rec.OwnerID, false, nil
}
