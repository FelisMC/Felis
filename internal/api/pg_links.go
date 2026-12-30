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
	return p.createLinkCode(ctx, code, mcUUID, authSource, expiresAt, false)
}

func (p *PGRepo) CreateLinkOnlyCode(ctx context.Context, code, mcUUID, authSource string, expiresAt time.Time) error {
	return p.createLinkCode(ctx, code, mcUUID, authSource, expiresAt, true)
}

func (p *PGRepo) createLinkCode(ctx context.Context, code, mcUUID, authSource string, expiresAt time.Time, linkOnly bool) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO account_link_codes (code, mc_uuid, auth_source, expires_at, link_only) VALUES ($1, $2, $3, $4, $5)`,
		code, mcUUID, authSource, expiresAt, linkOnly)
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

	if err := lockPlayerLinkTx(ctx, tx, mcUUID); err != nil {
		return "", "", err
	}
	// A disabled account keeps its link, so a lockout cannot be bypassed.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM account_links al USING users u
		  WHERE al.mc_uuid = $1 AND al.user_id <> $2 AND u.id = al.user_id
		    AND (u.deleted_at IS NOT NULL OR (`+unprovenStaffLink+`))`,
		mcUUID, userID); err != nil {
		return "", "", fmt.Errorf("release the link of another account: %w", err)
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO account_links (user_id, mc_uuid, auth_source, verified_at, confirmed) VALUES ($1, $2, $3, $4, true)
		 ON CONFLICT (mc_uuid) DO UPDATE SET auth_source = EXCLUDED.auth_source, confirmed = true
		 WHERE account_links.user_id = EXCLUDED.user_id`,
		userID, mcUUID, authSource, now)
	if err != nil {
		return "", "", fmt.Errorf("write account link: %w", err)
	}
	linked, err := res.RowsAffected()
	if err != nil {
		return "", "", err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM account_link_codes WHERE code = $1`, code); err != nil {
		return "", "", fmt.Errorf("consume link code: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	if linked == 0 {
		return "", "", ErrConflict
	}
	return mcUUID, authSource, nil
}

var (
	ErrStaffLinkUnproven = errors.New("the Minecraft account is linked to a staff account without an in-game code")
	ErrCodeLinkOnly      = errors.New("the code links a Minecraft account and signs in to no existing account")
)

// unprovenStaffLink matches a link al that no in-game code confirmed and whose account u is an active staff account.
const unprovenStaffLink = `NOT al.confirmed AND u.role IN ('admin', 'owner') AND NOT u.disabled AND u.deleted_at IS NULL`

// lockPlayerLinkTx serializes the link changes of one Minecraft account.
func lockPlayerLinkTx(ctx context.Context, tx *sql.Tx, mcUUID string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('mc-link:' || $1::text))`, mcUUID)
	return err
}

func (p *PGRepo) RedeemPlayerBindCode(ctx context.Context, newUserID, code string, notStaff bool, now time.Time) (BindRedemption, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return BindRedemption{}, err
	}
	defer tx.Rollback()

	var b BindRedemption
	var linkOnly bool
	switch err := tx.QueryRowContext(ctx,
		`SELECT mc_uuid, auth_source, link_only FROM account_link_codes WHERE code = $1 AND expires_at > $2
		 FOR UPDATE`,
		code, now).Scan(&b.MCUUID, &b.AuthSource, &linkOnly); {
	case errors.Is(err, sql.ErrNoRows):
		return BindRedemption{}, ErrLinkCodeInvalid
	case err != nil:
		return BindRedemption{}, err
	}
	if err := lockPlayerLinkTx(ctx, tx, b.MCUUID); err != nil {
		return BindRedemption{}, err
	}
	var holder, role string
	var disabled, deleted, unproven bool
	err = tx.QueryRowContext(ctx,
		`SELECT u.id, u.role::text, u.disabled, u.deleted_at IS NOT NULL, `+unprovenStaffLink+`
		   FROM account_links al JOIN users u ON u.id = al.user_id WHERE al.mc_uuid = $1`,
		b.MCUUID).Scan(&holder, &role, &disabled, &deleted, &unproven)
	free := errors.Is(err, sql.ErrNoRows) || (unproven && notStaff)
	switch {
	case free && newUserID == "":
		return BindRedemption{}, ErrPlayerNotLinked
	case free:
		b.ReplacedStaffID = holder
		b.UserID, err = createBoundPlayerTx(ctx, tx, newUserID, b.MCUUID, b.AuthSource, now)
	case err != nil:
		return BindRedemption{}, err
	case unproven:
		return BindRedemption{}, ErrStaffLinkUnproven
	case PlatformRole(role) != RoleUser:
		return BindRedemption{}, ErrPlayerBindForbidden
	case disabled || deleted:
		return BindRedemption{}, ErrPlayerAccountRetired
	case linkOnly:
		return BindRedemption{}, ErrCodeLinkOnly
	default:
		b.UserID = holder
		_, err = tx.ExecContext(ctx,
			`UPDATE account_links SET confirmed = true WHERE mc_uuid = $1 AND NOT confirmed`, b.MCUUID)
	}
	if err != nil {
		return BindRedemption{}, fmt.Errorf("link the player: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM account_link_codes WHERE code = $1`, code); err != nil {
		return BindRedemption{}, fmt.Errorf("consume link code: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return BindRedemption{}, err
	}
	return b, nil
}

