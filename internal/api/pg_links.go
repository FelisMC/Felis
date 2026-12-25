package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

func (p *PGRepo) IsLinked(ctx context.Context, userID string) (bool, error) {
	var ok bool
	err := p.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM account_links WHERE user_id = $1)`, userID).Scan(&ok)
	return ok, err
}

func (p *PGRepo) CreateLinkCode(ctx context.Context, code, mcUUID, authSource string, expiresAt time.Time) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO account_link_codes (code, mc_uuid, auth_source, expires_at) VALUES ($1, $2, $3, $4)`,
		code, mcUUID, authSource, expiresAt)
	return err
}

func (p *PGRepo) VerifyLinkCode(ctx context.Context, userID, code string, now time.Time) (string, string, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()

	var mcUUID, authSource string
	switch err := tx.QueryRowContext(ctx,
		`SELECT mc_uuid, auth_source FROM account_link_codes
		 WHERE code = $1 AND expires_at > $2
		 FOR UPDATE`,
		code, now).Scan(&mcUUID, &authSource); {
	case errors.Is(err, sql.ErrNoRows):
		return "", "", ErrLinkCodeInvalid
	case err != nil:
		return "", "", err
	}

	// A soft-deleted account's link is taken over; a disabled account's stays a conflict, so a lockout cannot be bypassed.
	var existingUser string
	err = tx.QueryRowContext(ctx,
		`SELECT user_id FROM account_links WHERE mc_uuid = $1`, mcUUID).Scan(&existingUser)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	if err == nil && existingUser != userID {
		var retired bool
		if err := tx.QueryRowContext(ctx,
			`SELECT deleted_at IS NOT NULL FROM users WHERE id = $1`, existingUser).Scan(&retired); err != nil {
			return "", "", err
		}
		if !retired {
			if _, err := tx.ExecContext(ctx, `DELETE FROM account_link_codes WHERE code = $1`, code); err != nil {
				return "", "", fmt.Errorf("invalidate conflicted link code: %w", err)
			}
			if err := tx.Commit(); err != nil {
				return "", "", err
			}
			return "", "", ErrConflict
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE account_links SET user_id = $1, auth_source = $2, verified_at = $4, confirmed = true
			  WHERE mc_uuid = $3`,
			userID, authSource, mcUUID, now); err != nil {
			return "", "", fmt.Errorf("take over retired link: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO account_links (user_id, mc_uuid, auth_source, verified_at, confirmed) VALUES ($1, $2, $3, $4, true)
		 ON CONFLICT (user_id, mc_uuid) DO UPDATE SET auth_source = EXCLUDED.auth_source, confirmed = true`,
		userID, mcUUID, authSource, now); err != nil {
		return "", "", fmt.Errorf("write account link: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM account_link_codes WHERE code = $1`, code); err != nil {
		return "", "", fmt.Errorf("consume link code: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	return mcUUID, authSource, nil
}

func (p *PGRepo) RedeemPlayerBindCode(ctx context.Context, newUserID, code string, now time.Time) (string, string, string, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", "", err
	}
	defer tx.Rollback()

	var mcUUID, authSource string
	switch err := tx.QueryRowContext(ctx,
		`SELECT mc_uuid, auth_source FROM account_link_codes WHERE code = $1 AND expires_at > $2
		 FOR UPDATE`,
		code, now).Scan(&mcUUID, &authSource); {
	case errors.Is(err, sql.ErrNoRows):
		return "", "", "", ErrLinkCodeInvalid
	case err != nil:
		return "", "", "", err
	}
	userID := newUserID
	var existingRole string
	var disabled, deleted bool
	switch err := tx.QueryRowContext(ctx,
		`SELECT u.id, u.role::text, u.disabled, u.deleted_at IS NOT NULL
		   FROM account_links al JOIN users u ON u.id = al.user_id WHERE al.mc_uuid = $1`,
		mcUUID).Scan(&userID, &existingRole, &disabled, &deleted); {
	case errors.Is(err, sql.ErrNoRows) && newUserID == "":
		return "", "", "", ErrPlayerNotLinked
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO users (id, username, role, created_at) VALUES ($1, $2, 'user', $3)
			 ON CONFLICT (username) DO NOTHING`,
			newUserID, mcUUID, now); err != nil {
			return "", "", "", fmt.Errorf("create player: %w", err)
		}
		// Reject unlinked rows that still hold mcUUID as username.
		var role string
		var dis, del, hasLink bool
		if err := tx.QueryRowContext(ctx,
			`SELECT u.id, u.role::text, u.disabled, u.deleted_at IS NOT NULL,
			        EXISTS(SELECT 1 FROM account_links al WHERE al.user_id = u.id AND al.mc_uuid = $2)
			   FROM users u WHERE u.username = $1`,
			mcUUID, mcUUID).Scan(&userID, &role, &dis, &del, &hasLink); err != nil {
			return "", "", "", fmt.Errorf("create player: %w", err)
		}
		if PlatformRole(role) != RoleUser {
			return "", "", "", ErrPlayerBindForbidden
		}
		if dis || del || (userID != newUserID && !hasLink) {
			return "", "", "", ErrPlayerAccountRetired
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO account_links (user_id, mc_uuid, auth_source, verified_at, confirmed) VALUES ($1, $2, $3, $4, true)
			 ON CONFLICT (mc_uuid) DO NOTHING`,
			userID, mcUUID, authSource, now); err != nil {
			return "", "", "", fmt.Errorf("write account link: %w", err)
		}
	case err != nil:
		return "", "", "", err
	default:
		if PlatformRole(existingRole) != RoleUser {
			return "", "", "", ErrPlayerBindForbidden
		}
		if disabled || deleted {
			return "", "", "", ErrPlayerAccountRetired
		}
	}

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM account_link_codes WHERE code = $1`, code); err != nil {
		return "", "", "", fmt.Errorf("consume link code: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", "", "", err
	}
	return userID, mcUUID, authSource, nil
}

func (p *PGRepo) UserByMCUUID(ctx context.Context, mcUUID string) (string, error) {
	var userID string
	switch err := p.db.QueryRowContext(ctx,
		`SELECT al.user_id FROM account_links al
		   JOIN users u ON u.id = al.user_id
		  WHERE al.mc_uuid = $1 AND u.disabled = false AND u.deleted_at IS NULL`,
		mcUUID).Scan(&userID); {
	case errors.Is(err, sql.ErrNoRows):
		return "", ErrNotFound
	case err != nil:
		return "", err
	}
	return userID, nil
}

func (p *PGRepo) IsUsernameBlacklisted(ctx context.Context, mcUUID string) (bool, error) {
	var ok bool
	err := p.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM username_blacklist WHERE mc_uuid = $1)`, mcUUID).Scan(&ok)
	return ok, err
}

func (p *PGRepo) ListPlayerBlacklist(ctx context.Context) ([]BlacklistEntry, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT mc_uuid::text, username, reason, blacklisted_at
		   FROM username_blacklist ORDER BY blacklisted_at DESC, mc_uuid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BlacklistEntry{}
	for rows.Next() {
		var e BlacklistEntry
		if err := rows.Scan(&e.MCUUID, &e.Username, &e.Reason, &e.BlacklistedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (p *PGRepo) AddPlayerBlacklist(ctx context.Context, e BlacklistEntry) (bool, error) {
	var staff bool
	if err := p.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM account_links al JOIN users u ON u.id = al.user_id
		  WHERE al.mc_uuid = $1 AND u.role IN ('admin', 'owner') AND u.deleted_at IS NULL)`, e.MCUUID).Scan(&staff); err != nil {
		return false, err
	}
	if staff {
		return false, ErrConflict
	}
	res, err := p.db.ExecContext(ctx,
		`INSERT INTO username_blacklist (mc_uuid, username, reason, blacklisted_at)
		 VALUES ($1, $2, $3, $4) ON CONFLICT (mc_uuid) DO NOTHING`,
		e.MCUUID, e.Username, e.Reason, e.BlacklistedAt)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (p *PGRepo) RemovePlayerBlacklist(ctx context.Context, mcUUID string) error {
	res, err := p.db.ExecContext(ctx, `DELETE FROM username_blacklist WHERE mc_uuid = $1`, mcUUID)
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

func (p *PGRepo) ThirdPartyName(ctx context.Context, mcUUID, profileName, sourcesRevision string) (string, error) {
	var gameName string
	err := p.db.QueryRowContext(ctx,
		`SELECT game_name FROM third_party_names
		 WHERE mc_uuid = $1 AND profile_name = $2 AND sources_revision = $3`,
		mcUUID, profileName, sourcesRevision).Scan(&gameName)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return gameName, err
}

func (p *PGRepo) SaveThirdPartyName(ctx context.Context, mcUUID, profileName, gameName, sourcesRevision string) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO third_party_names AS t (mc_uuid, profile_name, game_name, sources_revision) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (mc_uuid) DO UPDATE
		   SET profile_name = EXCLUDED.profile_name, game_name = EXCLUDED.game_name,
		       sources_revision = EXCLUDED.sources_revision, decided_at = now()
		 WHERE (t.profile_name, t.game_name, t.sources_revision)
		   IS DISTINCT FROM (EXCLUDED.profile_name, EXCLUDED.game_name, EXCLUDED.sources_revision)`,
		mcUUID, profileName, gameName, sourcesRevision)
	return err
}

func (p *PGRepo) ListUserLinks(ctx context.Context, userID string) ([]LinkedAccount, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT mc_uuid::text, COALESCE(auth_source, 'mojang'), verified_at, confirmed
		 FROM account_links WHERE user_id = $1 ORDER BY verified_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LinkedAccount{}
	for rows.Next() {
		var a LinkedAccount
		if err := rows.Scan(&a.MCUUID, &a.AuthSource, &a.VerifiedAt, &a.Confirmed); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (p *PGRepo) UnlinkOwnAccount(ctx context.Context, userID, mcUUID string, on SignInSupport) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	m, err := lockSignInMethodsTx(ctx, tx, userID, on)
	if err != nil {
		return err
	}
	var mine, totalLinks int
	if err := tx.QueryRowContext(ctx,
		`SELECT count(*) FILTER (WHERE mc_uuid = $2), count(*) FROM account_links WHERE user_id = $1`,
		userID, mcUUID).Scan(&mine, &totalLinks); err != nil {
		return err
	}
	if mine == 0 {
		return ErrNotFound
	}
	// An authenticator signs in by username, which the unlink renames when it is the player's UUID.
	totpStays := m.totp && m.username != mcUUID
	if PlatformRole(m.role) == RoleUser && totalLinks == 1 && !m.email && m.passkeys == 0 && !totpStays {
		return ErrLastLoginMethod
	}

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM account_links WHERE user_id = $1 AND mc_uuid = $2`,
		userID, mcUUID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET username = 'unlinked-' || id, updated_at = now()
		  WHERE id = $1 AND username = $2`,
		userID, mcUUID); err != nil {
		return err
	}
	return tx.Commit()
}

func (p *PGRepo) UnlinkAccount(ctx context.Context, userID, mcUUID string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`DELETE FROM account_links WHERE user_id = $1 AND mc_uuid = $2`,
		userID, mcUUID)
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
	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET username = 'unlinked-' || id, updated_at = now()
		  WHERE id = $1 AND username = $2`,
		userID, mcUUID); err != nil {
		return err
	}
	return tx.Commit()
}

func (p *PGRepo) LinkAccount(ctx context.Context, userID, mcUUID, authSource string) error {
	if err := p.requireLiveUser(ctx, userID); err != nil {
		return err
	}
	var exists bool
	if err := p.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM account_links WHERE user_id = $1 AND mc_uuid = $2)`,
		userID, mcUUID).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}

	res, err := p.db.ExecContext(ctx,
		`INSERT INTO account_links (user_id, mc_uuid, auth_source, verified_at)
		 VALUES ($1, $2, $3, now())
		 ON CONFLICT (mc_uuid) DO NOTHING`,
		userID, mcUUID, authSource)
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
