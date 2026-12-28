package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"felis.lolicon.best/internal/naming"
)

func (p *PGRepo) AllBackups(ctx context.Context, opts BackupListOpts) ([]BackupView, int, error) {
	return p.pageBackups(ctx, ``, opts)
}

func (p *PGRepo) BackupsForAdmin(ctx context.Context, adminUserID string, opts BackupListOpts) ([]BackupView, int, error) {
	return p.pageBackups(ctx, ` AND (former_owner = $2 OR NOT guarded AND NOT EXISTS (
		SELECT 1 FROM servers s
		WHERE s.name = world_backups.server_name AND s.deleted_at IS NULL AND s.protected = true
		  AND COALESCE(s.owner_id, '') <> $2
		  AND NOT EXISTS (
		    SELECT 1 FROM server_collaborators sc WHERE sc.server_name = s.name AND sc.user_id = $2
		  )
	))`, opts, adminUserID)
}

func (p *PGRepo) BackupsForUser(ctx context.Context, userID string, opts BackupListOpts) ([]BackupView, int, error) {
	return p.pageBackups(ctx, ` AND (
		former_owner = $2
		OR EXISTS (
			SELECT 1 FROM server_collaborators sc
			JOIN servers s ON s.name = sc.server_name
			WHERE sc.server_name = world_backups.server_name AND sc.user_id = $2 AND s.deleted_at IS NULL
			  AND COALESCE(world_backups.former_owner, '') = COALESCE(s.owner_id, '')
			  AND world_backups.created_at >= COALESCE(s.claimed_at, s.created_at)
		)
	)`, opts, userID)
}