// createBoundPlayerTx creates the player account of mcUUID and gives it the link, also when another account holds that link.
func createBoundPlayerTx(ctx context.Context, tx *sql.Tx, newUserID, mcUUID, authSource string, now time.Time) (string, error) {
	if _, err := tx.ExecContext(ctx, `DELETE FROM account_links WHERE mc_uuid = $1`, mcUUID); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO users (id, username, role, created_at) VALUES ($1, $2, 'user', $3)
		 ON CONFLICT (username) DO NOTHING`,
		newUserID, mcUUID, now); err != nil {
		return "", err
	}
	// An unlinked account may still hold mcUUID as username.
	var userID, role string
	var disabled, deleted bool
	if err := tx.QueryRowContext(ctx,
		`SELECT id, role::text, disabled, deleted_at IS NOT NULL FROM users WHERE username = $1`,
		mcUUID).Scan(&userID, &role, &disabled, &deleted); err != nil {
		return "", err
	}
	if PlatformRole(role) != RoleUser {
		return "", ErrPlayerBindForbidden
	}
	if disabled || deleted || userID != newUserID {
		return "", ErrPlayerAccountRetired
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO account_links (user_id, mc_uuid, auth_source, verified_at, confirmed) VALUES ($1, $2, $3, $4, true)`,
		userID, mcUUID, authSource, now)
	return userID, err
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
		  WHERE al.mc_uuid = $1 AND al.confirmed AND u.role IN ('admin', 'owner') AND u.deleted_at IS NULL)`, e.MCUUID).Scan(&staff); err != nil {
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
		`SELECT game_name FROM (
		   SELECT profile_name, game_name, sources_revision FROM third_party_names
		    WHERE mc_uuid = $1 ORDER BY decided_at DESC LIMIT 1) newest
		 WHERE profile_name = $2 AND sources_revision = $3`,
		mcUUID, profileName, sourcesRevision).Scan(&gameName)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return gameName, err
}

func (p *PGRepo) HoldsThirdPartyName(ctx context.Context, mcUUID, gameName string) (bool, error) {
	var held bool
	err := p.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM third_party_names WHERE mc_uuid = $1 AND lower(game_name) = lower($2))`,
		mcUUID, gameName).Scan(&held)
	return held, err
}

func (p *PGRepo) SaveThirdPartyName(ctx context.Context, mcUUID, profileName, gameName, sourcesRevision string) error {
	res, err := p.db.ExecContext(ctx,
		`INSERT INTO third_party_names AS t (mc_uuid, profile_name, game_name, sources_revision) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (lower(game_name)) DO UPDATE
		   SET profile_name = EXCLUDED.profile_name, game_name = EXCLUDED.game_name,
		       sources_revision = EXCLUDED.sources_revision, decided_at = now()
		 WHERE t.mc_uuid = EXCLUDED.mc_uuid`,
		mcUUID, profileName, gameName, sourcesRevision)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrConflict
	}
	return err
}

func (p *PGRepo) SavePlayerName(ctx context.Context, mcUUID, name string) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE account_links SET player_name = $2 WHERE mc_uuid = $1 AND player_name IS DISTINCT FROM $2`, mcUUID, name)
	return err
}

func (p *PGRepo) SavePlayerProfile(ctx context.Context, mcUUID, gameName, skinURL string) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO player_profiles (mc_uuid, game_name, skin_url) VALUES ($1, $2, $3)
		 ON CONFLICT (mc_uuid) DO UPDATE
		   SET game_name = EXCLUDED.game_name, skin_url = EXCLUDED.skin_url, seen_at = now()`,
		mcUUID, gameName, skinURL)
	return err
}

func (p *PGRepo) PlayerSkin(ctx context.Context, mcUUID string) (string, error) {
	var skinURL string
	err := p.db.QueryRowContext(ctx, `SELECT skin_url FROM player_profiles WHERE mc_uuid = $1`, mcUUID).Scan(&skinURL)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return skinURL, err
}

