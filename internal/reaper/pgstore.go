package reaper

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type PGStore struct {
	db *sql.DB
}

func NewPGStore(db *sql.DB) *PGStore { return &PGStore{db: db} }

const activeServers = `SELECT name, owner_id, protected, last_active_at, warned_3d_at, warned_1d_at, idle_notice_at, retire_requested_at, retire_delete,
	  COALESCE(removal_started_at > GREATEST(last_active_at, claimed_at, retire_requested_at), false)
	FROM servers WHERE deleted_at IS NULL`

func (s *PGStore) ListActiveServers(ctx context.Context) ([]Candidate, error) {
	return s.queryCandidates(ctx, activeServers+` ORDER BY name`)
}

func (s *PGStore) ActiveServer(ctx context.Context, name string) (Candidate, bool, error) {
	found, err := s.queryCandidates(ctx, activeServers+` AND name = $1`, name)
	if err != nil || len(found) == 0 {
		return Candidate{}, false, err
	}
	return found[0], true, nil
}

// StartRemoval dates the removal after the server's own dates, which a wrong clock may have put in the future.
func (s *PGStore) StartRemoval(ctx context.Context, c Candidate) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE servers SET removal_started_at =
		   GREATEST(now(), GREATEST(last_active_at, claimed_at, retire_requested_at) + interval '1 microsecond')
		 WHERE name = $1 AND deleted_at IS NULL AND COALESCE(owner_id, '') = $2 AND last_active_at = $3
		   AND retire_requested_at IS NOT DISTINCT FROM $4 AND retire_delete = $5 AND protected = $6`,
		c.Name, c.OwnerID, c.LastActiveAt, sql.NullTime{Time: c.RetireRequestedAt, Valid: c.retiring()}, c.RetireDelete, c.Protected)
	if err != nil {
		return fmt.Errorf("mark the removal: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("mark the removal: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: its owner, activity or request changed during this run", ErrNotQuiet)
	}
	return nil
}

func (s *PGStore) queryCandidates(ctx context.Context, q string, args ...any) ([]Candidate, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var (
			c      Candidate
			owner  sql.NullString
			w3, w1 sql.NullTime
			notice sql.NullTime
			retire sql.NullTime
		)
		if err := rows.Scan(&c.Name, &owner, &c.Protected, &c.LastActiveAt, &w3, &w1, &notice, &retire, &c.RetireDelete, &c.RemovalStarted); err != nil {
			return nil, err
		}
		c.OwnerID = owner.String
		c.Warned3dAt, c.Warned1dAt = w3.Time, w1.Time
		c.IdleNoticeAt, c.RetireRequestedAt = notice.Time, retire.Time
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *PGStore) WorldMark(ctx context.Context, server string) (string, error) {
	var mark string
	err := s.db.QueryRowContext(ctx, `SELECT ROW(s.owner_id, s.claimed_at, s.last_active_at, s.restored_at, s.retire_requested_at,
		  (SELECT w.change_id FROM world_changes w WHERE w.server_name = s.name))::text
		FROM servers s WHERE s.name = $1 AND s.deleted_at IS NULL`, server).Scan(&mark)
	return mark, err
}

func (s *PGStore) FreshBackup(ctx context.Context, server, mark string) (Fresh, bool, error) {
	// Audit rows live at least 30 days, so an older archive may have lost the row of a later change.
	const q = `SELECT b.id, b.backup_ref, COALESCE(b.sha256, ''), b.offsite_at IS NOT NULL FROM world_backups b
		WHERE b.server_name = $1 AND b.status = 'present' AND b.reason IN ('inactive_15d', 'released')
		  AND b.corrupt_at IS NULL AND b.world_mark = $2
		  AND b.created_at > now() - interval '29 days' AND b.created_at <= now()
		ORDER BY b.offsite_at IS NOT NULL DESC, b.created_at DESC LIMIT 1`
	var f Fresh
	switch err := s.db.QueryRowContext(ctx, q, server, mark).Scan(&f.ID, &f.Ref, &f.SHA256, &f.Offsite); {
	case err == sql.ErrNoRows:
		return Fresh{}, false, nil
	case err != nil:
		return Fresh{}, false, err
	}
	return f, true, nil
}

func (s *PGStore) BackupSince(ctx context.Context, server string, since time.Time) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM world_backups
		WHERE server_name = $1 AND status = 'present' AND corrupt_at IS NULL
		  AND created_at >= $2 AND created_at <= now())`, server, since).Scan(&found)
	return found, err
}

