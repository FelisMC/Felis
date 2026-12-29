package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/naming"
)

// errNoWorldVolume rejects missing PVCs before a backup or restore Job would hang Pending.
func errNoWorldVolume() error {
	return newError(http.StatusConflict, "no_world_volume",
		"this server has no world volume yet — start it once to create it, then retry")
}

// handleListBackups scopes non-staff queries to former ownership; request filters can only narrow that scope.
func (a *API) handleListBackups(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	q := r.URL.Query()
	opts := BackupListOpts{Server: q.Get("server"), Detached: q.Get("detached") == "true"}
	// Reserved system-server names remain valid backup-list filters for staff.
	if opts.Server != "" {
		if err := naming.ValidateSystemServerName(opts.Server); err != nil {
			writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
			return
		}
	}
	opts.Limit, opts.Offset = pageParams(q)
	if opts.Limit <= 0 {
		opts.Limit = DefaultBackupListLimit
	}
	opts.Limit = min(opts.Limit, MaxBackupListLimit)
	opts.Offset = max(opts.Offset, 0)

	var (
		backups []BackupView
		total   int
		err     error
	)
	switch {
	case p.IsOwner():
		backups, total, err = a.Repo.AllBackups(r.Context(), opts)
	case p.IsAdmin():
		backups, total, err = a.Repo.BackupsForAdmin(r.Context(), p.UserID, opts)
	default:
		backups, total, err = a.Repo.BackupsForUser(r.Context(), p.UserID, opts)
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	if backups == nil {
		backups = []BackupView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"backups": backups, "total": total})
}

func backupAccessible(p *Principal, rec *ServerRecord, collabRole string, backup *BackupRecord) bool {
	if p.IsOwner() || p.IsAdmin() && !backup.Guarded {
		return true
	}
	if p.UserID != "" && backup.FormerOwner == p.UserID {
		return true
	}
	return collabRole == CollabRoleManager && rec != nil && backup.FormerOwner == rec.OwnerID &&
		!backup.CreatedAt.Before(rec.HeldSince)
}

// handleDeleteBackup expires the row immediately; running restores block deletion, and retention later removes the archive.
func (a *API) handleDeleteBackup(w http.ResponseWriter, r *http.Request) {
	backup, err := a.callerBackup(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	needed, err := a.neededByRestore(r.Context(), backup)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if needed {
		writeError(w, r, newError(http.StatusConflict, "restore_in_progress",
			"a restore, migration or failover needs this backup; delete it once that has finished"))
		return
	}
	if err := a.Repo.ExpireBackup(r.Context(), backup.ID, a.now()); err != nil {
		if errors.Is(err, ErrNotFound) {
			err = errNoBackup
		}
		writeError(w, r, err)
		return
	}
	a.auditDetail(r, "backup.delete", backup.ServerName,
		map[string]any{"backup_id": backup.ID, "former_owner": backup.FormerOwner, "size_bytes": backup.SizeBytes})
	writeJSON(w, http.StatusOK, map[string]any{"id": backup.ID, "status": "expired"})
}

// callerBackup resolves the backup in the path for a caller who may manage it, whether or not its server still exists.
func (a *API) callerBackup(r *http.Request) (*BackupRecord, error) {
	backup, err := a.Repo.BackupByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		err = errNoBackup
	}
	if err != nil {
		return nil, err
	}
	return backup, a.authorizeBackup(r.Context(), principalFromContext(r.Context()), backup)
}