func (p *PGRepo) PlayersByName(ctx context.Context, names []string) (map[string]string, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT DISTINCT ON (n.name) n.name, p.mc_uuid::text
		   FROM unnest($1::text[]) AS n(name)
		   JOIN player_profiles p ON lower(p.game_name) = lower(n.name)
		  ORDER BY n.name, p.seen_at DESC`, names)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	players := map[string]string{}
	for rows.Next() {
		var name, mcUUID string
		if err := rows.Scan(&name, &mcUUID); err != nil {
			return nil, err
		}
		players[name] = mcUUID
	}
	return players, rows.Err()
}

// playerNameOfUser selects the in-game name of the user u, first that of the player who created the account.
const playerNameOfUser = `COALESCE((SELECT al.player_name FROM account_links al
	WHERE al.user_id = u.id AND al.player_name IS NOT NULL
	ORDER BY (al.mc_uuid::text = u.username) DESC, al.verified_at LIMIT 1), '')`

// playerUUIDOfUser selects the player playerNameOfUser names, or any linked player while none has a name.
const playerUUIDOfUser = `COALESCE((SELECT al.mc_uuid::text FROM account_links al
	WHERE al.user_id = u.id
	ORDER BY (al.player_name IS NOT NULL) DESC, (al.mc_uuid::text = u.username) DESC, al.verified_at LIMIT 1), '')`

func (p *PGRepo) ListUserLinks(ctx context.Context, userID string) ([]LinkedAccount, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT mc_uuid::text, COALESCE(player_name, ''), COALESCE(auth_source, 'mojang'), verified_at, confirmed
		 FROM account_links WHERE user_id = $1 ORDER BY verified_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LinkedAccount{}
	for rows.Next() {
		var a LinkedAccount
		if err := rows.Scan(&a.MCUUID, &a.PlayerName, &a.AuthSource, &a.VerifiedAt, &a.Confirmed); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (p *PGRepo) UnlinkOwnAccount(ctx context.Context, userID, mcUUID string, on SignInSupport, keep KeptAccess) (int, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	m, err := lockSignInMethodsTx(ctx, tx, userID, on)
	if err != nil {
		return 0, err
	}
	var mine, totalLinks int
	if err := tx.QueryRowContext(ctx,
		`SELECT count(*) FILTER (WHERE mc_uuid = $2), count(*) FROM account_links WHERE user_id = $1`,
		userID, mcUUID).Scan(&mine, &totalLinks); err != nil {
		return 0, err
	}
	if mine == 0 {
		return 0, ErrNotFound
	}
	// An authenticator signs in by username, which the unlink renames when it is the player's UUID.
	totpStays := m.totp && m.username != mcUUID
	if PlatformRole(m.role) == RoleUser && totalLinks == 1 && !m.email && m.passkeys == 0 && !totpStays {
		return 0, ErrLastLoginMethod
	}

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM account_links WHERE user_id = $1 AND mc_uuid = $2`,
		userID, mcUUID); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET username = 'unlinked-' || id, updated_at = now()
		  WHERE id = $1 AND username = $2`,
		userID, mcUUID); err != nil {
		return 0, err
	}
	ended, err := revokeOtherAccessTx(ctx, tx, userID, keep)
	if err != nil {
		return 0, err
	}
	return ended, tx.Commit()
}

func (p *PGRepo) UnlinkAccount(ctx context.Context, userID, mcUUID string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockAccountTx(ctx, tx, userID); err != nil {
		return err
	}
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
	return p.linkAccount(ctx, userID, mcUUID, authSource, `deleted_at IS NULL`)
}

func (p *PGRepo) LinkStaffAccount(ctx context.Context, userID, mcUUID, authSource string) error {
	return p.linkAccount(ctx, userID, mcUUID, authSource, `role IN ('admin', 'owner') AND NOT disabled AND deleted_at IS NULL`)
}

// linkAccount holds the account in the state that admits it until the link is written.
func (p *PGRepo) linkAccount(ctx context.Context, userID, mcUUID, authSource, admits string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var admitted int
	switch err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM users WHERE id = $1 AND `+admits+` FOR SHARE`, userID).Scan(&admitted); {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return err
	}
	if err := lockPlayerLinkTx(ctx, tx, mcUUID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO account_links (user_id, mc_uuid, auth_source, verified_at)
		 VALUES ($1, $2, $3, now())
		 ON CONFLICT (mc_uuid) DO UPDATE SET auth_source = EXCLUDED.auth_source
		 WHERE account_links.user_id = EXCLUDED.user_id`,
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
	return tx.Commit()
}
