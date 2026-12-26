package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// StartMigration checks liveness on the INSERT's fresh snapshot after superseding, so a racing redeem's retirement is visible.
func (p *PGRepo) StartMigration(ctx context.Context, id, sourceUserID string, now time.Time) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtext('account-migration:' || $1))`, sourceUserID); err != nil {
		return fmt.Errorf("lock migration source: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM account_migrations WHERE source_user_id = $1 AND state <> 'redeemed'`,
		sourceUserID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO account_migrations (id, source_user_id, state, created_at, updated_at)
		 SELECT $1, $2, 'initiated', $3, $3
		 WHERE EXISTS (SELECT 1 FROM users WHERE id = $2 AND deleted_at IS NULL)`,
		id, sourceUserID, now)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (p *PGRepo) MigrationForSource(ctx context.Context, sourceUserID string) (*MigrationView, error) {
	const q = `SELECT id, source_user_id, COALESCE(target_user_id, ''), state,
		COALESCE(confirm_factor, ''), COALESCE(confirm_session, ''), confirmed_at,
		code_expires_at, created_at
		FROM account_migrations
		WHERE source_user_id = $1 AND state <> 'redeemed'`
	var v MigrationView
	switch err := p.db.QueryRowContext(ctx, q, sourceUserID).Scan(
		&v.ID, &v.SourceUserID, &v.TargetUserID, &v.State,
		&v.ConfirmFactor, &v.ConfirmSession, &v.ConfirmedAt, &v.CodeExpiresAt, &v.CreatedAt); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	return &v, nil
}

// ConfirmMigration clears expired codes and accepts only states where this session must repeat fresh proof.
func (p *PGRepo) ConfirmMigration(ctx context.Context, sourceUserID, factor, session string, now time.Time) error {
	res, err := p.db.ExecContext(ctx,
		`UPDATE account_migrations
		 SET state = 'confirmed', confirm_factor = $2, confirmed_at = $3, confirm_session = $4,
		     target_user_id = NULL, code_hash = NULL, code_expires_at = NULL
		 WHERE source_user_id = $1 AND (
		   state = 'initiated'
		   OR (state = 'confirmed' AND (confirm_session IS DISTINCT FROM $4 OR confirmed_at <= $5))
		   OR (state = 'code_issued' AND code_expires_at <= $3))`,
		sourceUserID, factor, now, session, now.Add(-migrateConfirmWindow))
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
}

// IssueMigrationCode requires fresh same-session proof; the caller validates the target and the foreign key is a final backstop.
func (p *PGRepo) IssueMigrationCode(ctx context.Context, sourceUserID, targetUserID, session, codeHash string, now, expiresAt time.Time) error {
	res, err := p.db.ExecContext(ctx,
		`UPDATE account_migrations
		 SET state = 'code_issued', target_user_id = $2, code_hash = $3, code_expires_at = $4
		 WHERE source_user_id = $1 AND state = 'confirmed'
		   AND confirm_session = $5 AND confirmed_at > $6`,
		sourceUserID, targetUserID, codeHash, expiresAt, session, now.Add(-migrateConfirmWindow))
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
}

// checkMigrationQuotaTx lets an empty source retire even when the target is already over quota.
func checkMigrationQuotaTx(ctx context.Context, tx *sql.Tx, sourceUserID, targetUserID string) error {
	moving, err := ownerUsage(ctx, tx, sourceUserID, "")
	if err != nil || moving.Servers == 0 {
		return err
	}
	caps, err := readQuota(ctx, tx, targetUserID)
	if err != nil {
		return err
	}
	var unlimitedCPU bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM servers WHERE owner_id = $1 AND deleted_at IS NULL AND cached_cpu_milli = 0)`,
		sourceUserID).Scan(&unlimitedCPU); err != nil {
		return err
	}
	if caps.MaxCPU.Valid && unlimitedCPU {
		return ErrCPUQuotaRequired
	}
	used, err := ownerUsage(ctx, tx, targetUserID, "")
	if err != nil {
		return err
	}
	if len(quotaExcess(caps, used, moving)) > 0 {
		return ErrQuotaExceeded
	}
	return nil
}