// authorizeBackup lets the former owner keep their archive even after someone else takes the server name.
func (a *API) authorizeBackup(ctx context.Context, p *Principal, backup *BackupRecord) error {
	formerOwner := p.UserID != "" && backup.FormerOwner == p.UserID
	rec, err := a.Repo.ServerByName(ctx, backup.ServerName)
	if errors.Is(err, ErrNotFound) {
		if backupAccessible(p, nil, "", backup) {
			return nil
		}
		return errNoBackup
	}
	if err != nil {
		return err
	}
	if formerOwner && rec.OwnerID != backup.FormerOwner {
		return nil
	}
	allowed, collabRole, err := a.checkServerAccess(ctx, p, backup.ServerName, rec, ActionManage)
	if err != nil {
		return err
	}
	if !allowed && p.IsAdmin() {
		return errForbidden
	}
	if !allowed || !backupAccessible(p, rec, collabRole, backup) {
		return errNoBackup
	}
	return nil
}

func (a *API) neededByRestore(ctx context.Context, b *BackupRecord) (bool, error) {
	if a.JobStatus != nil {
		jobs, err := a.JobStatus.RestoreJobs(ctx)
		if err != nil || restoreMayRead(jobs, b) {
			return true, err
		}
	}
	if a.Distribution == nil {
		return false, nil
	}
	return a.Distribution.NeedsArchive(ctx, b.BackupRef)
}

// restoreMayRead includes unfinished restores of this backup and safety snapshots awaiting its restoration, on any server.
func restoreMayRead(jobs []AsyncJob, b *BackupRecord) bool {
	for _, j := range jobs {
		if j.Kind == "restore" && JobState(j.State) == JobStateRunning && j.RestoreRef == b.BackupRef {
			return true
		}
		if j.ThenRestore == maintenance.ThenRestorePending && j.RestoreBackupID == b.ID {
			return true
		}
	}
	return false
}

func (a *API) resolveRestorableBackup(w http.ResponseWriter, r *http.Request, p *Principal, rec *ServerRecord, collabRole string, backupID string) (*BackupRecord, bool) {
	var (
		backup *BackupRecord
		err    error
	)
	if backupID != "" {
		backup, err = a.Repo.BackupByID(r.Context(), backupID)
		if errors.Is(err, ErrNotFound) {
			err = errNoBackup
		}
		if err != nil {
			writeError(w, r, err)
			return nil, false
		}
		if backup.ServerName != rec.Name {
			movable, err := a.archiveMovable(r.Context(), p, rec, backup)
			if err != nil {
				writeError(w, r, err)
				return nil, false
			}
			if !movable {
				writeError(w, r, errForbidden)
				return nil, false
			}
		}
		// Reject known-corrupt archives before acquiring the world-volume lock.
		if backup.Corrupt {
			writeError(w, r, newError(http.StatusConflict, "backup_corrupt",
				"this backup did not read back intact and cannot be restored; pick another"))
			return nil, false
		}
	} else {
		backup, err = a.Repo.LatestWorldCopy(r.Context(), rec.Name)
		if errors.Is(err, ErrNotFound) && !errors.Is(err, errOnlyReplacedCopies) && p.IsAdmin() {
			backup, err = a.Repo.LatestBackup(r.Context(), rec.Name)
			if err == nil && backup.CreatedAt.Before(rec.HeldSince) {
				err = ErrNotFound
			}
		}
		if err == nil && !backupAccessible(p, rec, collabRole, backup) {
			err = ErrNotFound
		}
		if err != nil {
			writeError(w, r, noWorldCopyError(err))
			return nil, false
		}
	}
	// A new claimant must not gain access to a previous owner's backup.
	if !backupAccessible(p, rec, collabRole, backup) {
		writeError(w, r, errForbidden)
		return nil, false
	}
	return backup, true
}

// noWorldCopyError tells a server without any backup from one whose remaining backups show an older world.
func noWorldCopyError(err error) error {
	switch {
	case errors.Is(err, errOnlyReplacedCopies):
		return newError(http.StatusConflict, "only_older_backups",
			"the backup this world was restored from is gone; choose one of the server's older backups in the panel")
	case errors.Is(err, ErrNotFound):
		return newError(http.StatusNotFound, "no_backup", "no restorable backup exists for this server")
	}
	return err
}

