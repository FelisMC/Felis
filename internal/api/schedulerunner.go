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
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/maintenance"
)

// Run positions are persisted so API restarts resume; a failed run starts again a server it took down.

const (
	phaseClaimed        = "claimed"
	phaseQueued         = "queued"
	phaseDelaying       = "delaying"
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
	// claimedStale must exceed scheduleStepTimeout.
	claimedStale = 5 * time.Minute
	queueWait    = 2 * time.Hour
	// liveRetryWait is how long a run retries a live backup that nothing else on the server or its node holds up.
	liveRetryWait = 3 * time.Minute
	stopWait      = 15 * time.Minute
	// backupWait must exceed the backup Job deadline.
	backupWait = 45 * time.Minute
	startWait  = 15 * time.Minute
	// backupJobSkew tolerates clock differences between the API and Kubernetes.
	backupJobSkew       = 2 * time.Minute
	scheduleWarnHorizon = 30
)

const (
	scheduleActor     = "scheduler"
	scheduleRunAction = "schedule.run"
)

// RunSchedules isolates failures so one schedule does not block others.
func (a *API) RunSchedules(ctx context.Context) error {
	if a.Schedules == nil {
		return nil
	}
	now := a.now()
	due, err := a.Schedules.DueSchedules(ctx, now.Add(scheduleWarnHorizon*time.Minute))
	if err != nil {
		return fmt.Errorf("list the due schedules: %w", err)
	}
	for i := range due {
		d := &due[i]
		if err := a.tickSchedule(ctx, d, now); err != nil {
			log.Printf("api: schedule %d of %s: %v", d.ID, d.Server, err)
		}
	}
	return nil
}

const (
	staleScheduleDetail      = "the server has a new owner since this schedule was saved; save it again to use it"
	authorGoneScheduleDetail = "the account that last saved this schedule lost access to the server; save it again to use it"
	stoppedByHandDetail      = "someone stopped the server before the run finished"
	stoppedForBackupDetail   = "the server was stopped for the backup"
	stayedStoppedDetail      = "; the server stayed stopped because "
)

// runMoved reports whether the run left the position the tick read, which live backups of other servers can make minutes old.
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

func (a *API) tickSchedule(ctx context.Context, d *DueSchedule, now time.Time) error {
	s := &d.Schedule
	if moved, err := a.runMoved(ctx, s); err != nil || moved {
		return err
	}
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
		_, err := a.Schedules.MissScheduleRun(ctx, s.ID, due, next,
			"felis-api was not running at the scheduled time")
		return err
	}
	ok, err := a.Schedules.ClaimScheduleRun(ctx, s.ID, &due, next, now)
	if err != nil || !ok {
		return err
	}
	markClaimed(s, now)
	return a.beginStep(ctx, s)
}

