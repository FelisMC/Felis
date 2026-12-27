package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/rcon"
)

// Live backup pauses game saving only for the world copy; plugin databases outside the save system are not transactionally snapshotted.

const liveFreezeCap = 5 * time.Minute

// liveFlushTimeout leaves save-off and the creation of the Job time before the world lock runs out.
const liveFlushTimeout = maintenance.Grace - 30*time.Second

// liveUnrecordedGrace outlasts save-off, the flush and the creation of the Job.
const liveUnrecordedGrace = liveFlushTimeout + time.Minute

// liveAnswerTimeout is as long as Minecraft by default lets a tick stall before it ends the game.
const liveAnswerTimeout = time.Minute

// liveStuckAfter gives SettleLiveBackups several attempts to turn saving back on before the console counts as silent.
const liveStuckAfter = liveUnrecordedGrace + 3*liveAnswerTimeout

var backupDroppedText = map[string]string{
	maintenance.BackupDroppedServerStopped: "the server stopped or restarted before the copy of its world was confirmed",
	maintenance.BackupDroppedCopyTimeout:   "copying the world took longer than 5 minutes",
	maintenance.BackupDroppedSavingResumed: "it could not be confirmed that saving stayed off while the world was being copied",
}

// LiveBackuper uses an empty reason for manual backups and scheduled or replica for background copies.
type LiveBackuper interface {
	BackupLive(ctx context.Context, serverName, formerOwner, reason string) (string, error)
}

var errLiveBackupUnavailable = newError(http.StatusConflict, "not_stopped",
	"stop the server before backing up its world")

var errLiveBackupConsole = newError(http.StatusServiceUnavailable, "live_backup_console",
	"the server did not respond over its console, so it could not be backed up while running; try again or stop it first")

func (a *API) liveBackupParts() (LiveBackupCluster, LiveBackuper, bool) {
	lc, ok := a.Cluster.(LiveBackupCluster)
	if !ok || a.Console == nil {
		return nil, nil, false
	}
	lb, ok := a.Backuper.(LiveBackuper)
	return lc, lb, ok
}

// startLiveBackup undoes a failed start; when saving cannot be turned back on, the freeze stays for SettleLiveBackups to retry.
func (a *API) startLiveBackup(ctx context.Context, name, reason string) error {
	lc, lb, ok := a.liveBackupParts()
	if !ok {
		return errLiveBackupUnavailable
	}
	if reason != "" {
		busy, err := a.copyingNearby(ctx, lc, name)
		if err != nil {
			return err
		}
		if busy {
			return ErrMaintenanceInProgress
		}
	}
	f, err := lc.AcquireLiveBackup(ctx, name)
	if err != nil {
		return err
	}
	thaw := func(wasOff bool) {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if !wasOff {
			if _, err := a.Console.RunCommand(cleanup, name, "save-on"); err != nil {
				log.Printf("api: live backup of %s: could not turn saving back on, will retry: %v", name, err)
				return
			}
		}
		if err := lc.ClearLiveBackup(cleanup, name); err != nil {
			log.Printf("api: live backup of %s: could not clear the freeze: %v", name, err)
		}
	}
	owner, err := a.lockedWorldOwner(ctx, name)
	if err != nil {
		thaw(true)
		return err
	}
	off, cancel := context.WithTimeout(ctx, 15*time.Second)
	reply, err := a.Console.RunCommand(off, name, "save-off")
	cancel()
	if err != nil {
		log.Printf("api: live backup of %s: save-off failed: %v", name, err)
		// A command sent without a reply may still have run.
		thaw(errors.Is(err, rcon.ErrDial))
		return errLiveBackupConsole
	}
	wasOff := savingUnchanged(reply)
	flush, cancel := context.WithTimeout(ctx, liveFlushTimeout)
	err = rcon.SaveWorld(flush, func(command string) (string, error) { return a.Console.RunCommand(flush, name, command) })
	cancel()
	if err != nil {
		log.Printf("api: live backup of %s: saving the world failed: %v", name, err)
		thaw(wasOff)
		return errLiveBackupConsole
	}
	job, err := lb.BackupLive(ctx, name, owner, reason)
	if err == nil {
		f.Job, f.WasOff = job, wasOff
		err = lc.SaveLiveBackup(ctx, f)
	}
	if err == nil {
		return nil
	}
	// A Job whose creation reported an error may exist all the same, and it must be gone before the game writes again.
	delCtx, delCancel := detachedCleanupCtx(ctx)
	defer delCancel()
	if derr := lc.DeleteLiveBackupJob(delCtx, name, job); derr != nil {
		log.Printf("api: live backup of %s: could not drop its Job, saving stays off until the retry: %v", name, derr)
		return err
	}
	thaw(wasOff)
	return err
}

