package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/archivepolicy"
	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/randid"
	"felis.lolicon.best/internal/reaper"
	"felis.lolicon.best/internal/software"
	ctrl "sigs.k8s.io/controller-runtime"
)

// Backup Jobs hold database credentials to record their archive row.
func cmdBackup(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "/etc/felis/felis.toml", "path to felis.toml")
	server := fs.String("server", "", "server name whose world is being backed up")
	formerOwner := fs.String("former-owner", "", "owner recorded on the backup row (empty for an unowned server)")
	worldsRoot := fs.String("worlds-root", "/world", "mount path of the world PVC being archived")
	reason := fs.String("reason", backupjob.ReasonManual, "world_backups reason: manual, pre_restore for the safety snapshot in front of a restore, migration for the copy taken when a server moves to another node, scheduled for felis-api's daily restore point, task for the backup step of a scheduled task, or replica for the frequent copy of a world on a worker")
	protect := fs.String("protect", "", "backup id the prune must keep (the one a chained restore extracts)")
	id := fs.String("id", "", "backup id to record (default: a random one)")
	awaitConfirmed := fs.Bool("await-confirmation", false, "record the backup only once felis-api has confirmed that --id is an intact copy of a running server's world")
	var takenAt time.Time
	fs.Func("taken-at", "RFC 3339 time of the world state being archived (default: when the backup is recorded)", func(v string) (err error) {
		takenAt, err = time.Parse(time.RFC3339, v)
		return err
	})
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *server == "" {
		fmt.Fprintln(stderr, "felis backup: --server is required")
		return 2
	}
	if _, _, ok := backupPolicy(*reason, reaper.DefaultConfig()); !ok {
		fmt.Fprintf(stderr, "felis backup: unknown --reason %q (manual, %s, %s, %s, %s or %s)\n", *reason,
			backupjob.ReasonPreRestore, backupjob.ReasonMigration, backupjob.ReasonScheduled, backupjob.ReasonTask, backupjob.ReasonReplica)
		return 2
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis backup: %v\n", err)
		return 1
	}
	if cfg.Archive.Store != "tarLocal" {
		fmt.Fprintf(stderr, "felis backup: archive store %q is not implemented in this build (only tarLocal)\n", cfg.Archive.Store)
		return 1
	}
	// The Owner's retention policy, read once the database is open, overrides this [archive] parse.
	rcfg, err := reaperConfig(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "felis backup: %v\n", err)
		return 1
	}

	if halfRestored(*worldsRoot) {
		return refuseHalfRestored(*reason, *server, stdout, stderr)
	}
	if backupjob.SkipsEmptyWorld(*reason) && emptyWorld(*worldsRoot) {
		fmt.Fprintf(stdout, "felis backup: the world of %s holds no files, so there is nothing to back up\n", *server)
		return 0
	}

	// The world PVC is mounted at worldsRoot, so the resolver returns it for any target.
	archiver := &backup.TarLocal{
		BackupRoot: cfg.Archive.LocalPath,
		Resolve: func(string) (string, error) {
			return *worldsRoot, nil
		},
		MinFree: backup.MinFreeAfter,
	}

	ctx := ctrl.SetupSignalHandler()
	drv, err := openPodStore(ctx, cfg.Database.URL, "backup", stderr)
	if err != nil {
		fmt.Fprintf(stderr, "felis backup: open database: %v\n", err)
		return 1
	}
	// A database restore waits for every other client, so no connection stays open while the world is packed.
	drv.Close()

	// The archive store shares the node's disk, so a backup must not push it into eviction.
	if err := backup.CheckRoom(cfg.Archive.LocalPath, *worldsRoot, backup.MinFreeAfter); err != nil {
		fmt.Fprintf(stderr, "felis backup: %v\n", err)
		return 1
	}

	a, err := archiver.Archive(ctx, *server, naming.WorldPVCName(*server))
	if err != nil {
		fmt.Fprintf(stderr, "felis backup: archive: %v\n", err)
		return 1
	}
	ref, size := a.Ref, a.Size
	if len(a.Skipped) > 0 {
		fmt.Fprintf(stderr, "felis backup: %d entries are not plain files or directories and are not in the archive: %s\n",
			len(a.Skipped), strings.Join(a.Skipped[:min(len(a.Skipped), 10)], ", "))
	}

	if *awaitConfirmed {
		err := awaitConfirmation(ctx, func() (bool, error) { return copyConfirmed(ctx, cfg.Database.URL, *id, stderr) })
		if err != nil {
			return dropUnrecorded(ctx, archiver, ref, err, stderr)
		}
	}
	drv, err = openPodStore(ctx, cfg.Database.URL, "backup", stderr)
	if err != nil {
		return dropUnrecorded(ctx, archiver, ref, err, stderr)
	}
	defer drv.Close()
	policyErr := archivepolicy.ApplyFrom(ctx, drv.DB(), &rcfg)
	keep, retention, _ := backupPolicy(*reason, rcfg)

	rec := reaper.BackupRecord{
		ID:          cmp.Or(*id, "bk-"+randid.Hex(16)),
		ServerName:  *server,
		FormerOwner: *formerOwner,
		BackupRef:   string(ref),
		SizeBytes:   size,
		Reason:      *reason,
		TakenAt:     takenAt,
		ExpiresAt:   time.Now().Add(retention),

		SHA256:         a.SHA256,
		SkippedEntries: len(a.Skipped),
	}
	if installed, err := software.ReadRecord(*worldsRoot); err != nil {
		fmt.Fprintf(stderr, "felis backup: the world's software record is unreadable, so the backup names no software: %v\n", err)
	} else if installed != nil {
		s := installed.Plan.Spec
		rec.Software = &reaper.Software{Type: string(s.Type), MinecraftVersion: s.MinecraftVersion, Build: s.Build}
	}
	st := reaper.NewPGStore(drv.DB())
	if err := st.InsertBackup(ctx, rec); err != nil {
		return dropUnrecorded(ctx, archiver, ref, err, stderr)
	}

	fmt.Fprintf(stdout, "felis backup: server=%s archived %d bytes to %s (backup %s)\n", *server, size, ref, rec.ID)
	if policyErr != nil {
		fmt.Fprintf(stderr, "felis backup: the panel's retention policy is unreadable, so no older backup is removed and this one expires by [archive]: %v\n", policyErr)
		return 0
	}
	pruneBackups(ctx, st, archiver, *server, *formerOwner, *reason, keep, *protect, stdout, stderr)
	return 0
}