// markClaimed mirrors a successful ClaimScheduleRun in memory.
func markClaimed(s *Schedule, now time.Time) {
	s.RunStep, s.RunState, s.RunResume, s.RunStepAt = 0, phaseClaimed, false, new(now)
	s.RunCount++
	s.LastResult, s.LastDetail = "", ""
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
	if _, err := a.Console.RunCommand(ctx, s.Server, "say "+scheduleWarning(s.warnStep(), minutes, live)); err != nil {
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

func (a *API) beginCommandStep(ctx context.Context, s *Schedule, pos RunPos, step ScheduleStep, info *ServerInfo) error {
	if !info.Ready {
		if info.hibernated() {
			return a.alreadyThere(ctx, s, pos, "the server was hibernating")
		}
		return a.endRun(ctx, s, pos, ScheduleSkipped, "the server was not running")
	}
	if a.Console == nil {
		return a.failRun(ctx, s, pos, "the console is not configured")
	}
	// A command such as save-on would break into a backup that is copying the world.
	switch err := a.Cluster.CheckFileAccess(ctx, s.Server); {
	case errors.Is(err, ErrMaintenanceInProgress):
		return a.waitTurn(ctx, s, pos)
	case err != nil:
		return a.failRun(ctx, s, pos, "could not check what the world is used for: "+err.Error())
	}
	// A command is sent only from claimed, the phase that is never begun again.
	if pos.Phase == phaseQueued {
		sending := RunPos{s.RunStep, phaseClaimed}
		if err := a.moveRun(ctx, s, pos, sending, "", ""); err != nil || s.RunState != phaseClaimed {
			return err
		}
		pos = sending
	}
	out, err := a.Console.RunCommand(ctx, s.Server, step.Command)
	if errors.Is(err, ErrConsoleUnavailable) {
		return a.failRun(ctx, s, pos, "the server console could not be reached")
	}
	if err != nil {
		return a.failRun(ctx, s, pos, "the command failed: "+err.Error())
	}
	return a.stepDone(ctx, s, pos, stripFormatting(out))
}

func (a *API) beginPowerDownStep(ctx context.Context, s *Schedule, pos RunPos, step ScheduleStep, info *ServerInfo, running bool) error {
	if !running && step.Type == StepRestart {
		return a.alreadyThere(ctx, s, pos, "the server was not running")
	}
	if !running && !info.hibernated() {
		return a.alreadyThere(ctx, s, pos, "the server was already stopped")
	}
	if why := startRefusal(info); why != "" && startsAgain(s) {
		return a.failRun(ctx, s, pos, why)
	}
	if step.Type != StepRestart && lastStep(s) {
		if err := a.takeDown(ctx, s.Server, step.Type); err != nil {
			return a.failRun(ctx, s, pos, "could not stop the server: "+err.Error())
		}
		return a.stepDone(ctx, s, pos, "")
	}
	return a.downThen(ctx, s, pos, phaseStopping, step.Type)
}

func (a *API) beginBackupStep(ctx context.Context, s *Schedule, pos RunPos, info *ServerInfo, running bool) error {
	if _, ok := a.Backuper.(ScheduledBackuper); !ok {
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
			return a.failRun(ctx, s, pos, "could not read the backup store size: "+err.Error())
		}
	}
	exists, err := a.Cluster.WorldVolumeExists(ctx, s.Server)
	if err != nil {
		return a.failRun(ctx, s, pos, "could not look up the world volume: "+err.Error())
	}
	if !exists {
		return a.endRun(ctx, s, pos, ScheduleSkipped, "the server has no world yet")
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

// beginStep begins the step the run is at, from claimed or queued.
func (a *API) beginStep(ctx context.Context, s *Schedule) error {
	pos := RunPos{s.RunStep, s.RunState}
	step := s.Steps[s.RunStep]
	if step.Type == StepDelay {
		return a.moveRun(ctx, s, pos, RunPos{s.RunStep, phaseDelaying}, "", "")
	}
	if step.Type != StepCommand {
		busy, err := a.Schedules.OtherRunWorking(ctx, s.Server, s.ID)
		if err != nil {
			return a.failRun(ctx, s, pos, "could not look up the server's other tasks: "+err.Error())
		}
		if busy {
			return a.waitTurn(ctx, s, pos)
		}
	}
	info, err := a.Cluster.GetServer(ctx, s.Server)
	if errors.Is(err, ErrNotFound) {
		return a.endRun(ctx, s, pos, ScheduleSkipped, "the server no longer exists")
	}
	if err != nil {
		return a.failRun(ctx, s, pos, "could not read the server: "+err.Error())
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

// downThen persists phase before stopping so a crash between the two does not lose the server's running intent.
func (a *API) downThen(ctx context.Context, s *Schedule, pos RunPos, phase, step string) error {
	s.RunResume = true
	to := RunPos{s.RunStep, phase}
	if err := a.moveRun(ctx, s, pos, to, "", ""); err != nil || s.RunState != phase {
		return err
	}
	if err := a.takeDown(ctx, s.Server, step); err != nil {
		return a.failRun(ctx, s, to, "could not stop the server: "+err.Error())
	}
	return nil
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

// startsAgain reports whether the run starts the server again after taking it down in the current step.
func startsAgain(s *Schedule) bool {
	return s.Steps[s.RunStep].Type == StepRestart ||
		slices.ContainsFunc(s.Steps[s.RunStep+1:], func(step ScheduleStep) bool { return step.Type == StepStart })
}

func (a *API) stopForBackup(ctx context.Context, s *Schedule, pos RunPos, info *ServerInfo) error {
	if why := startRefusal(info); why != "" {
		return a.failRun(ctx, s, pos, why)
	}
	return a.downThen(ctx, s, pos, phaseBackupStopping, StepStop)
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
	return nil
}

// stepDone ends the run after its last step or begins the next one; what an earlier step recorded comes before detail.
func (a *API) stepDone(ctx context.Context, s *Schedule, pos RunPos, detail string) error {
	if lastStep(s) {
		if s.LastDetail != "" {
			detail = strings.TrimSuffix(s.LastDetail+"; "+detail, "; ")
		}
		return a.endRun(ctx, s, pos, ScheduleOK, detail)
	}
	next := RunPos{s.RunStep + 1, phaseClaimed}
	if err := a.moveRun(ctx, s, pos, next, "", ""); err != nil || s.RunState != phaseClaimed || s.RunStep != next.Step {
		return err
	}
	return a.beginStep(ctx, s)
}

func (a *API) advanceRun(ctx context.Context, s *Schedule, now time.Time) error {
	pos := RunPos{s.RunStep, s.RunState}
	if s.RunStep < 0 || s.RunStep >= len(s.Steps) {
		return a.endRun(ctx, s, pos, ScheduleFailed, "the run points past the last step")
	}
	waited := now.Sub(*s.RunStepAt)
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
	b, ok := a.Backuper.(ScheduledBackuper)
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
	err = b.BackupScheduled(ctx, s.Server, owner)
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
			result, detail = ScheduleFailed, "the backup did not finish within 45 minutes"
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
	outcome, why, err := a.startScheduled(ctx, s.Server)
	if errors.Is(err, ErrNotFound) {
		return a.endRun(ctx, s, pos, ScheduleSkipped, "the server no longer exists")
	}
	if outcome == startBlocked && waited < startWait {
		return err
	}
	if outcome == startDone {
		return a.serverStarted(ctx, s, pos)
	}
	if outcome == startRetiring && s.Steps[s.RunStep].Type == StepStart {
		return a.endRun(ctx, s, pos, ScheduleSkipped, why)
	}
	detail := "could not start the server: " + why
	if s.LastResult == ScheduleFailed {
		detail = s.LastDetail + stayedStoppedDetail + why
	}
	return a.endRun(ctx, s, pos, ScheduleFailed, detail)
}

func (a *API) serverStarted(ctx context.Context, s *Schedule, pos RunPos) error {
	s.RunResume = false
	if s.LastResult == ScheduleFailed {
		return a.endRun(ctx, s, pos, ScheduleFailed, s.LastDetail+"; the server was started again")
	}
	detail := s.LastDetail
	if s.Steps[s.RunStep].Type == StepBackup {
		detail = stoppedForBackupDetail
	}
	if lastStep(s) {
		return a.endRun(ctx, s, pos, ScheduleOK, detail)
	}
	to := RunPos{s.RunStep, phaseSettling}
	if err := a.moveRun(ctx, s, pos, to, "", detail); err != nil || s.RunState != phaseSettling {
		return err
	}
	return a.advanceSettling(ctx, s, to, 0)
}

// advanceSettling waits for a started server to be ready before the next step uses it.
func (a *API) advanceSettling(ctx context.Context, s *Schedule, pos RunPos, waited time.Duration) error {
	info, err := a.Cluster.GetServer(ctx, s.Server)
	if errors.Is(err, ErrNotFound) {
		return a.endRun(ctx, s, pos, ScheduleSkipped, "the server no longer exists")
	}
	if err != nil {
		return err
	}
	switch {
	case info.Ready:
		return a.stepDone(ctx, s, pos, "")
	case info.Phase == string(v1alpha1.PhaseFailed):
		return a.endRun(ctx, s, pos, ScheduleFailed, "the server failed to start")
	case waited >= max(startWait, time.Duration(info.StartTimeoutSeconds)*time.Second):
		return a.endRun(ctx, s, pos, ScheduleFailed, "the server did not become ready in time")
	}
	return nil
}

type startOutcome int

const (
	startDone startOutcome = iota
	// startBlocked may clear by itself, so the run tries again until its deadline.
	startBlocked
	startRefused
	startRetiring
)

// startScheduled bypasses the player cooldown; every outcome but startDone comes with a reason, startBlocked also with any error to log.
func (a *API) startScheduled(ctx context.Context, name string) (outcome startOutcome, why string, err error) {
	rec, err := a.Repo.ServerByName(ctx, name)
	if err != nil {
		return startBlocked, err.Error(), err
	}
	if rec.Retire != nil {
		return startRetiring, "the server is being given up or deleted", nil
	}
	info, err := a.Cluster.GetServer(ctx, name)
	if err != nil {
		return startBlocked, err.Error(), err
	}
	policy, _, err := a.readWakePolicy(ctx)
	if err != nil {
		return startBlocked, err.Error(), err
	}
	ok, err := a.withinRunningCap(ctx, info, policy.MaxRunningServers)
	if err != nil {
		return startBlocked, err.Error(), err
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
		return startBlocked, "the world is busy with " + maintenanceLabel(busy.Kind), nil
	case errors.As(err, &refused) && refused.code == "disk_full":
		return startRefused, refused.msg, nil
	case errors.As(err, &refused):
		return startBlocked, refused.msg, nil
	}
	return startBlocked, err.Error(), err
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

// advanceReturning waits as long as a backup may still hold the world.
func (a *API) advanceReturning(ctx context.Context, s *Schedule, pos RunPos, waited time.Duration) error {
	outcome, why, err := a.startScheduled(ctx, s.Server)
	if errors.Is(err, ErrNotFound) {
		return a.endRun(ctx, s, pos, s.LastResult, s.LastDetail)
	}
	if outcome == startBlocked && waited < backupWait {
		return err
	}
	if outcome == startDone {
		return a.endRun(ctx, s, pos, s.LastResult, s.LastDetail+"; the server was started again")
	}
	return a.endRun(ctx, s, pos, s.LastResult, s.LastDetail+stayedStoppedDetail+why)
}

func (a *API) endRun(ctx context.Context, s *Schedule, pos RunPos, result, detail string) error {
	detail = truncateUTF8(detail, maxScheduleDetail)
	now := a.now()
	ok, err := a.Schedules.FinishScheduleRun(ctx, s.ID, pos, result, detail, s.upcoming(now), now)
	if err != nil || !ok {
		return err
	}
	a.liveFailing.Delete(scheduleRun{s.ID, s.RunCount})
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
	owner, done, err := a.currentScheduleOwner(ctx, s, pos)
	if done {
		return err
	}
	if _, _, ok := a.liveBackupParts(); !ok {
		return a.stopForBackup(ctx, s, pos, info)
	}
	err = a.startLiveBackup(ctx, s.Server, owner, backupjob.ReasonScheduled)
	if err == nil {
		log.Printf("api: schedule %d started a backup of %s while it runs", s.ID, s.Server)
		return a.moveRun(ctx, s, pos, RunPos{s.RunStep, phaseBackingUp}, "", "")
	}
	held := liveBackupHeld(err)
	lasting := !held && a.liveFailingFor(s) >= liveRetryWait
	switch {
	case mustStopForBackup(err, info, lasting):
		log.Printf("api: schedule %d could not back %s up while it runs (%v); stopping it for the backup", s.ID, s.Server, err)
		return a.stopForBackup(ctx, s, pos, info)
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
	pos := RunPos{s.RunStep, s.RunState}
	if s.RunResume {
		return a.bringBack(ctx, s, pos, ScheduleSkipped, detail)
	}
	if s.RunState != "" {
		s.Enabled = false
		if err := a.endRun(ctx, s, pos, ScheduleSkipped, detail); err != nil {
			return err
		}
	}
	_, err := a.Schedules.DisableSchedule(ctx, s.ID, detail)
	return err
}

func (a *API) currentScheduleOwner(ctx context.Context, s *Schedule, pos RunPos) (string, bool, error) {
	rec, err := a.Repo.ServerByName(ctx, s.Server)
	if errors.Is(err, ErrNotFound) {
		return "", true, a.endRun(ctx, s, pos, ScheduleSkipped, "the server no longer exists")
	}
	if err != nil {
		return "", true, err
	}
	if rec.OwnerID != s.OwnerID {
		return "", true, a.stopStaleSchedule(ctx, s, staleScheduleDetail)
	}
	return rec.OwnerID, false, nil
}
