package api

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const apiTokenLive = `t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at > $2)`

const (
	apiTokenColumns = `t.id, t.user_id, t.name, t.prefix, t.scope, t.admin, COALESCE(g.redirect_uri, ''), t.created_at, t.expires_at, t.last_used_at`
	apiTokenTables  = `api_tokens t LEFT JOIN oauth_grants g ON g.token_id = t.id`
)

func scanAPIToken(row rowScanner, extra ...any) (*APIToken, error) {
	var t APIToken
	var redirect string
	var expires, used sql.NullTime
	dest := []any{&t.ID, &t.UserID, &t.Name, &t.Prefix, &t.Scope, &t.Admin, &redirect, &t.CreatedAt, &expires, &used}
	if err := row.Scan(append(dest, extra...)...); err != nil {
		return nil, err
	}
	t.App, t.ExpiresAt, t.LastUsedAt = redirectTarget(redirect), nullTimePtr(expires), nullTimePtr(used)
	return &t, nil
}

func (p *PGRepo) CreateAPIToken(ctx context.Context, t *APIToken, hash, sessionHash string, limit int, now time.Time) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := lockSignedInUser(ctx, tx, t.UserID, sessionHash, now); err != nil {
		return err
	}
	if err := insertAPIToken(ctx, tx, t, hash, "g.token_id IS NULL", limit, now); err != nil {
		return err
	}
	return tx.Commit()
}

// lockSignedInUser makes concurrent creates count one after another and lets a revocation under way be seen.
func lockSignedInUser(ctx context.Context, tx *sql.Tx, userID, sessionHash string, now time.Time) error {
	var one int
	if err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM users WHERE id = $1 AND disabled = false AND deleted_at IS NULL FOR UPDATE`, userID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var signedIn bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM sessions s JOIN users u ON u.id = s.user_id
		                WHERE s.token_hash = $1 AND s.user_id = $3 AND `+sessionLive+`)`,
		sessionHash, now, userID).Scan(&signedIn); err != nil {
		return err
	}
	if !signedIn {
		return ErrNotFound
	}
	return nil
}

// insertAPIToken holds the user to limit live keys of the kind that the condition kind selects.
func insertAPIToken(ctx context.Context, tx *sql.Tx, t *APIToken, hash, kind string, limit int, now time.Time) error {
	var n int
	if err := tx.QueryRowContext(ctx,
		`SELECT count(*) FROM `+apiTokenTables+` WHERE t.user_id = $1 AND `+apiTokenLive+` AND `+kind, t.UserID, now).Scan(&n); err != nil {
		return err
	}
	if n >= limit {
		return ErrAPITokenLimit
	}
	return tx.QueryRowContext(ctx,
		`INSERT INTO api_tokens (id, user_id, name, prefix, token_hash, scope, admin, created_at, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING created_at`,
		t.ID, t.UserID, t.Name, t.Prefix, hash, string(t.Scope), t.Admin, now, t.ExpiresAt).Scan(&t.CreatedAt)
}

func (p *PGRepo) ListAPITokens(ctx context.Context, userID string, now time.Time) ([]APIToken, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT `+apiTokenColumns+` FROM `+apiTokenTables+` WHERE t.user_id = $1 AND `+apiTokenLive+`
		   AND (g.token_id IS NULL OR g.code_used_at IS NOT NULL)
		 ORDER BY t.created_at DESC, t.id`, userID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APIToken
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

func (p *PGRepo) RevokeAPIToken(ctx context.Context, userID, id string, now time.Time) error {
	ok, err := p.execApplied(ctx,
		`UPDATE api_tokens SET revoked_at = $3 WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`, id, userID, now)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

func (p *PGRepo) APITokenUser(ctx context.Context, hash string, now time.Time) (*StaffUser, *APIToken, error) {
	var u StaffUser
	t, err := scanAPIToken(p.db.QueryRowContext(ctx,
		`SELECT `+apiTokenColumns+`, u.id, u.username, COALESCE(u.email, ''), u.role::text, COALESCE(u.email_verified, false)
		 FROM `+apiTokenTables+` JOIN users u ON u.id = t.user_id
		 WHERE t.token_hash = $1 AND `+apiTokenLive+` AND (g.token_id IS NULL OR g.access_expires_at > $2)
		   AND u.disabled = false AND u.deleted_at IS NULL`, hash, now),
		&u.ID, &u.Username, &u.Email, &u.Role, &u.EmailVerified)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil, ErrNotFound
	case err != nil:
		return nil, nil, err
	}
	return &u, t, nil
}

func (p *PGRepo) TouchAPIToken(ctx context.Context, id string, now time.Time) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE api_tokens SET last_used_at = $2 WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < $2)`, id, now)
	return err
}