// pageBackups pages present backups under scope, whose parameters follow $1; id breaks created_at ties.
func (p *PGRepo) pageBackups(ctx context.Context, scope string, opts BackupListOpts, scopeArgs ...any) ([]BackupView, int, error) {
	match := ` FROM world_backups WHERE status = 'present' AND ($1::text = '' OR server_name = $1::text)` + scope
	if opts.Detached {
		// Login and lobby have no servers row, and their backups are listed on their own pages.
		match += ` AND server_name NOT IN ('` + naming.SystemLoginServer + `', '` + naming.SystemLobbyServer + `')
			AND NOT EXISTS (SELECT 1 FROM servers s WHERE s.name = world_backups.server_name
			AND s.deleted_at IS NULL AND COALESCE(s.owner_id, '') = COALESCE(world_backups.former_owner, '')
			AND world_backups.created_at >= COALESCE(s.claimed_at, s.created_at))`
	}
	args := append([]any{opts.Server}, scopeArgs...)
	var total int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*)`+match, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	n := len(args)
	rows, err := p.db.QueryContext(ctx, fmt.Sprintf(`SELECT id, server_name, COALESCE(former_owner, ''),
		COALESCE((SELECT u.username FROM users u WHERE u.id = world_backups.former_owner), ''), COALESCE(size_bytes, 0),
		reason, status, created_at, expires_at, corrupt_at IS NOT NULL, verified_at, skipped_entries, software%s
		ORDER BY created_at DESC, id DESC LIMIT $%d OFFSET $%d`, match, n+1, n+2), append(args, opts.Limit, opts.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	out, err := scanBackupViews(rows)
	return out, total, err
}

// scanBackupViews leaves backup_ref unselected: it never leaves the server.
func scanBackupViews(rows *sql.Rows) ([]BackupView, error) {
	defer rows.Close()
	var out []BackupView
	for rows.Next() {
		var v BackupView
		var verified sql.NullTime
		var software []byte
		if err := rows.Scan(&v.ID, &v.ServerName, &v.FormerOwner, &v.FormerOwnerName, &v.SizeBytes,
			&v.Reason, &v.Status, &v.CreatedAt, &v.ExpiresAt, &v.Corrupt, &verified, &v.SkippedEntries, &software); err != nil {
			return nil, err
		}
		if len(software) > 0 {
			v.Software = software
		}
		if verified.Valid {
			v.VerifiedAt = &verified.Time
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// newestFirst sorts world_backups b by the state they hold; a date after now comes from a wrong clock and ranks last.
const newestFirst = `b.created_at > now(), b.created_at DESC, b.seq DESC`

func (p *PGRepo) LatestBackup(ctx context.Context, serverName string) (*BackupRecord, error) {
	const q = `SELECT b.id, b.server_name, COALESCE(b.former_owner, ''), b.backup_ref, COALESCE(b.size_bytes, 0),
		COALESCE(b.sha256, ''), b.created_at, b.guarded
		FROM world_backups b WHERE b.server_name = $1 AND b.status = 'present' AND b.corrupt_at IS NULL
		ORDER BY ` + newestFirst + ` LIMIT 1`
	var b BackupRecord
	switch err := p.db.QueryRowContext(ctx, q, serverName).Scan(
		&b.ID, &b.ServerName, &b.FormerOwner, &b.BackupRef, &b.SizeBytes, &b.SHA256, &b.CreatedAt, &b.Guarded); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	return &b, nil
}

func (p *PGRepo) HoldBackup(ctx context.Context, id string, until time.Time) error {
	res, err := p.db.ExecContext(ctx,
		`UPDATE world_backups SET held_until = GREATEST(held_until, $2) WHERE id = $1 AND status = 'present'`, id, until)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *PGRepo) LatestWorldCopy(ctx context.Context, serverName string) (*BackupRecord, error) {
	return latestWorldCopy(ctx, p.db, serverName, "")
}

func (p *PGRepo) WorldCopyForRebuild(ctx context.Context, serverName string) (*BackupRecord, error) {
	return latestWorldCopy(ctx, p.db, serverName, ` AND b.seq <= COALESCE((SELECT p.value::bigint FROM platform_settings p
		WHERE p.key = 'host_rebuilt' AND jsonb_typeof(p.value) = 'number'), b.seq)`)
}

// errOnlyReplacedCopies means that the backup a world was restored from is gone and the remaining ones show the world it replaced.
var errOnlyReplacedCopies = fmt.Errorf("only backups of the replaced world are left: %w", ErrNotFound)

// latestWorldCopy considers only the backups b that meet the SQL condition among, which starts with AND.
func latestWorldCopy(ctx context.Context, q rowQuerier, serverName, among string) (*BackupRecord, error) {
	// A live backup is recorded minutes after the state it holds, so its seq alone does not place it behind a restore.
	newest := `SELECT b.id, b.server_name, COALESCE(b.former_owner, ''), b.backup_ref, COALESCE(b.size_bytes, 0),
		COALESCE(b.sha256, ''), b.created_at, b.reason, b.guarded
		FROM servers s JOIN world_backups b
		  ON (b.server_name = s.name AND b.former_owner IS NOT DISTINCT FROM s.owner_id AND b.seq > s.world_seq
		      AND (s.restored_at IS NULL OR s.restored_at > now() OR b.created_at >= s.restored_at))
		    OR (b.id = s.restored_backup_id AND (s.claimed_at > now() OR s.restored_at >= COALESCE(s.claimed_at, '-infinity')))
		WHERE s.name = $1 AND s.deleted_at IS NULL AND b.status = 'present' AND b.corrupt_at IS NULL` + among + `
		ORDER BY COALESCE(b.id = s.restored_backup_id, false), ` + newestFirst + ` LIMIT 1`
	var b BackupRecord
	err := q.QueryRowContext(ctx, newest, serverName).Scan(
		&b.ID, &b.ServerName, &b.FormerOwner, &b.BackupRef, &b.SizeBytes, &b.SHA256, &b.CreatedAt, &b.Reason, &b.Guarded)
	if err == nil {
		return &b, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	replacedLeft := `SELECT EXISTS (SELECT 1 FROM servers s JOIN world_backups b
		  ON b.server_name = s.name AND b.former_owner IS NOT DISTINCT FROM s.owner_id
		    AND b.created_at >= COALESCE(s.claimed_at, s.created_at)
		WHERE s.name = $1 AND s.deleted_at IS NULL AND s.restored_backup_id IS NOT NULL
		  AND b.status = 'present' AND b.corrupt_at IS NULL` + among + `)`
	var left bool
	if err := q.QueryRowContext(ctx, replacedLeft, serverName).Scan(&left); err != nil {
		return nil, err
	}
	if left {
		return nil, errOnlyReplacedCopies
	}
	return nil, ErrNotFound
}

// newestSeq is the newest backup recorded for server s.
const newestSeq = `COALESCE((SELECT max(n.seq) FROM world_backups n WHERE n.server_name = s.name), 0)`

// carryWorldTx hands the newest copy of the world to the server's next owner, unless an unowned world was archived and emptied since.
func carryWorldTx(ctx context.Context, tx *sql.Tx, serverName string) error {
	var copyID string
	switch b, err := latestWorldCopy(ctx, tx, serverName, ""); {
	case err == nil:
		copyID = b.ID
	case !errors.Is(err, ErrNotFound):
		return err
	}
	_, err := tx.ExecContext(ctx,
		`UPDATE servers s SET world_seq = `+newestSeq+`, restored_at = now(), restored_backup_id = (
		   SELECT b.id FROM world_backups b
		   WHERE b.id = $2 AND (s.owner_id IS NOT NULL OR s.restored_backup_id = b.id OR NOT EXISTS (
		     SELECT 1 FROM world_backups w
		     WHERE w.server_name = s.name AND w.reason IN ('inactive_15d', 'released') AND w.seq >= b.seq)))
		 WHERE s.name = $1`, serverName, copyID)
	return err
}

func (p *PGRepo) WorldChangedAt(ctx context.Context, serverName string) (time.Time, error) {
	var at sql.NullTime
	err := p.db.QueryRowContext(ctx,
		`SELECT max(t.at) FROM servers s
		 CROSS JOIN LATERAL (SELECT s.last_active_at AS at
		   UNION ALL SELECT w.changed_at FROM world_changes w WHERE w.server_name = s.name) t
		 WHERE s.name = $1 AND s.deleted_at IS NULL AND (t.at > COALESCE(s.claimed_at, s.created_at)
		   OR COALESCE(s.claimed_at, s.created_at) > now()
		   OR (s.restored_backup_id IS NOT NULL AND s.restored_at = s.claimed_at))`, serverName).Scan(&at)
	return at.Time, err
}

// replacedSeq is the newest backup of server s whose world the restore at $3 replaced; a backup dated in the future counts as one because a clock was wrong.
const replacedSeq = `COALESCE((SELECT max(n.seq) FROM world_backups n
	WHERE n.server_name = s.name AND (n.created_at < $3 OR n.created_at > now())), 0)`

// RecordRestore also accepts a restore that ended by now when the stored date lies in the future because a clock was wrong.
func (p *PGRepo) RecordRestore(ctx context.Context, serverName, backupRef string, at time.Time) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE servers s SET restored_backup_id = b.id, restored_at = $3, world_seq = `+replacedSeq+` FROM world_backups b
		 WHERE s.name = $1 AND s.deleted_at IS NULL AND b.backup_ref = $2
		   AND ($3 > COALESCE(s.restored_at, s.claimed_at, s.created_at)
		     OR ($3 <= now() AND COALESCE(s.restored_at, s.claimed_at, s.created_at) > now()))
		   AND NOT EXISTS (SELECT 1 FROM platform_settings p WHERE p.key = 'host_rebuilt' AND p.updated_at BETWEEN $3 AND now())`,
		serverName, backupRef, at)
	return err
}

