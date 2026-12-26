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

// adoptServer keeps the server protected, so that nobody can claim it and the cleanup leaves it alone.
const adoptServer = `INSERT INTO servers (name, protected, created_at) VALUES ($1, true, $2)
	ON CONFLICT (name) DO UPDATE SET owner_id = NULL, claimed_at = NULL, last_active_at = now(),
	  warned_3d_at = NULL, warned_1d_at = NULL, idle_notice_at = NULL, restored_backup_id = NULL, restored_at = NULL,
	  cached_phase = NULL, created_at = EXCLUDED.created_at, deleted_at = NULL,
	  retire_requested_at = NULL, retire_delete = false, removal_started_at = NULL, protected = true, tags = '{}'
	WHERE servers.deleted_at IS NOT NULL
	RETURNING name`

// AdoptServer records a server without a live row, unowned and with the creation time of its object; it returns false when the server has one by now.
func AdoptServer(ctx context.Context, db *sql.DB, name, subdomain string, created time.Time) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var adopted string
	err = tx.QueryRowContext(ctx, adoptServer, name, created).Scan(&adopted)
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
