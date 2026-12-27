package offsite

import (
	"context"
	"database/sql"
	"time"
)

type PGCatalog struct{ DB *sql.DB }

func (c PGCatalog) PendingWorlds(ctx context.Context) ([]WorldBackup, error) {
	return c.query(ctx, `SELECT id, server_name, backup_ref, COALESCE(sha256, ''), created_at, corrupt_at IS NOT NULL FROM world_backups
		WHERE status = 'present' AND offsite_at IS NULL AND corrupt_at IS NULL ORDER BY created_at`)
}

func (c PGCatalog) PresentWorlds(ctx context.Context) ([]WorldBackup, error) {
	return c.query(ctx, `SELECT id, server_name, backup_ref, COALESCE(sha256, ''), created_at, corrupt_at IS NOT NULL FROM world_backups
		WHERE status = 'present' ORDER BY created_at`)
}

func (c PGCatalog) HasServers(ctx context.Context) (bool, error) {
	var found bool
	err := c.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM servers WHERE deleted_at IS NULL)`).Scan(&found)
	return found, err
}

func (c PGCatalog) MarkCorrupt(ctx context.Context, id string, at time.Time) error {
	_, err := c.DB.ExecContext(ctx,
		`UPDATE world_backups SET corrupt_at = $2 WHERE id = $1 AND status = 'present' AND corrupt_at IS NULL`, id, at)
	return err
}

func (c PGCatalog) MarkVerified(ctx context.Context, id string, at time.Time) error {
	_, err := c.DB.ExecContext(ctx,
		`UPDATE world_backups SET corrupt_at = NULL, verified_at = $2 WHERE id = $1 AND status = 'present'`, id, at)
	return err
}

func (c PGCatalog) query(ctx context.Context, q string, args ...any) ([]WorldBackup, error) {
	rows, err := c.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorldBackup
	for rows.Next() {
		var w WorldBackup
		if err := rows.Scan(&w.ID, &w.Server, &w.Ref, &w.SHA256, &w.Created, &w.Corrupt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (c PGCatalog) MarkOffsite(ctx context.Context, id string, at time.Time) error {
	_, err := c.DB.ExecContext(ctx,
		`UPDATE world_backups SET offsite_at = $2 WHERE id = $1 AND offsite_at IS NULL`, id, at)
	return err
}

func (c PGCatalog) UnmarkOffsite(ctx context.Context, ids []string) (int64, error) {
	return c.unmark(ctx, `UPDATE world_backups SET offsite_at = NULL
		WHERE id = ANY($1::text[]) AND status = 'present' AND offsite_at IS NOT NULL`, ids)
}

// ForgetCopies unmarks every archive, for a change of the bucket or prefix the copies go to.
func (c PGCatalog) ForgetCopies(ctx context.Context) (int64, error) {
	return c.unmark(ctx, `UPDATE world_backups SET offsite_at = NULL WHERE status = 'present' AND offsite_at IS NOT NULL`)
}

func (c PGCatalog) unmark(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := c.DB.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ExpiredRefs leaves out archives that an accepted restore still has to read.
func (c PGCatalog) ExpiredRefs(ctx context.Context, now time.Time) ([]string, error) {
	return c.refs(ctx, `SELECT backup_ref FROM world_backups
		WHERE status IN ('deleted', 'expired') AND expires_at < $1 AND offsite_at IS NOT NULL
		  AND (held_until IS NULL OR held_until <= now())`, now)
}

func (c PGCatalog) refs(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := c.DB.QueryContext(ctx, q, args...)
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

func (c PGCatalog) NewestOffsite(ctx context.Context) (time.Time, error) {
	var at sql.NullTime
	err := c.DB.QueryRowContext(ctx, `SELECT max(offsite_at) FROM world_backups`).Scan(&at)
	return at.Time, err
}

func (c PGCatalog) KeptRefs(ctx context.Context, now time.Time) ([]string, error) {
	return c.refs(ctx, `SELECT backup_ref FROM world_backups WHERE status = 'present' OR expires_at >= $1`, now)
}
