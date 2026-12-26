package api

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// CreateSession shares the account row that every revocation locks, so a revocation either refuses this session or ends it.
func (p *PGRepo) CreateSession(ctx context.Context, s NewSession) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var held bool
	err = tx.QueryRowContext(ctx,
		`SELECT true FROM users WHERE id = $1 AND disabled = false AND deleted_at IS NULL FOR SHARE`, s.UserID).Scan(&held)
	if err == nil {
		held, err = holdsCredentialTx(ctx, tx, s.UserID, s.Checked)
	}
	switch {
	case errors.Is(err, sql.ErrNoRows), err == nil && !held:
		return ErrNotFound
	case err != nil:
		return err
	}
	if err := insertSession(ctx, tx, s); err != nil {
		return err
	}
	return tx.Commit()
}

func holdsCredentialTx(ctx context.Context, tx *sql.Tx, userID string, c SignInCredential) (bool, error) {
	var query string
	var credential any
	switch {
	case c.OwnerPasswordHash != "":
		query = `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1 AND role = 'owner' AND owner_password_hash = $2)`
		credential = c.OwnerPasswordHash
	case len(c.TOTPSecretEnc) > 0:
		query = `SELECT EXISTS(SELECT 1 FROM user_totp WHERE user_id = $1 AND secret_enc = $2 AND NOT pending)`
		credential = c.TOTPSecretEnc
	case c.PasskeyID != "":
		query = `SELECT EXISTS(SELECT 1 FROM webauthn_credentials WHERE user_id = $1 AND credential_id = $2)`
		credential = c.PasskeyID
	case c.Email != "":
		query = `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1 AND lower(email) = lower($2))`
		credential = c.Email
	default:
		return true, nil
	}
	var held bool
	err := tx.QueryRowContext(ctx, query, userID, credential).Scan(&held)
	return held, err
}

func insertSession(ctx context.Context, db sqlExecer, s NewSession) error {
	_, err := db.ExecContext(ctx,
		`INSERT INTO sessions (token_hash, user_id, created_at, last_seen_at, expires_at, user_agent, client_ip)
		 VALUES ($1, $2, $3, $3, $4, $5, $6)`,
		s.TokenHash, s.UserID, s.CreatedAt, s.ExpiresAt, s.UserAgent, s.ClientIP)
	return err
}

// sessionLive uses $2 for now; disabled or deleted users never authenticate, nor does a session last used over an hour in the future.
const sessionLive = `s.revoked_at IS NULL AND s.expires_at > $2 AND s.last_seen_at - interval '1 hour' <= $2
	AND u.disabled = false AND u.deleted_at IS NULL`

func (p *PGRepo) SessionUser(ctx context.Context, tokenHash string, now time.Time) (*SessionedUser, error) {
	const q = `SELECT u.id, u.username, COALESCE(u.email, ''), u.role::text, COALESCE(u.email_verified, false),
			s.last_seen_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND ` + sessionLive
	var u SessionedUser
	switch err := p.db.QueryRowContext(ctx, q, tokenHash, now).Scan(
		&u.ID, &u.Username, &u.Email, &u.Role, &u.EmailVerified, &u.LastSeenAt); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	return &u, nil
}

func (p *PGRepo) TouchSession(ctx context.Context, tokenHash string, now, expiresAt time.Time) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE sessions SET last_seen_at = $2, expires_at = GREATEST(expires_at, $3)
		 WHERE token_hash = $1 AND last_seen_at < $2 AND revoked_at IS NULL AND expires_at > $2`,
		tokenHash, now, expiresAt)
	return err
}

func (p *PGRepo) RevokeSession(ctx context.Context, tokenHash string) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = now() WHERE token_hash = $1 AND revoked_at IS NULL`,
		tokenHash)
	return err
}

func (p *PGRepo) GetSetting(ctx context.Context, key string) ([]byte, error) {
	var value []byte
	switch err := p.db.QueryRowContext(ctx,
		`SELECT value FROM platform_settings WHERE key = $1`, key).Scan(&value); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	return value, nil
}