// InsertBackup follows an account migration that was redeemed while the backup ran, and counts the retention from the last reaper run while the clock is behind it.
func (s *PGStore) InsertBackup(ctx context.Context, rec BackupRecord) error {
	const q = `INSERT INTO world_backups
		(id, server_name, former_owner, backup_ref, size_bytes, reason, status, created_at, expires_at, sha256, skipped_entries, software, world_mark, guarded)
		VALUES ($1, $2, COALESCE((SELECT m.target_user_id FROM account_migrations m
			WHERE m.source_user_id = $3 AND m.state = 'redeemed' AND m.redeemed_at > now() - interval '1 day'
			ORDER BY m.redeemed_at DESC LIMIT 1), NULLIF($3, '')), $4, $5, $6, 'present', COALESCE($11, now()),
			GREATEST($7::timestamptz, $7::timestamptz + ((SELECT last_run_at FROM reaper_state) - now())),
			NULLIF($8, ''), $9, $10::jsonb, NULLIF($12, ''),
			EXISTS (SELECT 1 FROM servers s WHERE s.name = $2 AND s.deleted_at IS NOT NULL AND s.protected)) ON CONFLICT (id) DO NOTHING`
	var software sql.NullString
	if rec.Software != nil {
		b, err := json.Marshal(rec.Software)
		if err != nil {
			return err
		}
		software = sql.NullString{String: string(b), Valid: true}
	}
	_, err := s.db.ExecContext(ctx, q,
		rec.ID, rec.ServerName, rec.FormerOwner, rec.BackupRef, rec.SizeBytes, rec.Reason, rec.ExpiresAt,
		rec.SHA256, rec.SkippedEntries, software, sql.NullTime{Time: rec.TakenAt, Valid: !rec.TakenAt.IsZero()}, rec.WorldMark)
	return err
}

// ReleaseWorld preserves resource sizes, clears the former owner's tags, collaborators and wake grants, and completes release requests while retaining pending deletions.
func (s *PGStore) ReleaseWorld(ctx context.Context, name string, at time.Time, clearPorts func(string) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var owner string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(owner_id, '') FROM servers WHERE name = $1 AND deleted_at IS NULL FOR UPDATE`, name).Scan(&owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if err := clearPorts(owner); err != nil {
		return err
	}
	// The date in restored_at keeps RecordRestore from recording a restore that the former owner made.
	const q = `WITH released AS (
		UPDATE servers
		SET owner_id = NULL, last_active_at = $2, warned_3d_at = NULL, warned_1d_at = NULL, idle_notice_at = NULL,
		    restored_backup_id = NULL, restored_at = now(), tags = '{}',
		    retire_requested_at = CASE WHEN retire_delete THEN retire_requested_at END,
		    removal_started_at = CASE WHEN retire_delete THEN removal_started_at END
		WHERE name = $1 AND deleted_at IS NULL RETURNING name),
	collaborators AS (DELETE FROM server_collaborators WHERE server_name IN (SELECT name FROM released))
		DELETE FROM server_allowlist WHERE server_name IN (SELECT name FROM released)`
	if _, err := tx.ExecContext(ctx, q, name, at); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE server_schedules
		 SET enabled = false, next_run_at = NULL, warned_for = NULL,
		     run_state = '', run_step = 0, run_resume = false, run_step_at = NULL,
		     last_result = 'skipped',
		     last_detail = 'the server has a new owner since this schedule was saved; save it again to use it',
		     updated_at = $2
		 WHERE server_name = $1 AND (enabled OR run_state <> '')`, name, at); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PGStore) DeleteServerRow(ctx context.Context, name string, at time.Time) error {
	deleted, err := s.softDelete(ctx, name, at, `retire_requested_at IS NOT NULL`)
	if err != nil {
		return err
	}
	if !deleted {
		return fmt.Errorf("%w: its request was cancelled", ErrNotQuiet)
	}
	return nil
}

