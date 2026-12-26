package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/maintenance"
)

// Restore chains persist on snapshot Jobs, keeping the world stopped between snapshot and restore and surviving API restarts.

const (
	ChainSnapshotRunning   = "running"
	ChainSnapshotSucceeded = "succeeded"
	ChainSnapshotFailed    = "failed"
)

type RestoreChain struct {
	Job          string // snapshot backup Job name
	Server       string
	BackupID     string // backup to restore
	BackupRef    string
	BackupSHA256 string
	Snapshot     string
}

const (
	ChainAbandonSnapshotFailed = "snapshot_failed"
	ChainAbandonNotConfigured  = "not_configured"
	ChainAbandonServerGone     = "server_gone"
	ChainAbandonServerStarted  = "server_started"
	ChainAbandonRestoreBusy    = "restore_busy"
	ChainAbandonBackupCorrupt  = "backup_corrupt"
	ChainAbandonNotStarted     = "restore_not_started"
)

// chainPatience is how long a restore may keep failing to start before its server is released.
const chainPatience = 10 * time.Minute

var chainAbandonText = map[string]string{
	ChainAbandonSnapshotFailed: "the safety backup failed, so the world was left as it was",
	ChainAbandonNotConfigured:  "restore is not configured",
	ChainAbandonServerGone:     "the server no longer exists",
	ChainAbandonServerStarted:  "the server was started before the restore could run",
	ChainAbandonRestoreBusy:    "another restore is running on this world",
	ChainAbandonBackupCorrupt:  "the backup to restore is damaged",
	ChainAbandonNotStarted:     "the restore could not be started for 10 minutes",
}

// chainAbandonMessage preserves unknown reason codes written by newer API versions.
func chainAbandonMessage(reason string) string {
	if s, ok := chainAbandonText[reason]; ok {
		return s
	}
	return reason
}

type RestoreChains interface {
	PendingRestoreChains(ctx context.Context) ([]RestoreChain, error)
	SettleRestoreChain(ctx context.Context, job, state, reason string) error
}

func (a *API) snapshotFirst() (RestoreSnapshotter, bool) {
	if a.RestoreChains == nil || a.Restorer == nil {
		return nil, false
	}
	s, ok := a.Backuper.(RestoreSnapshotter)
	return s, ok
}

// RecordRestores notes every restore that succeeded.
func (a *API) RecordRestores(ctx context.Context) error {
	if a.JobStatus == nil {
		return nil
	}
	jobs, err := a.JobStatus.RestoreJobs(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, j := range jobs {
		if j.Kind != "restore" || JobState(j.State) != JobStateSucceeded {
			continue
		}
		if err := a.Repo.RecordRestore(ctx, j.Server, j.RestoreRef, j.FinishedAt); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", j.Name, err))
		}
	}
	return errors.Join(errs...)
}

// SettleRestoreChains retries a restore that cannot be created for up to chainPatience, and abandons a chain at once after a failed snapshot or in an invalid state.
func (a *API) SettleRestoreChains(ctx context.Context) error {
	if a.RestoreChains == nil {
		return nil
	}
	chains, err := a.RestoreChains.PendingRestoreChains(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range chains {
		state, reason, err := a.settleRestoreChain(ctx, c)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.Job, err))
			since, _ := a.failingChains.LoadOrStore(c.Job, a.now())
			if a.now().Sub(since.(time.Time)) < chainPatience {
				continue
			}
			state, reason = maintenance.ThenRestoreAbandoned, ChainAbandonNotStarted
		}
		if state == "" {
			continue
		}
		if err := a.RestoreChains.SettleRestoreChain(ctx, c.Job, state, reason); err != nil {
			errs = append(errs, fmt.Errorf("%s: settle as %s: %w", c.Job, state, err))
			continue
		}
		a.failingChains.Delete(c.Job)
		if state == maintenance.ThenRestoreStarted {
			log.Printf("api: safety snapshot %s done; restoring %s from backup %s", c.Job, c.Server, c.BackupID)
		} else {
			log.Printf("api: restore of %s from backup %s abandoned: %s", c.Server, c.BackupID, chainAbandonMessage(reason))
			a.writeAudit(ctx, AuditEntry{
				Actor: "restore", Source: "restore", Action: "backup.restore.abandoned", ServerName: c.Server,
				Payload: auditPayload(map[string]any{"backup_id": c.BackupID, "reason": reason}),
			})
		}
	}
	return errors.Join(errs...)
}

// settleRestoreChain returns an empty state to keep the chain pending.
func (a *API) settleRestoreChain(ctx context.Context, c RestoreChain) (string, string, error) {
	switch c.Snapshot {
	case ChainSnapshotFailed:
		return maintenance.ThenRestoreAbandoned, ChainAbandonSnapshotFailed, nil
	case ChainSnapshotSucceeded:
	default:
		return "", "", nil
	}
	if a.Restorer == nil {
		return maintenance.ThenRestoreAbandoned, ChainAbandonNotConfigured, nil
	}
	// Do not replace the world if a server started despite the pending chain's volume hold.
	info, err := a.Cluster.GetServer(ctx, c.Server)
	if errors.Is(err, ErrNotFound) {
		return maintenance.ThenRestoreAbandoned, ChainAbandonServerGone, nil
	}
	if err != nil {
		return "", "", err
	}
	if info.Ready || info.DesiredState != string(v1alpha1.DesiredStopped) {
		return maintenance.ThenRestoreAbandoned, ChainAbandonServerStarted, nil
	}
	if err := a.Restorer.Restore(ctx, c.Server, c.BackupRef, c.BackupSHA256); err != nil {
		if isRestoreInProgress(err) {
			return maintenance.ThenRestoreAbandoned, ChainAbandonRestoreBusy, nil
		}
		if a.condemnArchive(ctx, c.BackupRef, err) {
			return maintenance.ThenRestoreAbandoned, ChainAbandonBackupCorrupt, nil
		}
		if errors.Is(err, ErrNotFound) {
			return maintenance.ThenRestoreAbandoned, ChainAbandonServerGone, nil
		}
		return "", "", err
	}
	return maintenance.ThenRestoreStarted, "", nil
}