// archiveMovable lets an archive leave its server only once the ownership it was made under has ended, and only into a server that owner holds.
func (a *API) archiveMovable(ctx context.Context, p *Principal, rec *ServerRecord, backup *BackupRecord) (bool, error) {
	src, err := a.Repo.ServerByName(ctx, backup.ServerName)
	gone := errors.Is(err, ErrNotFound)
	if err != nil && !gone {
		return false, err
	}
	if !gone && src.OwnerID == backup.FormerOwner && !backup.CreatedAt.Before(src.HeldSince) {
		return false, nil
	}
	if p.UserID != "" && backup.FormerOwner == p.UserID && rec.OwnerID == p.UserID {
		return true, nil
	}
	if !p.IsAdmin() {
		return false, nil
	}
	if gone {
		return true, nil
	}
	allowed, _, err := a.checkServerAccess(ctx, p, src.Name, src, ActionManage)
	return allowed, err
}

// checkRestorePreconditions refuses with not_stopped last, so a client that gets it knows the restore can proceed once the server stops.
func (a *API) checkRestorePreconditions(w http.ResponseWriter, r *http.Request, p *Principal, rec *ServerRecord, snapshot bool) (exists, ok bool) {
	info, err := a.Cluster.GetServer(r.Context(), rec.Name)
	if err != nil {
		writeLookupError(w, r, err)
		return false, false
	}
	exists, err = a.Cluster.WorldVolumeExists(r.Context(), rec.Name)
	if err != nil {
		writeError(w, r, err)
		return false, false
	}
	if a.Restorer == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "restore_unavailable", "restore subsystem is not configured"))
		return false, false
	}
	if snapshot && exists && !p.IsAdmin() {
		if err := a.backupStoreAllowance(r.Context(), rec.OwnerID); err != nil {
			writeError(w, r, err)
			return false, false
		}
	}
	// The Job can mount beside a live server on the same node; acquireWorld makes the stopped check atomic.
	if info.Ready || info.DesiredState != string(v1alpha1.DesiredStopped) {
		writeError(w, r, newError(http.StatusConflict, "not_stopped", "stop the server before restoring a backup"))
		return false, false
	}
	return exists, true
}

// handleRestoreBackup defaults to the latest backup and a safety snapshot; clients never supply storage references.
func (a *API) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	rec, collabRole, ok := a.authorizeServer(w, r, ActionManage)
	if !ok {
		return
	}
	name := rec.Name
	if name == naming.SystemLoginServer && !p.IsOwner() {
		writeError(w, r, errLoginOwner)
		return
	}
	*r = *r.WithContext(withAuthorizedServer(r.Context(), rec))

	var body struct {
		BackupID       string `json:"backup_id"`
		SafetySnapshot *bool  `json:"safety_snapshot"`
	}
	if r.ContentLength != 0 {
		if err := requireJSONContentType(r); err != nil {
			writeError(w, r, err)
			return
		}
		if err := decodeJSON(w, r, &body); err != nil {
			writeError(w, r, err)
			return
		}
	}

	backup, ok := a.resolveRestorableBackup(w, r, p, rec, collabRole, body.BackupID)
	if !ok {
		return
	}
	if _, ok := a.recheckAuthorizedServer(w, r, name); !ok {
		return
	}

	snapshotter, snapshot := a.snapshotFirst()
	if body.SafetySnapshot != nil && !*body.SafetySnapshot {
		snapshot = false
	}
	exists, ok := a.checkRestorePreconditions(w, r, p, rec, snapshot)
	if !ok {
		return
	}
	snapshot = snapshot && exists

	// Hold the world-volume lock until restoration finishes to prevent startup on a partially extracted world.
	release, ok := a.acquireWorld(w, r, name, maintenance.KindRestore, "stop the server before restoring a backup")
	if !ok {
		return
	}
	cur, ok := a.recheckAuthorizedServer(w, r, name)
	if !ok {
		release()
		return
	}
	defer release()
	// The new restore replaces the Job of an earlier one, which may not be recorded yet.
	if err := a.RecordRestores(r.Context()); err != nil {
		writeError(w, r, err)
		return
	}
	if !a.holdBackup(w, r, backup.ID) {
		return
	}
	if !exists {
		if err := a.Cluster.EnsureWorldVolume(r.Context(), name); err != nil {
			writeLookupError(w, r, err)
			return
		}
	}

	var err error
	if snapshot {
		err = snapshotter.BackupThenRestore(r.Context(), name, cur.OwnerID, backup.ID, backup.BackupRef, backup.SHA256)
	} else {
		err = a.Restorer.Restore(r.Context(), name, backup.BackupRef, backup.SHA256)
	}
	if err != nil {
		a.writeRestoreError(w, r, backup.BackupRef, err)
		return
	}

	a.auditDetail(r, "backup.restore", name, map[string]any{"backup_id": backup.ID, "safety_snapshot": snapshot})
	writeJSON(w, http.StatusAccepted, map[string]any{
		"name":            name,
		"status":          "restoring",
		"backup_id":       backup.ID,
		"safety_snapshot": snapshot,
	})
}