// DropUnmade leaves out rows that were joined, claimed later or asked to go, and those of a creation that may still be running.
func (s *PGStore) DropUnmade(ctx context.Context, name string, at time.Time) (bool, error) {
	return s.softDelete(ctx, name, at, `retire_requested_at IS NULL
		AND created_at BETWEEN now() - interval '1 day' AND now() - interval '10 minutes'
		AND last_active_at <= created_at AND COALESCE(claimed_at, created_at) < created_at + interval '1 minute'`)
}

func (s *PGStore) softDelete(ctx context.Context, name string, at time.Time, condition string) (bool, error) {
	q := `WITH gone AS (
		UPDATE servers
		SET deleted_at = $2, owner_id = NULL, retire_requested_at = NULL, retire_delete = false, removal_started_at = NULL,
		    warned_3d_at = NULL, warned_1d_at = NULL, idle_notice_at = NULL
		WHERE name = $1 AND deleted_at IS NULL AND ` + condition + ` RETURNING name),
	aliases AS (DELETE FROM server_aliases WHERE server_name IN (SELECT name FROM gone)),
	allowed AS (DELETE FROM server_allowlist WHERE server_name IN (SELECT name FROM gone))
	SELECT count(*) FROM gone`
	var gone int
	err := s.db.QueryRowContext(ctx, q, name, at).Scan(&gone)
	return gone > 0, err
}

func (s *PGStore) RestartClock(ctx context.Context, name string, at time.Time) error {
	const q = `UPDATE servers SET last_active_at = $2, removal_started_at = NULL,
		  warned_3d_at = NULL, warned_1d_at = NULL, idle_notice_at = NULL
		WHERE name = $1 AND deleted_at IS NULL`
	_, err := s.db.ExecContext(ctx, q, name, at)
	return err
}

// SetIdleNotice starts a new notice period, or ends it when at is zero; either way the warnings start over and an interrupted removal is withdrawn.
func (s *PGStore) SetIdleNotice(ctx context.Context, name string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE servers SET idle_notice_at = $2, removal_started_at = NULL, warned_3d_at = NULL, warned_1d_at = NULL
		 WHERE name = $1 AND deleted_at IS NULL`, name, sql.NullTime{Time: at, Valid: !at.IsZero()})
	return err
}

func (s *PGStore) BeginRun(ctx context.Context, now time.Time, clockUnsynced bool) (time.Time, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return time.Time{}, err
	}
	defer tx.Rollback()
	var last, until, asOf sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT last_run_at, hold_until, hold_as_of FROM reaper_state FOR UPDATE`).Scan(&last, &until, &asOf)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, err
	}
	extended := sql.NullTime{Time: now.Add(absenceHold), Valid: true}
	switch {
	case last.Valid && now.Sub(last.Time) > absence:
		// A run made during a hold may have used a wrong clock, so the time before that hold stays.
		if !until.Valid {
			asOf = last
		}
		until = extended
		if _, err := tx.ExecContext(ctx,
			`UPDATE servers SET idle_notice_at = NULL, warned_3d_at = NULL, warned_1d_at = NULL WHERE idle_notice_at IS NOT NULL`); err != nil {
			return time.Time{}, err
		}
	case until.Valid && clockUnsynced, now.Before(last.Time) && asOf.Valid && now.Sub(asOf.Time) > absence:
		until = extended
	case now.Before(last.Time):
		until, asOf = sql.NullTime{}, sql.NullTime{}
	case until.Valid && !now.Before(until.Time):
		if err := resumeRetention(ctx, tx, asOf.Time, until.Time.Add(-absenceHold), now); err != nil {
			return time.Time{}, err
		}
		until, asOf = sql.NullTime{}, sql.NullTime{}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO reaper_state (last_run_at, hold_until, hold_as_of) VALUES ($1, $2, $3)
		 ON CONFLICT (only_row) DO UPDATE SET last_run_at = EXCLUDED.last_run_at,
		   hold_until = EXCLUDED.hold_until, hold_as_of = EXCLUDED.hold_as_of`,
		now, until, asOf); err != nil {
		return time.Time{}, err
	}
	if err := tx.Commit(); err != nil {
		return time.Time{}, err
	}
	if asOf.Valid && asOf.Time.Before(now) {
		return asOf.Time, nil
	}
	return now, nil
}

// resumeRetention gives backups the retention they had left at from, and the full one when a wrong clock may have dated them between from and noticed.
func resumeRetention(ctx context.Context, tx *sql.Tx, from, noticed, now time.Time) error {
	_, err := tx.ExecContext(ctx,
		`UPDATE world_backups SET expires_at = expires_at + ($3::timestamptz - GREATEST(created_at, $1::timestamptz))
		 WHERE status = 'present' AND expires_at >= $1 AND created_at <= $2`, from, noticed, now)
	return err
}

func (s *PGStore) MarkWarned(ctx context.Context, name string, tier Tier, at time.Time) error {
	// The column is a fixed warning identifier, never user input.
	col := "warned_3d_at"
	if tier == Tier1d {
		col = "warned_1d_at"
	}
	q := fmt.Sprintf(`UPDATE servers SET %s = $2 WHERE name = $1 AND deleted_at IS NULL`, col)
	_, err := s.db.ExecContext(ctx, q, name, at)
	return err
}

func (s *PGStore) PresentBackupBytes(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(size_bytes), 0) FROM world_backups WHERE status = 'present'`).Scan(&n)
	return n, err
}

