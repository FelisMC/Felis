package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/maintenance"
)

// BackgroundBackuper copies the world of a server that is stopped or frozen.
type BackgroundBackuper interface {
	BackupInBackground(ctx context.Context, serverName, formerOwner, reason string) error
}

type ScheduledCandidate struct {
	Name   string
	Stored int // the owner's scheduled backups of this server
}

// ScheduleStore prioritizes worlds with no scheduled backup, then the longest waiting, and only includes worlds played since both the claim and the last intact backup.
type ScheduleStore interface {
	// unowned adds unprotected servers nobody owns; protected ones are always included.
	ScheduledBackupCandidates(ctx context.Context, before time.Time, unowned bool) ([]ScheduledCandidate, error)
}

type WorldJobCounter interface {
	RunningWorldJobs(ctx context.Context) (int, error)
}

// Use a separate audit action so scheduled backups do not consume the owner's manual cooldown.
const (
	scheduledBackupActor  = "scheduler"
	scheduledBackupAction = "backup.scheduled"
)

// BackupScheduler starts at most one backup per tick and waits for the background backups that run.
type BackupScheduler struct {
	API   *API
	Store ScheduleStore
	Jobs  WorldJobCounter
	// Every<=0 disables scheduled backups.
	Every time.Duration

	// tried delays failed or missing-volume worlds by Every/4 instead of retrying each tick.
	tried map[string]time.Time
	// failed is when a server that failed to start was last logged.
	failed map[string]time.Time
	full   bool
}

func (s *BackupScheduler) storeIsFull(ctx context.Context) (bool, error) {
	limit := s.API.backupStoreCap(ctx)
	if limit <= 0 {
		return false, nil
	}
	used, err := s.API.Repo.BackupStoreBytes(ctx)
	if err != nil {
		return false, fmt.Errorf("read the backup store size: %w", err)
	}
	full := used >= limit
	if full != s.full {
		if full {
			log.Printf("api: the backup store holds %d of its %d bytes ([archive] max_local_bytes); scheduled backups only replace older ones until it has room", used, limit)
		} else {
			log.Printf("api: the backup store is below [archive] max_local_bytes; every server gets scheduled backups again")
		}
		s.full = full
	}
	return full, nil
}

func (s *BackupScheduler) tryCandidate(ctx context.Context, b BackgroundBackuper, c ScheduledCandidate, now time.Time) (bool, error) {
	exists, err := s.API.Cluster.WorldVolumeExists(ctx, c.Name)
	if err != nil {
		return false, fmt.Errorf("look up the world volume of %s: %w", c.Name, err)
	}
	if !exists {
		s.tried[c.Name] = now
		return false, nil
	}
	var busy *MaintenanceBusyError
	lock, err := s.API.Cluster.AcquireMaintenance(ctx, c.Name, maintenance.KindBackup)
	switch {
	case errors.Is(err, ErrNotStopped):
		return s.startLive(ctx, c, now)
	case errors.As(err, &busy), errors.Is(err, ErrMaintenanceInProgress):
		return false, nil
	case errors.Is(err, ErrNotFound):
		s.tried[c.Name] = now
		return false, nil
	case err != nil:
		return false, fmt.Errorf("lock the world of %s: %w", c.Name, err)
	}
	owner, err := s.API.lockedWorldOwner(ctx, c.Name)
	if err == nil {
		err = b.BackupInBackground(ctx, c.Name, owner, backupjob.ReasonScheduled)
	}
	// The Job holds the volume after creation; the annotation protects only the admission gap.
	s.API.releaseMaintenance(ctx, c.Name, lock)
	s.tried[c.Name] = now
	if err != nil {
		return false, fmt.Errorf("start the scheduled backup of %s: %w", c.Name, err)
	}
	log.Printf("api: started the scheduled backup of %s", c.Name)
	s.API.writeAudit(ctx, AuditEntry{
		Actor: scheduledBackupActor, Source: scheduledBackupActor,
		Action: scheduledBackupAction, ServerName: c.Name,
	})
	return true, nil
}

func (s *BackupScheduler) Tick(ctx context.Context) error {
	b, ok := s.API.Backuper.(BackgroundBackuper)
	every, keep := s.Every, 0
	if s.API.ArchivePolicy != nil {
		policy := s.API.ArchivePolicy.Reaper(ctx)
		every, keep = policy.ScheduledEvery, policy.ScheduledKeep
	}
	if !ok || every <= 0 {
		return nil
	}
	now := s.API.now()

	running, err := s.Jobs.RunningWorldJobs(ctx)
	if err != nil {
		return fmt.Errorf("count running scheduled and replica backups: %w", err)
	}
	if running > 0 {
		return nil
	}
	full, err := s.storeIsFull(ctx)
	if err != nil {
		return err
	}

	mode, err := s.API.effectiveMode(ctx)
	if err != nil {
		return fmt.Errorf("read the platform mode: %w", err)
	}
	due, err := s.Store.ScheduledBackupCandidates(ctx, now.Add(-every), mode == ModeTeam)
	if err != nil {
		return fmt.Errorf("list the worlds due a scheduled backup: %w", err)
	}
	if s.tried == nil {
		s.tried, s.failed = map[string]time.Time{}, map[string]time.Time{}
	}
	for name, at := range s.tried {
		if now.Sub(at) >= every {
			delete(s.tried, name)
		}
	}
	for _, c := range due {
		// A full store only takes a backup that pushes out an older one of the same server.
		if full && (keep <= 0 || c.Stored < keep) {
			continue
		}
		if at, ok := s.tried[c.Name]; ok && now.Sub(at) < every/4 {
			continue
		}
		if started, err := s.tryCandidate(ctx, b, c, now); started || err != nil {
			return err
		}
	}
	return nil
}

// noteFailedServer reports a server whose failed start keeps its world from being backed up until somebody stops it.
func (s *BackupScheduler) noteFailedServer(ctx context.Context, name string, now time.Time) error {
	info, err := s.API.Cluster.GetServer(ctx, name)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the state of %s: %w", name, err)
	}
	if info.Phase == string(v1alpha1.PhaseFailed) && now.Sub(s.failed[name]) >= 24*time.Hour {
		s.failed[name] = now
		log.Printf("api: no scheduled backup of %s: it failed to start and is backed up once it is stopped", name)
	}
	return nil
}

// startLive retries console failures after a quarter interval; transitional, unsupported or busy servers wait for later ticks.
func (s *BackupScheduler) startLive(ctx context.Context, c ScheduledCandidate, now time.Time) (bool, error) {
	var busy *MaintenanceBusyError
	switch err := s.API.startLiveBackup(ctx, c.Name, backupjob.ReasonScheduled); {
	case err == nil:
	case errors.Is(err, ErrNotRunning):
		return false, s.noteFailedServer(ctx, c.Name, now)
	case errors.As(err, &busy), errors.Is(err, ErrMaintenanceInProgress), errors.Is(err, errLiveBackupUnavailable):
		return false, nil
	case errors.Is(err, errLiveBackupConsole), errors.Is(err, ErrNotFound):
		s.tried[c.Name] = now
		return false, nil
	default:
		s.tried[c.Name] = now
		return false, fmt.Errorf("start the live scheduled backup of %s: %w", c.Name, err)
	}
	s.tried[c.Name] = now
	log.Printf("api: started the scheduled backup of %s while it runs", c.Name)
	s.API.writeAudit(ctx, AuditEntry{
		Actor: scheduledBackupActor, Source: scheduledBackupActor,
		Action: scheduledBackupAction, ServerName: c.Name, Payload: []byte(`{"live":true}`),
	})
	return true, nil
}
