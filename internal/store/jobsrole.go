package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// jobsGrants cover what the backup and reaper Jobs in the workload namespace read and write, and nothing else.
var jobsGrants = []string{
	"GRANT USAGE ON SCHEMA public TO %s",
	"GRANT SELECT (version) ON schema_migrations TO %s",
	"GRANT SELECT, INSERT, UPDATE ON world_backups TO %s",
	"GRANT SELECT (name, owner_id, protected, created_at, claimed_at, last_active_at, warned_3d_at, warned_1d_at, idle_notice_at," +
		" restored_backup_id, restored_at, world_seq, retire_requested_at, retire_delete, removal_started_at, deleted_at)," +
		" UPDATE (owner_id, last_active_at, warned_3d_at, warned_1d_at, idle_notice_at," +
		" restored_backup_id, restored_at, tags, retire_requested_at, retire_delete, removal_started_at, deleted_at) ON servers TO %s",
	"GRANT SELECT, INSERT, UPDATE ON reaper_state TO %s",
	"GRANT SELECT (server_name), DELETE ON server_allowlist, server_aliases, server_collaborators TO %s",
	"GRANT SELECT (server_name, enabled, run_state)," +
		" UPDATE (enabled, next_run_at, warned_for, run_state, run_step, run_resume, run_step_at, last_result, last_detail, updated_at) ON server_schedules TO %s",
	"GRANT INSERT ON audit_logs TO %s",
	"GRANT SELECT ON world_changes TO %s",
	"GRANT USAGE ON SEQUENCE audit_logs_id_seq TO %s",
	"GRANT SELECT (id, email, email_verified) ON users TO %s",
	"GRANT SELECT (source_user_id, target_user_id, state, redeemed_at) ON account_migrations TO %s",
	"GRANT SELECT (key, value) ON platform_settings TO %s",
}

// GrantJobsRole resets role's table privileges to jobsGrants; the database's administrator creates the role.
func GrantJobsRole(ctx context.Context, db *sql.DB, role string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", AdvisoryLockKey); err != nil {
		return err
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", role).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("database role %q does not exist yet", role)
	}
	name := pgx.Identifier{role}.Sanitize()
	stmts := append([]string{
		"REVOKE ALL ON ALL TABLES IN SCHEMA public FROM %s",
		"REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM %s",
	}, jobsGrants...)
	for _, s := range stmts {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(s, name)); err != nil {
			return fmt.Errorf("%s: %w", fmt.Sprintf(s, role), err)
		}
	}
	return tx.Commit()
}