func (s *PGStore) EvictableBackups(ctx context.Context) ([]StoredBackup, error) {
	const q = `WITH owner_bytes AS (
		SELECT COALESCE(former_owner, '') AS owner, COALESCE(SUM(size_bytes), 0) AS total_bytes
		FROM world_backups
		WHERE status = 'present'
		GROUP BY COALESCE(former_owner, '')
	)
	SELECT b.id, b.server_name, b.backup_ref, b.size_bytes, b.reason, COALESCE(b.sha256, '')
	FROM world_backups b
	JOIN owner_bytes o ON o.owner = COALESCE(b.former_owner, '')
	WHERE b.status = 'present' AND b.reason NOT IN ('inactive_15d', 'released') AND ` + notHeld + `
	ORDER BY o.total_bytes DESC, b.created_at ASC`
	return s.queryBackups(ctx, q)
}

// notAwaited leaves out backups that an accepted restore still has to read.
const notAwaited = `(b.held_until IS NULL OR b.held_until <= now())`

// notHeld also leaves out the backup a world was restored from until a newer copy exists.
const notHeld = notAwaited + ` AND NOT EXISTS (
	  SELECT 1 FROM servers s WHERE s.restored_backup_id = b.id AND s.deleted_at IS NULL AND b.corrupt_at IS NULL
	    AND NOT EXISTS (SELECT 1 FROM world_backups n WHERE n.server_name = s.name
	      AND n.status = 'present' AND n.corrupt_at IS NULL
	      AND n.seq > s.world_seq AND (s.restored_at > now() OR n.created_at >= s.restored_at)))`

// ExcessBackups scopes retention to owner, server and reason; protect always excludes a backup needed by a chained restore.
func (s *PGStore) ExcessBackups(ctx context.Context, server, owner, reason string, keep int, protect string) ([]StoredBackup, error) {
	const q = `SELECT id, server_name, backup_ref, size_bytes, reason, COALESCE(sha256, '') FROM (
		  SELECT *, row_number() OVER (ORDER BY corrupt_at IS NULL DESC, created_at > now(), created_at DESC, seq DESC) AS place FROM world_backups
		  WHERE server_name = $1 AND COALESCE(former_owner, '') = $5 AND status = 'present' AND reason = $2 AND id <> $4) b
		WHERE place > $3 AND ` + notHeld + ` ORDER BY place DESC`
	return s.queryBackups(ctx, q, server, reason, keep, protect, owner)
}