// restoreHold outlasts a restore together with the safety snapshot in front of it.
const restoreHold = 24 * time.Hour

// holdBackup keeps retention away from a backup that a restore is about to read.
func (a *API) holdBackup(w http.ResponseWriter, r *http.Request, id string) bool {
	err := a.Repo.HoldBackup(r.Context(), id, a.now().Add(restoreHold))
	if errors.Is(err, ErrNotFound) {
		err = errNoBackup
	}
	if err != nil {
		writeError(w, r, err)
		return false
	}
	return true
}

func (a *API) handleBackupNow(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	rec, _, ok := a.authorizeServer(w, r, ActionOperate)
	if !ok {
		return
	}
	name := rec.Name
	if !p.IsAdmin() {
		if err := a.backupAllowance(r.Context(), name, rec.OwnerID); err != nil {
			writeError(w, r, err)
			return
		}
	}

	a.enqueueBackup(w, r, name, auditActor(p), "external")
}

// backupAllowance bounds manual backups by per-server cooldown and the owner's total stored backup size.
func (a *API) backupAllowance(ctx context.Context, name, ownerID string) error {
	if err := a.backupCooldownAllowance(ctx, name); err != nil {
		return err
	}
	return a.backupStoreAllowance(ctx, ownerID)
}

func (a *API) backupCooldownAllowance(ctx context.Context, name string) error {
	cooldown := a.backupCooldown(ctx)
	if cooldown <= 0 {
		return nil
	}
	now := a.now()
	since := now.Add(-cooldown)
	last, err := a.Repo.LastBackupRequest(ctx, name, since)
	if err != nil {
		return err
	}
	if last.IsZero() {
		return nil
	}
	wait := last.Add(cooldown).Sub(now)
	if wait <= 0 {
		return nil
	}
	if failed, err := a.manualBackupFailed(ctx, name, last, since); err != nil || failed {
		return err
	}
	return newError(http.StatusTooManyRequests, "backup_cooldown",
		"a backup of this server was started %s ago; the next one can start in %s",
		now.Sub(last).Round(time.Second), wait.Round(time.Second)).retryAfter(wait)
}

// manualBackupFailed reports whether the manual backup requested at the given time ended without an archive.
func (a *API) manualBackupFailed(ctx context.Context, name string, requested, since time.Time) (bool, error) {
	if a.JobStatus == nil {
		return false, nil
	}
	jobs, err := a.JobStatus.LatestJobs(ctx, name)
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(jobs, func(j AsyncJob) bool {
		return j.Kind == "backup" && !j.Scheduled && !j.Replica && j.ThenRestore == ""
	})
	if i < 0 {
		// Kubernetes removes a finished Job before a long cooldown ends.
		recorded, err := a.Repo.BackupRecordedSince(ctx, name, since.Add(-backupJobSkew))
		return err == nil && !recorded, err
	}
	return JobState(jobs[i].State) == JobStateFailed &&
		jobs[i].StartedAt.After(requested.Add(-backupJobSkew)), nil
}