func (p *PGRepo) SetSetting(ctx context.Context, key string, value []byte) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO platform_settings (key, value) VALUES ($1, $2::jsonb)
		 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`,
		key, string(value))
	return err
}

func (p *PGRepo) CompareAndSetSetting(ctx context.Context, key string, expected, value []byte) error {
	return compareAndSetSetting(ctx, p.db, SettingChange{Key: key, Expected: expected, Value: value})
}

func (p *PGRepo) CompareAndSetSettings(ctx context.Context, changes ...SettingChange) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, c := range changes {
		if err := compareAndSetSetting(ctx, tx, c); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func compareAndSetSetting(ctx context.Context, db sqlExecer, c SettingChange) error {
	query := `UPDATE platform_settings SET value = $2::jsonb, updated_at = now() WHERE key = $1 AND value = $3::jsonb`
	args := []any{c.Key, string(c.Value), string(c.Expected)}
	if c.Expected == nil {
		query = `INSERT INTO platform_settings (key, value) VALUES ($1, $2::jsonb) ON CONFLICT (key) DO NOTHING`
		args = args[:2]
	}
	res, err := db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrConflict
	}
	return err
}

func (p *PGRepo) ListUserSessions(ctx context.Context, userID string, now time.Time) ([]SessionView, error) {
	const q = `SELECT s.token_hash, s.created_at, s.expires_at, s.last_seen_at, s.user_agent, s.client_ip
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.user_id = $1 AND ` + sessionLive + `
		ORDER BY s.last_seen_at DESC, s.created_at DESC`
	rows, err := p.db.QueryContext(ctx, q, userID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionView
	for rows.Next() {
		var s SessionView
		if err := rows.Scan(&s.TokenHash, &s.CreatedAt, &s.ExpiresAt, &s.LastSeenAt, &s.UserAgent, &s.ClientIP); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *PGRepo) RevokeAllUserSessions(ctx context.Context, userID string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockAccountTx(ctx, tx, userID); err != nil {
		return err
	}
	if err := revokeUserAccessTx(ctx, tx, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// lockAccountTx makes sign-ins and new API keys of the account wait; the link redemption that a revocation waits for still gets through.
func lockAccountTx(ctx context.Context, tx *sql.Tx, userID string) error {
	_, err := tx.ExecContext(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID)
	return err
}

func (p *PGRepo) RevokeUserSession(ctx context.Context, userID, tokenHash string) error {
	res, err := p.db.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = now()
		 WHERE token_hash = $1 AND user_id = $2 AND revoked_at IS NULL AND expires_at > now()`,
		tokenHash, userID)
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

func (p *PGRepo) RevokeOtherUserSessions(ctx context.Context, userID string, keep KeptAccess) (int, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockAccountTx(ctx, tx, userID); err != nil {
		return 0, err
	}
	ended, err := revokeOtherAccessTx(ctx, tx, userID, keep)
	if err != nil {
		return 0, err
	}
	return ended, tx.Commit()
}

// revokeOtherAccessTx needs the account row locked and deletes sign-in links first, so that no sign-in under way keeps a live session.
func revokeOtherAccessTx(ctx context.Context, tx *sql.Tx, userID string, keep KeptAccess) (int, error) {
	if _, err := tx.ExecContext(ctx, `DELETE FROM setup_tokens WHERE user_id = $1`, userID); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = now()
		 WHERE user_id = $1 AND token_hash <> $2 AND revoked_at IS NULL AND expires_at > now()`,
		userID, keep.SessionHash)
	if err != nil {
		return 0, err
	}
	ended, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE api_tokens SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, userID); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM account_migrations WHERE source_user_id = $1 AND state = 'code_issued' AND confirm_session <> $2`,
		userID, keep.SessionHash); err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx,
		`UPDATE trusted_devices SET revoked_at = now() WHERE user_id = $1 AND id <> $2 AND revoked_at IS NULL`,
		userID, keep.DeviceID)
	return int(ended), err
}