func (s *PGStore) ListExpiredBackups(ctx context.Context, now time.Time) ([]StoredBackup, error) {
	// A replica stays until a newer copy of the world replaces it.
	const q = `SELECT id, server_name, backup_ref, size_bytes, reason, COALESCE(sha256, '') FROM world_backups b
		WHERE (status = 'present' AND expires_at < $1 AND ` + notHeld + ` AND NOT (reason = 'replica' AND corrupt_at IS NULL
		    AND EXISTS (SELECT 1 FROM servers s WHERE s.name = b.server_name AND s.deleted_at IS NULL
		      AND s.owner_id IS NOT DISTINCT FROM b.former_owner)
		    AND NOT EXISTS (SELECT 1 FROM world_backups n WHERE n.server_name = b.server_name
		      AND n.former_owner IS NOT DISTINCT FROM b.former_owner AND n.status = 'present'
		      AND n.corrupt_at IS NULL AND n.seq > b.seq AND (b.created_at > now() OR n.created_at > b.created_at))))
		  OR (status = 'expired' AND ` + notAwaited + `)
		ORDER BY expires_at ASC`
	return s.queryBackups(ctx, q, now)
}

func (s *PGStore) queryBackups(ctx context.Context, q string, args ...any) ([]StoredBackup, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredBackup
	for rows.Next() {
		var b StoredBackup
		if err := rows.Scan(&b.ID, &b.ServerName, &b.BackupRef, &b.SizeBytes, &b.Reason, &b.SHA256); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *PGStore) BackupsToVerify(ctx context.Context, checkedBefore time.Time, limit int) ([]StoredBackup, error) {
	const q = `SELECT id, server_name, backup_ref, size_bytes, reason, COALESCE(sha256, '') FROM world_backups
		WHERE status = 'present' AND corrupt_at IS NULL AND (verified_at IS NULL OR verified_at < $1)
		ORDER BY verified_at NULLS FIRST, created_at LIMIT $2`
	return s.queryBackups(ctx, q, checkedBefore, limit)
}

func (s *PGStore) MarkBackupVerified(ctx context.Context, id, sha256 string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE world_backups SET verified_at = $3, sha256 = COALESCE(sha256, NULLIF($2, '')) WHERE id = $1`,
		id, sha256, at)
	return err
}

func (s *PGStore) MarkBackupCorrupt(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE world_backups SET corrupt_at = $2 WHERE id = $1 AND corrupt_at IS NULL`, id, at)
	return err
}

func (s *PGStore) LiveBackupRefs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT backup_ref FROM world_backups WHERE status <> 'deleted'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, err
		}
		out = append(out, ref)
	}
	return out, rows.Err()
}

// DeleteBackup keeps the row locked against HoldBackup until remove has deleted the archive.
func (s *PGStore) DeleteBackup(ctx context.Context, id string, at time.Time, remove func() error) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// The transaction stays idle while remove runs.
	if _, err := tx.ExecContext(ctx, `SET LOCAL idle_in_transaction_session_timeout = 0`); err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE world_backups b SET status = 'deleted', deleted_at = $2
		WHERE b.id = $1 AND ((b.status = 'expired' AND `+notAwaited+`) OR (b.status = 'present' AND `+notHeld+`))`, id, at)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if err := remove(); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// VerifiedEmail returns sql.ErrNoRows when the user has no verified address.
func (s *PGStore) VerifiedEmail(ctx context.Context, userID string) (string, error) {
	var email string
	err := s.db.QueryRowContext(ctx,
		`SELECT email FROM users WHERE id = $1 AND email_verified = true AND COALESCE(email, '') <> ''`,
		userID).Scan(&email)
	return email, err
}

func (s *PGStore) Audit(ctx context.Context, rec AuditRecord) error {
	payload := []byte("{}")
	if rec.FormerOwner != "" {
		p, err := json.Marshal(map[string]string{"former_owner": rec.FormerOwner})
		if err != nil {
			return err
		}
		payload = p
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO audit_logs (actor, source, action, server_name, payload)
		 VALUES ('reaper', 'reaper', $1, NULLIF($2, ''), $3)`,
		rec.Action, rec.ServerName, string(payload))
	return err
}