func (a *API) backupStoreAllowance(ctx context.Context, ownerID string) error {
	limit := a.backupStoreCap(ctx)
	if limit <= 0 {
		return nil
	}
	if ownerID != "" {
		ownerUsed, owners, err := a.Repo.OwnerBackupStoreBytes(ctx, ownerID)
		if err != nil {
			return err
		}
		share := max(limit/int64(max(owners, 1)), 1)
		if ownerUsed >= share {
			return newError(http.StatusInsufficientStorage, "backup_share_full",
				"the server owner's share of the backup store is full; delete one of the owner's older backups or ask an administrator for more space")
		}
	}
	used, err := a.Repo.BackupStoreBytes(ctx)
	if err != nil {
		return err
	}
	if used >= limit {
		return newError(http.StatusInsufficientStorage, "backup_store_full",
			"the backup store is full; ask an administrator to free space")
	}
	return nil
}

// handleInternalBackup uses service-token authorization and attributes auditing to os_user or break-glass.
func (a *API) handleInternalBackup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := naming.ValidateServerName(name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return
	}

	actor := "break-glass"
	if r.ContentLength != 0 {
		var body struct {
			OSUser string `json:"os_user"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			writeError(w, r, err)
			return
		}
		if u := strings.TrimSpace(body.OSUser); u != "" {
			actor = u
		}
	}

	if _, err := a.Repo.ServerByName(r.Context(), name); err != nil {
		writeLookupError(w, r, err)
		return
	}

	a.enqueueBackup(w, r, name, actor, internalSource(r))
}

func (a *API) auditBackupCreate(r *http.Request, actor, source, name string, payload []byte) {
	e := AuditEntry{Actor: actor, Source: source, Action: "backup.create", ServerName: name, Payload: payload}
	if p := principalFromContext(r.Context()); p != nil {
		e.ActorUserID = p.UserID
	}
	a.auditEntry(r, e)
}

func (a *API) enqueueLiveBackup(w http.ResponseWriter, r *http.Request, info *ServerInfo, name, actor, source string) {
	// Use live backup only for running servers; transitional states cannot provide a consistent world.
	if !info.Ready || info.DesiredState != string(v1alpha1.DesiredRunning) || a.Backuper == nil {
		writeError(w, r, newError(http.StatusConflict, "not_stopped",
			"the server is starting or stopping; back it up once it is running or stopped"))
		return
	}
	if err := a.startLiveBackup(r.Context(), name, ""); err != nil {
		if errors.Is(err, ErrNotRunning) {
			err = newError(http.StatusConflict, "not_stopped", "the server is starting or stopping; back it up once it is running or stopped")
		}
		writeLookupError(w, r, maintenanceError(err, "stop the server before backing up its world"))
		return
	}
	a.auditBackupCreate(r, actor, source, name, []byte(`{"live":true}`))
	writeJSON(w, http.StatusAccepted, map[string]any{"name": name, "status": "backing_up"})
}

// enqueueBackup shares volume gating and asynchronous handoff between user and internal backup routes.
func (a *API) enqueueBackup(w http.ResponseWriter, r *http.Request, name, actor, source string) {
	info, err := a.Cluster.GetServer(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	if info.hibernated() && info.Phase != string(v1alpha1.PhaseHibernated) {
		writeError(w, r, newError(http.StatusConflict, "not_stopped",
			"the server is hibernating or waking; back it up once it is hibernated or running"))
		return
	}
	if !info.hibernated() && (info.Ready || info.DesiredState != string(v1alpha1.DesiredStopped)) {
		a.enqueueLiveBackup(w, r, info, name, actor, source)
		return
	}

	exists, err := a.Cluster.WorldVolumeExists(r.Context(), name)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !exists {
		writeError(w, r, errNoWorldVolume())
		return
	}
	if a.Backuper == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "backup_unavailable", "backup subsystem is not configured"))
		return
	}

	// Hold the world-volume lock to prevent startup during archival.
	release, ok := a.acquireWorld(w, r, name, maintenance.KindBackup, "stop the server before backing up its world")
	if !ok {
		return
	}
	defer release()

	owner, err := a.lockedWorldOwner(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	if err := a.Backuper.Backup(r.Context(), name, owner); err != nil {
		writeLookupError(w, r, err)
		return
	}
	a.auditBackupCreate(r, actor, source, name, nil)
	writeJSON(w, http.StatusAccepted, map[string]any{"name": name, "status": "backing_up"})
}

// handleInternalRestore creates the PVC and restores without a safety snapshot on a rebuilt host; the server must be stopped, unless its world was restored there already.
func (a *API) handleInternalRestore(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := naming.ValidateServerName(name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return
	}
	if _, err := a.Repo.ServerByName(r.Context(), name); err != nil {
		writeLookupError(w, r, err)
		return
	}
	if err := a.RecordRestores(r.Context()); err != nil {
		writeError(w, r, err)
		return
	}
	restored, err := a.Repo.RestoredSinceRebuild(r.Context(), name)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if restored != "" {
		writeJSON(w, http.StatusOK, map[string]any{"name": name, "backup_id": restored})
		return
	}
	if err := a.refuseUsedWorld(r, name); err != nil {
		writeError(w, r, err)
		return
	}
	backup, err := a.Repo.WorldCopyForRebuild(r.Context(), name)
	if err != nil {
		writeError(w, r, noWorldCopyError(err))
		return
	}
	info, err := a.Cluster.GetServer(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	if info.Ready || info.DesiredState != string(v1alpha1.DesiredStopped) {
		writeError(w, r, newError(http.StatusConflict, "not_stopped", "stop the server before restoring a backup"))
		return
	}
	if a.Restorer == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "restore_unavailable", "restore subsystem is not configured"))
		return
	}
	if err := a.Cluster.EnsureWorldVolume(r.Context(), name); err != nil {
		writeLookupError(w, r, err)
		return
	}
	release, ok := a.acquireWorld(w, r, name, maintenance.KindRestore, "stop the server before restoring a backup")
	if !ok {
		return
	}
	defer release()
	if !a.holdBackup(w, r, backup.ID) {
		return
	}
	if err := a.Restorer.Restore(r.Context(), name, backup.BackupRef, backup.SHA256); err != nil {
		a.writeRestoreError(w, r, backup.BackupRef, err)
		return
	}
	payload := auditPayload(map[string]any{"backup_id": backup.ID, "rebuild": true})
	a.auditEntry(r, AuditEntry{Actor: rebuildActor, Source: internalSource(r), Action: "backup.restore", ServerName: name, Payload: payload})
	writeJSON(w, http.StatusAccepted, map[string]any{"name": name, "backup_id": backup.ID})
}

// refuseUsedWorld protects what players and owners did on a server after an earlier run of the rebuild brought it back.
func (a *API) refuseUsedWorld(r *http.Request, name string) error {
	since := r.URL.Query().Get("unless_used_since")
	if since == "" {
		return nil
	}
	at, err := time.Parse(time.RFC3339, since)
	if err != nil {
		return newError(http.StatusBadRequest, "bad_request", "unless_used_since must be an RFC 3339 time")
	}
	used, err := a.Repo.UsedSince(r.Context(), name, at)
	if err != nil {
		return err
	}
	if used {
		return newError(http.StatusConflict, "world_in_use", "the server was played, changed or handed over since %s", since)
	}
	return nil
}