const (
	// confirmWait leaves felis-api time to restart and the game time to answer.
	confirmWait = 10 * time.Minute
	confirmPoll = 3 * time.Second
)

var errCopyUnconfirmed = fmt.Errorf("it was not confirmed within %d minutes that saving stayed off while the world was being copied", confirmWait/time.Minute)

// awaitConfirmation returns nil only once confirmed has reported true.
func awaitConfirmation(ctx context.Context, confirmed func() (bool, error)) error {
	deadline := time.Now().Add(confirmWait)
	for {
		ok, err := confirmed()
		if ok && err == nil {
			return nil
		}
		if !time.Now().Before(deadline) {
			return cmp.Or(err, errCopyUnconfirmed)
		}
		if err := waitCtx(ctx, confirmPoll); err != nil {
			return err
		}
	}
}

// copyConfirmed keeps no connection open, because a database restore waits for every other client.
func copyConfirmed(ctx context.Context, url, id string, stderr io.Writer) (bool, error) {
	drv, err := openPodStore(ctx, url, "backup", stderr)
	if err != nil {
		return false, err
	}
	defer drv.Close()
	return backupjob.Confirmed(ctx, drv.DB(), id)
}

// dropUnrecorded removes an archive that has no row, because retention would never expire it.
func dropUnrecorded(ctx context.Context, archiver *backup.TarLocal, ref backup.ArchiveRef, cause error, stderr io.Writer) int {
	if err := archiver.Delete(ctx, ref); err != nil {
		fmt.Fprintf(stderr, "felis backup: the backup failed (%v), and its archive %s could not be removed: %v\n", cause, ref, err)
		return 1
	}
	fmt.Fprintf(stderr, "felis backup: the backup failed and its archive was removed: %v\n", cause)
	return 1
}