func (p *PGRepo) RestoredSinceRebuild(ctx context.Context, serverName string) (string, error) {
	// A change of owner sets both dates without touching the world.
	const q = `SELECT s.restored_backup_id FROM servers s JOIN platform_settings p ON p.key = 'host_rebuilt'
		WHERE s.name = $1 AND s.deleted_at IS NULL AND s.restored_backup_id IS NOT NULL
		  AND s.restored_at BETWEEN p.updated_at AND now() AND s.restored_at IS DISTINCT FROM s.claimed_at`
	var id string
	err := p.db.QueryRowContext(ctx, q, serverName).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// rebuildActor is the audit actor of the restores that a rebuild makes.
const rebuildActor = "restore-host"

func (p *PGRepo) UsedSince(ctx context.Context, serverName string, since time.Time) (bool, error) {
	// A claim, an assignment and a release move last_active_at too.
	const q = `SELECT EXISTS (SELECT 1 FROM servers s WHERE s.name = $1 AND s.deleted_at IS NULL AND s.last_active_at > $2)
		OR EXISTS (SELECT 1 FROM world_changes w JOIN audit_logs a ON a.id = w.change_id
		  WHERE w.server_name = $1 AND w.changed_at > $2 AND a.actor <> $3)`
	var used bool
	err := p.db.QueryRowContext(ctx, q, serverName, since, rebuildActor).Scan(&used)
	return used, err
}

func (p *PGRepo) BackupByID(ctx context.Context, id string) (*BackupRecord, error) {
	const q = `SELECT id, server_name, COALESCE(former_owner, ''), backup_ref, COALESCE(size_bytes, 0),
		corrupt_at IS NOT NULL, COALESCE(sha256, ''), created_at, guarded
		FROM world_backups WHERE id = $1 AND status = 'present'`
	var b BackupRecord
	switch err := p.db.QueryRowContext(ctx, q, id).Scan(
		&b.ID, &b.ServerName, &b.FormerOwner, &b.BackupRef, &b.SizeBytes, &b.Corrupt, &b.SHA256, &b.CreatedAt, &b.Guarded); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	return &b, nil
}

func (p *PGRepo) ExpireBackup(ctx context.Context, id string, at time.Time) error {
	res, err := p.db.ExecContext(ctx,
		`UPDATE world_backups SET status = 'expired', expires_at = LEAST(expires_at, $2)
		 WHERE id = $1 AND status = 'present'`, id, at)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *PGRepo) LastBackupRequest(ctx context.Context, serverName string, since time.Time) (time.Time, error) {
	var at sql.NullTime
	err := p.db.QueryRowContext(ctx,
		`SELECT max(created_at) FROM audit_logs
		 WHERE created_at BETWEEN $2 AND now() AND action = 'backup.create' AND server_name = $1`,
		serverName, since).Scan(&at)
	if err != nil {
		return time.Time{}, err
	}
	return at.Time, nil
}

func (p *PGRepo) BackupRecordedSince(ctx context.Context, serverName string, since time.Time) (bool, error) {
	var recorded bool
	err := p.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM world_backups
		 WHERE server_name = $1 AND reason = 'manual' AND created_at >= $2)`,
		serverName, since).Scan(&recorded)
	return recorded, err
}

func (p *PGRepo) BackupStoreBytes(ctx context.Context) (int64, error) {
	var n int64
	err := p.db.QueryRowContext(ctx,
		`SELECT COALESCE(sum(size_bytes), 0) FROM world_backups WHERE status = 'present'`).Scan(&n)
	return n, err
}

func (p *PGRepo) OwnerBackupStoreBytes(ctx context.Context, ownerID string) (int64, int, error) {
	var used int64
	var owners int
	err := p.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(size_bytes) FILTER (WHERE owner_id = $1), 0), COUNT(DISTINCT owner_id)
		 FROM (
		   SELECT former_owner AS owner_id, size_bytes FROM world_backups WHERE status = 'present' AND former_owner IS NOT NULL AND former_owner <> ''
		   UNION ALL
		   SELECT owner_id, 0::bigint FROM servers WHERE deleted_at IS NULL AND owner_id IS NOT NULL AND owner_id <> ''
		 ) t`, ownerID).Scan(&used, &owners)
	return used, owners, err
}