func (p *PGRepo) RedeemMigration(ctx context.Context, targetUserID, codeHash string, now time.Time) (*RedeemedMigration, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Match only the pending migration bound to this target so intercepted codes cannot redeem for another account.
	const pending = `SELECT m.id, m.source_user_id FROM account_migrations m JOIN users u ON u.id = m.source_user_id
		 WHERE m.code_hash = $1 AND m.target_user_id = $2 AND m.state = 'code_issued'
		   AND m.code_expires_at > $3 AND u.role <> 'owner' AND NOT u.disabled AND u.deleted_at IS NULL`
	var migID, sourceUserID string
	switch err := tx.QueryRowContext(ctx, pending, codeHash, targetUserID, now).Scan(&migID, &sourceUserID); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrLinkCodeInvalid
	case err != nil:
		return nil, err
	}

	// Lock both claim lanes in account-ID order to prevent crossing migrations from deadlocking and quota checks from racing claims.
	lanes := []string{sourceUserID, targetUserID}
	if lanes[1] < lanes[0] {
		lanes[0], lanes[1] = lanes[1], lanes[0]
	}
	for _, id := range lanes {
		switch err := lockLiveOwnerTx(ctx, tx, id); {
		case errors.Is(err, errForbidden):
			return nil, ErrLinkCodeInvalid
		case err != nil:
			return nil, err
		}
	}
	// Revocations lock the account before its migration, so this order avoids a deadlock and sees a code they deleted.
	switch err := tx.QueryRowContext(ctx, pending+` FOR UPDATE OF m`, codeHash, targetUserID, now).Scan(&migID, &sourceUserID); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrLinkCodeInvalid
	case err != nil:
		return nil, err
	}

	var sourceEmail string
	if err := tx.QueryRowContext(ctx,
		`SELECT CASE WHEN email_verified THEN COALESCE(email, '') ELSE '' END FROM users WHERE id = $1`,
		sourceUserID).Scan(&sourceEmail); err != nil {
		return nil, err
	}
	servers, err := lockOwnedServerNamesTx(ctx, tx, sourceUserID)
	if err != nil {
		return nil, err
	}
	// A quota refusal rolls back without consuming the code.
	if err := checkMigrationQuotaTx(ctx, tx, sourceUserID, targetUserID); err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE servers SET owner_id = $2 WHERE owner_id = $1 AND deleted_at IS NULL`,
		sourceUserID, targetUserID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE world_backups SET former_owner = $2 WHERE former_owner = $1`,
		sourceUserID, targetUserID); err != nil {
		return nil, err
	}
	// Every transaction locks collaborators before schedules.
	if _, err := tx.ExecContext(ctx, `DELETE FROM server_collaborators WHERE user_id = $1`, sourceUserID); err != nil {
		return nil, err
	}
	for _, name := range servers {
		if err := disableServerSchedulesTx(ctx, tx, name); err != nil {
			return nil, err
		}
	}
	if err := disableAuthoredSchedulesTx(ctx, tx, sourceUserID); err != nil {
		return nil, err
	}
	for _, stmt := range []string{
		`UPDATE sessions SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`,
		`UPDATE api_tokens SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`,
		`UPDATE trusted_devices SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, sourceUserID, now); err != nil {
			return nil, err
		}
	}
	for _, stmt := range []string{
		`DELETE FROM webauthn_credentials WHERE user_id = $1`,
		`DELETE FROM account_links WHERE user_id = $1`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, sourceUserID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET disabled = true, deleted_at = $2, email_verified = false WHERE id = $1 AND deleted_at IS NULL`,
		sourceUserID, now); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE account_migrations SET state = 'redeemed', redeemed_at = $2 WHERE id = $1`,
		migID, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &RedeemedMigration{SourceUserID: sourceUserID, SourceEmail: sourceEmail, Servers: append([]string{}, servers...)}, nil
}

const (
	maxPendingOpLoginsPerUser = 10
	maxPendingOpLoginsListed  = 100
)

// CreateOpLoginRequest bounds live pending requests per staff user so repeated unauthenticated starts cannot flood approvals.
func (p *PGRepo) CreateOpLoginRequest(ctx context.Context, req NewOpLoginRequest) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtext('op-login:' || $1))`, req.UserID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM op_login_requests
		 WHERE user_id = $1 AND consumed_at IS NULL AND approved_at IS NULL
		   AND (expires_at <= now() OR id NOT IN (
		       SELECT id FROM op_login_requests
		       WHERE user_id = $1 AND consumed_at IS NULL AND approved_at IS NULL AND expires_at > now()
		       ORDER BY created_at DESC, id DESC LIMIT $2))`,
		req.UserID, maxPendingOpLoginsPerUser-1); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO op_login_requests (id, user_id, email, expires_at, client_ip, user_agent)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		req.ID, req.UserID, req.Email, req.ExpiresAt, req.ClientIP, req.UserAgent); err != nil {
		return err
	}
	return tx.Commit()
}

func (p *PGRepo) OpLoginRequestByID(ctx context.Context, id string) (*OpLoginRequest, error) {
	const q = `SELECT r.id, r.user_id, u.username, r.email, r.expires_at, r.created_at,
		       r.consumed_at, r.approved_at, r.client_ip, r.user_agent
		FROM op_login_requests r JOIN users u ON u.id = r.user_id WHERE r.id = $1`
	var (
		r          OpLoginRequest
		consumedAt sql.NullTime
		approvedAt sql.NullTime
	)
	switch err := p.db.QueryRowContext(ctx, q, id).Scan(
		&r.ID, &r.UserID, &r.Username, &r.Email, &r.ExpiresAt, &r.CreatedAt,
		&consumedAt, &approvedAt, &r.ClientIP, &r.UserAgent); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	r.Consumed = consumedAt.Valid
	r.Status = opLoginStatusPending
	if approvedAt.Valid {
		r.Status = opLoginStatusApproved
	}
	return &r, nil
}

func (p *PGRepo) ListPendingOpLogins(ctx context.Context, now time.Time) ([]OpLoginRequest, error) {
	const q = `SELECT r.id, r.user_id, u.username, r.email, r.expires_at, r.created_at,
		       r.client_ip, r.user_agent
		FROM op_login_requests r JOIN users u ON u.id = r.user_id
		WHERE r.consumed_at IS NULL AND r.approved_at IS NULL AND r.expires_at > $1
		ORDER BY r.created_at LIMIT $2`
	rows, err := p.db.QueryContext(ctx, q, now, maxPendingOpLoginsListed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OpLoginRequest
	for rows.Next() {
		var r OpLoginRequest
		if err := rows.Scan(&r.ID, &r.UserID, &r.Username, &r.Email, &r.ExpiresAt, &r.CreatedAt,
			&r.ClientIP, &r.UserAgent); err != nil {
			return nil, err
		}
		r.Status = opLoginStatusPending
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *PGRepo) ApproveOpLogin(ctx context.Context, id, approverUserID string, now time.Time) error {
	res, err := p.db.ExecContext(ctx,
		`UPDATE op_login_requests SET approved_at = $3, approved_by = $2
		 WHERE id = $1 AND consumed_at IS NULL AND approved_at IS NULL AND expires_at > $3`,
		id, approverUserID, now)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *PGRepo) ConsumeOpLoginRequest(ctx context.Context, id string, now time.Time) error {
	res, err := p.db.ExecContext(ctx,
		`UPDATE op_login_requests SET consumed_at = $2
		 WHERE id = $1 AND approved_at IS NOT NULL AND consumed_at IS NULL AND expires_at > $2`,
		id, now)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *PGRepo) RedeemSetupToken(ctx context.Context, tokenHash string, now time.Time, s NewSession) (string, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	var userID string
	switch err := tx.QueryRowContext(ctx,
		`UPDATE setup_tokens st SET consumed_at = $2
		 FROM users u
		 WHERE st.token_hash = $1 AND st.consumed_at IS NULL AND st.expires_at > $2 AND st.created_at - interval '1 hour' <= $2
		   AND u.id = st.user_id AND u.disabled = false AND u.deleted_at IS NULL
		 RETURNING st.user_id`,
		tokenHash, now).Scan(&userID); {
	case errors.Is(err, sql.ErrNoRows):
		return "", ErrNotFound
	case err != nil:
		return "", err
	}
	s.UserID = userID
	if err := insertSession(ctx, tx, s); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return userID, nil
}

// CreateSetupToken replaces the user's earlier setup links with one stored by hash; initial setup uses CompleteOwnerSetup.
func (p *PGRepo) CreateSetupToken(ctx context.Context, tokenHash, userID string, expiresAt time.Time) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM setup_tokens WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO setup_tokens (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
		tokenHash, userID, expiresAt); err != nil {
		return err
	}
	return tx.Commit()
}
