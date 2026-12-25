package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

func (p *PGRepo) AllBackups(ctx context.Context, opts BackupListOpts) ([]BackupView, int, error) {
	return p.pageBackups(ctx, ``, opts)
}

func (p *PGRepo) BackupsForAdmin(ctx context.Context, adminUserID string, opts BackupListOpts) ([]BackupView, int, error) {
	return p.pageBackups(ctx, ` AND (former_owner = $2 OR NOT EXISTS (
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
		)
	)`, opts, userID)
}

// pageBackups pages present backups under scope, whose parameters follow $1; id breaks created_at ties.
func (p *PGRepo) pageBackups(ctx context.Context, scope string, opts BackupListOpts, scopeArgs ...any) ([]BackupView, int, error) {
	match := ` FROM world_backups WHERE status = 'present' AND ($1::text = '' OR server_name = $1::text)` + scope
	if opts.Detached {
		match += ` AND NOT EXISTS (SELECT 1 FROM servers s WHERE s.name = world_backups.server_name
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

func (p *PGRepo) LatestBackup(ctx context.Context, serverName string) (*BackupRecord, error) {
	const q = `SELECT id, server_name, COALESCE(former_owner, ''), backup_ref, COALESCE(size_bytes, 0),
		COALESCE(sha256, ''), created_at
		FROM world_backups WHERE server_name = $1 AND status = 'present' AND corrupt_at IS NULL
		ORDER BY created_at DESC LIMIT 1`
	var b BackupRecord
	switch err := p.db.QueryRowContext(ctx, q, serverName).Scan(
		&b.ID, &b.ServerName, &b.FormerOwner, &b.BackupRef, &b.SizeBytes, &b.SHA256, &b.CreatedAt); {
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
	const q = `SELECT b.id, b.server_name, COALESCE(b.former_owner, ''), b.backup_ref, COALESCE(b.size_bytes, 0),
		COALESCE(b.sha256, ''), b.created_at, b.reason
		FROM servers s JOIN world_backups b
		  ON (b.server_name = s.name AND b.former_owner IS NOT DISTINCT FROM s.owner_id)
		    OR (b.id = s.restored_backup_id AND s.restored_at >= COALESCE(s.claimed_at, '-infinity'))
		WHERE s.name = $1 AND s.deleted_at IS NULL AND b.status = 'present' AND b.corrupt_at IS NULL
		  AND (s.restored_at IS NULL OR b.id = s.restored_backup_id OR b.created_at >= s.restored_at)
		ORDER BY COALESCE(b.id = s.restored_backup_id, false), b.created_at DESC LIMIT 1`
	var b BackupRecord
	switch err := p.db.QueryRowContext(ctx, q, serverName).Scan(
		&b.ID, &b.ServerName, &b.FormerOwner, &b.BackupRef, &b.SizeBytes, &b.SHA256, &b.CreatedAt, &b.Reason); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	return &b, nil
}

func (p *PGRepo) WorldChangedAt(ctx context.Context, serverName string) (time.Time, error) {
	var at sql.NullTime
	err := p.db.QueryRowContext(ctx,
		`SELECT max(t.at) FROM servers s
		 CROSS JOIN LATERAL (SELECT s.last_active_at AS at
		   UNION ALL SELECT w.changed_at FROM world_changes w WHERE w.server_name = s.name) t
		 WHERE s.name = $1 AND s.deleted_at IS NULL AND t.at > COALESCE(s.claimed_at, s.created_at)`, serverName).Scan(&at)
	return at.Time, err
}

func (p *PGRepo) RecordRestore(ctx context.Context, serverName, backupRef string, at time.Time) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE servers s SET restored_backup_id = b.id, restored_at = $3 FROM world_backups b
		 WHERE s.name = $1 AND s.deleted_at IS NULL AND b.backup_ref = $2
		   AND $3 > COALESCE(s.restored_at, s.claimed_at, s.created_at)`,
		serverName, backupRef, at)
	return err
}

func (p *PGRepo) BackupByID(ctx context.Context, id string) (*BackupRecord, error) {
	const q = `SELECT id, server_name, COALESCE(former_owner, ''), backup_ref, COALESCE(size_bytes, 0),
		corrupt_at IS NOT NULL, COALESCE(sha256, ''), created_at
		FROM world_backups WHERE id = $1 AND status = 'present'`
	var b BackupRecord
	switch err := p.db.QueryRowContext(ctx, q, id).Scan(
		&b.ID, &b.ServerName, &b.FormerOwner, &b.BackupRef, &b.SizeBytes, &b.Corrupt, &b.SHA256, &b.CreatedAt); {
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

func (p *PGRepo) ExtendBackupRetention(ctx context.Context, byReason map[string]time.Duration) error {
	for reason, keep := range byReason {
		if _, err := p.db.ExecContext(ctx,
			`UPDATE world_backups SET expires_at = created_at + make_interval(secs => $2)
			 WHERE status = 'present' AND reason = $1 AND expires_at < created_at + make_interval(secs => $2)`,
			reason, keep.Seconds()); err != nil {
			return err
		}
	}
	return nil
}

func (p *PGRepo) LastBackupRequest(ctx context.Context, serverName string, since time.Time) (time.Time, error) {
	var at sql.NullTime
	err := p.db.QueryRowContext(ctx,
		`SELECT max(created_at) FROM audit_logs
		 WHERE created_at >= $2 AND action IN ('backup.create', 'backup.restore') AND server_name = $1`,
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
		 WHERE server_name = $1 AND reason IN ('manual', 'pre_restore') AND created_at >= $2)`,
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
		`SELECT s.name, COALESCE(s.owner_id, '') FROM servers s
		 LEFT JOIN LATERAL (
		   SELECT max(b.created_at) AS at FROM world_backups b
		   WHERE b.server_name = s.name AND b.reason = 'scheduled' AND b.status = 'present'
		     AND b.corrupt_at IS NULL AND b.former_owner IS NOT DISTINCT FROM s.owner_id
		     AND b.created_at >= COALESCE(s.claimed_at, '-infinity')
		 ) pt ON true
		 WHERE s.deleted_at IS NULL AND (s.owner_id IS NOT NULL OR $2)
		   AND s.retire_requested_at IS NULL
		   AND s.last_active_at > COALESCE(s.claimed_at, s.created_at)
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
		if err := rows.Scan(&c.Name, &c.OwnerID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