// refuseHalfRestored lets a restore go ahead without a safety snapshot: the one taken before the world broke is worth more than a copy of the broken world.
func refuseHalfRestored(reason, server string, stdout, stderr io.Writer) int {
	if reason == backupjob.ReasonPreRestore {
		fmt.Fprintf(stdout, "felis backup: the last restore into %s did not finish, so no safety snapshot is taken of it\n", server)
		return 0
	}
	fmt.Fprintf(stderr, "felis backup: %v\n", halfRestoredError(server))
	return 1
}

func halfRestored(worldsRoot string) bool {
	_, err := os.Lstat(filepath.Join(worldsRoot, backup.IncompleteRestoreMarker))
	return err == nil
}

func emptyWorld(worldsRoot string) bool {
	entries, err := os.ReadDir(worldsRoot)
	return err == nil && !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() != "lost+found" })
}

func halfRestoredError(server string) error {
	return fmt.Errorf("the last restore into %s did not finish, so its world may be part old and part new; restore a backup first, or delete %s in the file manager to keep the world as it is", server, backup.IncompleteRestoreMarker)
}

const (
	preRestoreKeep = 3 // safety snapshots, and copies made for a node move, kept per server
	// replicaKeep and replicaRetention bound a worker's frequent world copies; only the newest matter to a failover.
	replicaKeep      = 2
	replicaRetention = 48 * time.Hour
)

// backupPolicy returns the keep count and retention for a backup reason; ok is false for a reason this command does not record.
func backupPolicy(reason string, rcfg reaper.Config) (keep int, retention time.Duration, ok bool) {
	switch reason {
	case backupjob.ReasonManual:
		return rcfg.ManualKeep, rcfg.ManualRetention, true
	case backupjob.ReasonPreRestore, backupjob.ReasonMigration:
		return preRestoreKeep, rcfg.ManualRetention, true
	case backupjob.ReasonScheduled:
		return rcfg.ScheduledKeep, rcfg.ScheduledRetention, true
	case backupjob.ReasonTask:
		return rcfg.TaskKeep, rcfg.ScheduledRetention, true
	case backupjob.ReasonReplica:
		return replicaKeep, replicaRetention, true
	default:
		return 0, 0, false
	}
}

// pruneBackups never removes protect; a failed removal is reported and retried after the next backup.
func pruneBackups(ctx context.Context, st *reaper.PGStore, archiver interface {
	Delete(context.Context, backup.ArchiveRef) error
}, server, owner, reason string, keep int, protect string, stdout, stderr io.Writer) {
	excess, err := st.ExcessBackups(ctx, server, owner, reason, keep, protect)
	if err != nil {
		fmt.Fprintf(stderr, "felis backup: list older backups of %s: %v\n", server, err)
		return
	}
	for _, b := range excess {
		deleted, err := st.DeleteBackup(ctx, b.ID, time.Now(), func() error {
			return archiver.Delete(ctx, backup.ArchiveRef(b.BackupRef))
		})
		if err != nil {
			fmt.Fprintf(stderr, "felis backup: remove older backup %s: %v\n", b.ID, err)
			continue
		}
		if !deleted {
			continue
		}
		fmt.Fprintf(stdout, "felis backup: removed older %s backup %s of %s (keeping the newest %d)\n", reason, b.ID, server, keep)
	}
}