// copyingNearby reports that a world on the same node is being copied, so that copies do not slow each other past liveFreezeCap.
func (a *API) copyingNearby(ctx context.Context, lc LiveBackupCluster, name string) (bool, error) {
	info, err := a.Cluster.GetServer(ctx, name)
	if err != nil {
		return false, err
	}
	return a.copyingOn(ctx, lc, info.NodeName)
}

func (a *API) copyingOn(ctx context.Context, lc LiveBackupCluster, node string) (bool, error) {
	freezes, err := lc.ListLiveBackups(ctx)
	if err != nil {
		return false, err
	}
	now := a.now()
	return slices.ContainsFunc(freezes, func(f LiveFreeze) bool {
		return f.Node == node && now.Sub(f.Started) < liveFreezeCap
	}), nil
}

// savingUnchanged reports a save-off or save-on that found saving in the requested state.
func savingUnchanged(reply string) bool {
	return strings.Contains(strings.ToLower(reply), "already")
}

// SettleLiveBackups thaws on copy completion, game restart or freeze expiry and discards potentially torn copies.
func (a *API) SettleLiveBackups(ctx context.Context) error {
	lc, ok := a.Cluster.(LiveBackupCluster)
	if !ok || a.Console == nil {
		return nil
	}
	freezes, err := lc.ListLiveBackups(ctx)
	if err != nil {
		return err
	}
	errs := make([]error, len(freezes))
	var wg sync.WaitGroup
	for i, f := range freezes {
		wg.Go(func() { errs[i] = a.settleLiveBackup(ctx, lc, f) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (a *API) settleLiveBackup(ctx context.Context, lc LiveBackupCluster, f LiveFreeze) error {
	p, err := lc.LiveBackupProgress(ctx, f)
	if err != nil {
		return err
	}
	age := a.now().Sub(f.Started)
	samePod := p.PodUID != "" && p.PodUID == f.PodUID && p.Restarts == f.Restarts
	running := p.JobExists && !p.JobFinished
	confirmed := p.Released || p.Dropped == "" && a.copyConfirmed(f)
	unrecorded := f.Job == ""
	f.Job = cmp.Or(f.Job, p.Job)
	switch {
	case unrecorded && age < liveUnrecordedGrace:
		return nil
	case p.Dropped == maintenance.BackupDroppedSavingResumed:
		return a.dropUnconfirmedCopy(ctx, lc, f, p, p.Dropped)
	case f.Job != "" && !samePod && !confirmed:
		return a.dropUnconfirmedCopy(ctx, lc, f, p, maintenance.BackupDroppedServerStopped)
	case unrecorded:
		// An unrecorded Job may copy after thaw; discard it because the source can change.
		if err := lc.DeleteLiveBackupJob(ctx, f.Server, ""); err != nil {
			return err
		}
		p.JobExists = p.JobFinished
	case confirmed, !samePod, p.StagingDone, !running:
	case age >= liveFreezeCap:
		log.Printf("api: live backup of %s: the copy took longer than %s; dropping it so the world saves again", f.Server, liveFreezeCap)
		if err := lc.DropLiveBackupJob(ctx, f.Job, maintenance.BackupDroppedCopyTimeout); err != nil {
			return err
		}
		p.Dropped = maintenance.BackupDroppedCopyTimeout
	default:
		return nil
	}
	if samePod && !confirmed {
		stayedOff, err := a.thawAnswered(ctx, f)
		if err != nil {
			return err
		}
		if !stayedOff && f.Job != "" && p.Dropped == "" {
			return a.dropUnconfirmedCopy(ctx, lc, f, p, maintenance.BackupDroppedSavingResumed)
		}
	}
	if p.JobExists && p.Dropped == "" {
		if err := a.confirmCopy(ctx, lc, f, p); err != nil {
			return err
		}
	}
	return lc.ClearLiveBackup(ctx, f.Server)
}

// copyConfirmed reports that the game has answered for the copy of this freeze, which it does only once.
func (a *API) copyConfirmed(f LiveFreeze) bool {
	started, ok := a.liveConfirmed.Load(f.Server)
	return ok && started.(time.Time).Equal(f.Started)
}

// confirmCopy labels the Job before it may record its archive, so that a recorded copy is never dropped.
func (a *API) confirmCopy(ctx context.Context, lc LiveBackupCluster, f LiveFreeze, p LiveProgress) error {
	a.liveConfirmed.Store(f.Server, f.Started)
	if !p.Released {
		if err := lc.ReleaseLiveBackupWorld(ctx, f.Job); err != nil {
			return err
		}
	}
	if p.UploadID != "" {
		return nil
	}
	return a.storeConfirmation(ctx, backupjob.BackupID(f.Job))
}

// storeConfirmation tells the Job that waits to record the backup id, because it cannot read its own label.
func (a *API) storeConfirmation(ctx context.Context, id string) error {
	a.liveConfirmMu.Lock()
	defer a.liveConfirmMu.Unlock()
	stored, err := a.Repo.GetSetting(ctx, backupjob.ConfirmedKey)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	value, err := backupjob.WithConfirmed(stored, id, a.now())
	if err != nil {
		return err
	}
	return a.Repo.CompareAndSetSetting(ctx, backupjob.ConfirmedKey, stored, value)
}

// thawAnswered turns saving back on and reports whether it was still off, because a game that shuts down turns it on itself before its last save.
func (a *API) thawAnswered(ctx context.Context, f LiveFreeze) (bool, error) {
	command := "save-on"
	if f.WasOff {
		command = "list"
	}
	on, cancel := context.WithTimeout(ctx, liveAnswerTimeout)
	defer cancel()
	reply, err := a.Console.RunCommand(on, f.Server, command)
	if err != nil {
		return false, err
	}
	if strings.HasPrefix(reply, "Error executing") {
		return false, fmt.Errorf("live backup of %s: the game answered %s with %q", f.Server, command, reply)
	}
	return f.WasOff || !savingUnchanged(reply), nil
}

// dropUnconfirmedCopy keeps the freeze until nothing can record the archive any more, and then withdraws a record made before the drop.
func (a *API) dropUnconfirmedCopy(ctx context.Context, lc LiveBackupCluster, f LiveFreeze, p LiveProgress, cause string) error {
	if p.JobExists && p.Dropped == "" {
		log.Printf("api: live backup of %s: %s; dropping the copy", f.Server, backupDroppedText[cause])
		if err := lc.DropLiveBackupJob(ctx, f.Job, cause); err != nil {
			return err
		}
	}
	if p.Recording || p.JobExists && !p.JobFinished {
		return nil
	}
	id := backupjob.BackupID(cmp.Or(p.UploadID, f.Job))
	if err := a.Repo.ExpireBackup(ctx, id, a.now()); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return lc.ClearLiveBackup(ctx, f.Server)
}
