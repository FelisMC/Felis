package dbbackup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// LiveServers returns the names of the servers the database knows.
func LiveServers(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM servers WHERE deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names[name] = true
	}
	return names, rows.Err()
}

// Unclaimable is the owner WorldOwners gives a server that only the platform Owner can hand over.
const Unclaimable = "protected"

// WorldOwners maps each server to its owner, Unclaimable or "" without one.
func WorldOwners(ctx context.Context, db *sql.DB) (map[string]string, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT name, COALESCE(owner_id, CASE WHEN protected THEN $1 ELSE '' END) FROM servers WHERE deleted_at IS NULL`, Unclaimable)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owners := map[string]string{}
	for rows.Next() {
		var name, owner string
		if err := rows.Scan(&name, &owner); err != nil {
			return nil, err
		}
		owners[name] = owner
	}
	return owners, rows.Err()
}

// ForgetReplacedServers marks rows deleted, once after a backup replaced a damaged database, whose name a server created since the backup has taken.
func ForgetReplacedServers(ctx context.Context, db *sql.DB, created map[string]time.Time) ([]string, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var taken time.Time
	err = tx.QueryRowContext(ctx,
		`DELETE FROM platform_settings WHERE key = 'recovered_from' RETURNING (value #>> '{}')::timestamptz`).Scan(&taken)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the date of the restored backup: %w", err)
	}
	var replaced []string
	for name, at := range created {
		if !at.After(taken) {
			continue
		}
		// The object of a new server follows its row within 10 minutes.
		res, err := tx.ExecContext(ctx, `UPDATE servers SET deleted_at = now(), owner_id = NULL
			WHERE name = $1 AND deleted_at IS NULL AND created_at < $2::timestamptz - interval '10 minutes'`, name, at)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, err
		}
		if n > 0 {
			replaced = append(replaced, name)
		}
	}
	return replaced, tx.Commit()
}

// adoptServer keeps the server protected, so that nobody can claim it and the cleanup leaves it alone.
const adoptServer = `INSERT INTO servers (name, protected, created_at, program) VALUES ($1, true, $2, $3)
	ON CONFLICT (name) DO UPDATE SET program = EXCLUDED.program, owner_id = NULL, claimed_at = NULL, last_active_at = now(),
	  warned_3d_at = NULL, warned_1d_at = NULL, idle_notice_at = NULL, restored_backup_id = NULL, restored_at = NULL,
	  cached_phase = NULL, created_at = EXCLUDED.created_at, deleted_at = NULL,
	  retire_requested_at = NULL, retire_delete = false, removal_started_at = NULL, protected = true, tags = '{}'
	WHERE servers.deleted_at IS NOT NULL
	RETURNING name`

// AdoptServer records a server without a live row, unowned and with the creation time of its object; it returns false when the server has one by now.
func AdoptServer(ctx context.Context, db *sql.DB, name, subdomain string, program bool, created time.Time) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var adopted string
	err = tx.QueryRowContext(ctx, adoptServer, name, created, program).Scan(&adopted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("record the server: %w", err)
	}
	for _, q := range []string{
		`DELETE FROM server_allowlist WHERE server_name = $1`,
		`DELETE FROM server_collaborators WHERE server_name = $1`,
		`DELETE FROM server_aliases WHERE server_name = $1`,
		`DELETE FROM server_schedules WHERE server_name = $1`,
		`UPDATE servers SET world_seq = COALESCE((SELECT max(b.seq) FROM world_backups b WHERE b.server_name = $1), 0) WHERE name = $1`,
	} {
		if _, err := tx.ExecContext(ctx, q, name); err != nil {
			return false, fmt.Errorf("clear an earlier server's rows: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO server_aliases (subdomain, server_name) VALUES ($1, $2) ON CONFLICT DO NOTHING`, subdomain, name); err != nil {
		return false, fmt.Errorf("record the subdomain: %w", err)
	}
	return true, tx.Commit()
}
