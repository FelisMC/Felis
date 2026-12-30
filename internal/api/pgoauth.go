package api

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// CreateOAuthGrant gives the key a hash that no token has, until its code is redeemed.
func (p *PGRepo) CreateOAuthGrant(ctx context.Context, t *APIToken, g OAuthGrant, sessionHash string, limit int, now time.Time) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := lockSignedInUser(ctx, tx, t.UserID, sessionHash, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM api_tokens t USING oauth_grants g
		  WHERE g.token_id = t.id AND t.user_id = $1 AND g.code_used_at IS NULL AND g.code_expires_at <= $2`, t.UserID, now); err != nil {
		return err
	}
	if err := insertAPIToken(ctx, tx, t, "pending:"+t.ID, "g.token_id IS NOT NULL", limit, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO oauth_grants (token_id, client_id, redirect_uri, code_challenge, code_hash, code_expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		t.ID, g.ClientID, g.RedirectURI, g.CodeChallenge, g.CodeHash, g.CodeExpiresAt); err != nil {
		return err
	}
	return tx.Commit()
}

// lockedGrant is a live grant of an active account, locked with its key.
type lockedGrant struct {
	key   *APIToken
	grant OAuthGrant

	codeUsed    bool
	refresh     string
	refreshedAt time.Time
}

// lockOAuthGrant finds a grant by the hash in column; a revoked or expired one is ErrNotFound.
func lockOAuthGrant(ctx context.Context, tx *sql.Tx, column, hash string, now time.Time) (*lockedGrant, error) {
	var g lockedGrant
	var refreshed sql.NullTime
	key, err := scanAPIToken(tx.QueryRowContext(ctx,
		`SELECT `+apiTokenColumns+`, g.client_id, g.redirect_uri, g.code_challenge, g.code_expires_at, g.code_used_at IS NOT NULL,
		        COALESCE(g.refresh_hash, ''), g.refreshed_at
		   FROM oauth_grants g JOIN api_tokens t ON t.id = g.token_id JOIN users u ON u.id = t.user_id
		  WHERE g.`+column+` = $1 AND `+apiTokenLive+` AND u.disabled = false AND u.deleted_at IS NULL
		    FOR UPDATE OF g, t`, hash, now),
		&g.grant.ClientID, &g.grant.RedirectURI, &g.grant.CodeChallenge, &g.grant.CodeExpiresAt, &g.codeUsed, &g.refresh, &refreshed)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	g.key, g.refreshedAt = key, refreshed.Time
	return &g, nil
}

func revokeReplayed(ctx context.Context, tx *sql.Tx, key *APIToken, now time.Time) (*APIToken, time.Time, error) {
	if _, err := tx.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = $2 WHERE id = $1`, key.ID, now); err != nil {
		return nil, time.Time{}, err
	}
	if err := tx.Commit(); err != nil {
		return nil, time.Time{}, err
	}
	return key, time.Time{}, ErrOAuthReplayed
}

// accessUntil ends an access token with its key at the latest.
func accessUntil(key *APIToken, next OAuthTokenHashes) time.Time {
	if key.ExpiresAt != nil && key.ExpiresAt.Before(next.AccessExpiresAt) {
		return *key.ExpiresAt
	}
	return next.AccessExpiresAt
}

func (p *PGRepo) RedeemOAuthCode(ctx context.Context, q OAuthRedemption, next OAuthTokenHashes, now time.Time) (*APIToken, time.Time, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer tx.Rollback()

	g, err := lockOAuthGrant(ctx, tx, "code_hash", q.CodeHash, now)
	switch {
	case err != nil:
		return nil, time.Time{}, err
	case g.codeUsed:
		return revokeReplayed(ctx, tx, g.key, now)
	case !g.grant.CodeExpiresAt.After(now), q.ClientID != g.grant.ClientID, q.RedirectURI != g.grant.RedirectURI,
		q.CodeChallenge != g.grant.CodeChallenge:
		return nil, time.Time{}, ErrNotFound
	}
	until := accessUntil(g.key, next)
	if _, err := tx.ExecContext(ctx,
		`UPDATE oauth_grants SET code_used_at = $2, access_expires_at = $3, refresh_hash = $4, refreshed_at = $2 WHERE token_id = $1`,
		g.key.ID, now, until, next.Refresh); err != nil {
		return nil, time.Time{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE api_tokens SET token_hash = $2 WHERE id = $1`, g.key.ID, next.Access); err != nil {
		return nil, time.Time{}, err
	}
	return g.key, until, tx.Commit()
}

func (p *PGRepo) RefreshOAuthGrant(ctx context.Context, presented, clientID string, next OAuthTokenHashes, retry time.Duration, now time.Time) (*APIToken, time.Time, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer tx.Rollback()

	g, err := lockOAuthGrant(ctx, tx, "refresh_hash", presented, now)
	if errors.Is(err, ErrNotFound) {
		return retryOAuthRefresh(ctx, tx, presented, clientID, next, retry, now)
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	if clientID != g.grant.ClientID {
		return nil, time.Time{}, ErrNotFound
	}
	until := accessUntil(g.key, next)
	if _, err := tx.ExecContext(ctx,
		`UPDATE oauth_grants SET access_expires_at = $2, refresh_hash = $3, spent_refresh_hash = $4, refreshed_at = $5 WHERE token_id = $1`,
		g.key.ID, until, next.Refresh, presented, now); err != nil {
		return nil, time.Time{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE api_tokens SET token_hash = $2 WHERE id = $1`, g.key.ID, next.Access); err != nil {
		return nil, time.Time{}, err
	}
	return g.key, until, tx.Commit()
}

// retryOAuthRefresh repeats the last answer for a client that never got it; any later use of a spent token revokes the grant.
func retryOAuthRefresh(ctx context.Context, tx *sql.Tx, presented, clientID string, next OAuthTokenHashes, retry time.Duration, now time.Time) (*APIToken, time.Time, error) {
	g, err := lockOAuthGrant(ctx, tx, "spent_refresh_hash", presented, now)
	if err != nil {
		return nil, time.Time{}, err
	}
	if clientID == g.grant.ClientID && next.Refresh == g.refresh && now.Before(g.refreshedAt.Add(retry)) {
		return g.key, accessUntil(g.key, OAuthTokenHashes{AccessExpiresAt: g.refreshedAt.Add(oauthAccessLife)}), nil
	}
	return revokeReplayed(ctx, tx, g.key, now)
}