func (p *PGRepo) ScheduledBackupCandidates(ctx context.Context, before time.Time, unowned bool) ([]ScheduledCandidate, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT s.name, pt.stored FROM servers s
		 CROSS JOIN LATERAL (
		   SELECT CASE WHEN t.at <= now() THEN t.at ELSE '-infinity' END AS since
		   FROM (SELECT COALESCE(s.claimed_at, s.created_at) AS at) t
		 ) held
		 CROSS JOIN LATERAL (
		   SELECT count(*) AS stored, (array_agg(b.created_at ORDER BY b.seq DESC) FILTER (
		     WHERE b.corrupt_at IS NULL AND b.created_at BETWEEN held.since AND now()))[1] AS at
		   FROM world_backups b
		   WHERE b.server_name = s.name AND b.reason = 'scheduled' AND b.status = 'present'
		     AND b.former_owner IS NOT DISTINCT FROM s.owner_id
		 ) pt
		 WHERE s.deleted_at IS NULL AND (s.owner_id IS NOT NULL OR s.protected OR $2)
		   AND s.retire_requested_at IS NULL
		   AND s.last_active_at > held.since
		   AND s.last_active_at > COALESCE(pt.at, '-infinity')
		   AND COALESCE(pt.at, '-infinity') < $1
		 ORDER BY pt.at NULLS FIRST, s.name`, before, unowned)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScheduledCandidate
	for rows.Next() {
		var c ScheduledCandidate
		if err := rows.Scan(&c.Name, &c.Stored); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
