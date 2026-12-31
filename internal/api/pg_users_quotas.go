package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

// staffSignInMethod is the SQL condition under which the staff account u has a sign-in method.
const staffSignInMethod = `(u.email_verified
	OR EXISTS (SELECT 1 FROM webauthn_credentials c WHERE c.user_id = u.id)
	OR EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = u.id AND NOT t.pending)
	OR (u.role = 'owner' AND COALESCE(u.owner_password_hash, '') <> ''))`

// CompleteOwnerSetup creates the first owner and setup token; an owner with an existing login factor causes ErrConflict.
func (p *PGRepo) CompleteOwnerSetup(ctx context.Context, newUserID string, now time.Time,
	tokenHash string, tokenExpiresAt time.Time) (string, string, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()

	// Serializes first-run creation and link renewal even when no user row exists to lock.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('felis.owner_setup'))`); err != nil {
		return "", "", err
	}
	userID, username := newUserID, "owner"
	var onboarded bool
	err = tx.QueryRowContext(ctx,
		`SELECT u.id, u.username, `+staffSignInMethod+`
		 FROM users u WHERE u.role IN ('owner', 'admin') AND u.deleted_at IS NULL
		 ORDER BY (u.role = 'owner') DESC, u.created_at, u.id LIMIT 1 FOR UPDATE`,
	).Scan(&userID, &username, &onboarded)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO users (id, username, role, created_at) VALUES ($1, $2, 'owner', $3)`,
			newUserID, username, now); err != nil {
			return "", "", fmt.Errorf("create owner: %w", err)
		}
	case err != nil:
		return "", "", err
	case onboarded:
		return userID, username, ErrConflict
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO platform_settings (key, value, updated_at) VALUES ($1, $2::jsonb, $3)
		 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at`,
		LocalAuthEnabledKey, "true", now); err != nil {
		return "", "", fmt.Errorf("enable local auth: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM setup_tokens WHERE user_id = $1`, userID); err != nil {
		return "", "", err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO setup_tokens (token_hash, user_id, expires_at, created_at) VALUES ($1, $2, $3, $4)`,
		tokenHash, userID, tokenExpiresAt, now); err != nil {
		return "", "", fmt.Errorf("mint setup token: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	return userID, username, nil
}

// UserByUsername ignores case, and an exact match wins among older accounts whose names differ only in case.
func (p *PGRepo) UserByUsername(ctx context.Context, username string) (*StaffUser, error) {
	const q = `SELECT id, username, COALESCE(email, ''), role::text, email_verified
		FROM users WHERE lower(username) = lower($1) AND disabled = false AND deleted_at IS NULL
		ORDER BY (username = $1) DESC, created_at LIMIT 1`
	var u StaffUser
	switch err := p.db.QueryRowContext(ctx, q, username).Scan(
		&u.ID, &u.Username, &u.Email, &u.Role, &u.EmailVerified); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	return &u, nil
}

func (p *PGRepo) AdminExists(ctx context.Context) (bool, error) {
	const q = `SELECT 1 FROM users WHERE role IN ('admin', 'owner') LIMIT 1`
	var one int
	switch err := p.db.QueryRowContext(ctx, q).Scan(&one); {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	}
	return true, nil
}

// SignInConfigured reports whether a regular user exists or a staff account has a sign-in method or a linked Minecraft account.
func (p *PGRepo) SignInConfigured(ctx context.Context) (bool, error) {
	var configured bool
	err := p.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM users u WHERE u.deleted_at IS NULL AND (u.role = 'user' OR `+staffSignInMethod+`
		   OR EXISTS (SELECT 1 FROM account_links l WHERE l.user_id = u.id)))`).Scan(&configured)
	return configured, err
}

func (p *PGRepo) UserByID(ctx context.Context, id string) (*StaffUser, error) {
	const q = `SELECT id, username, COALESCE(email, ''), role::text, email_verified
		FROM users WHERE id = $1`
	var u StaffUser
	switch err := p.db.QueryRowContext(ctx, q, id).Scan(
		&u.ID, &u.Username, &u.Email, &u.Role, &u.EmailVerified); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	return &u, nil
}

func (p *PGRepo) SetupTokenUser(ctx context.Context, tokenHash string, now time.Time) (*StaffUser, error) {
	const q = `SELECT u.id, u.username, COALESCE(u.email, ''), u.role::text, u.email_verified
		FROM setup_tokens st JOIN users u ON u.id = st.user_id
		WHERE st.token_hash = $1 AND st.consumed_at IS NULL AND st.expires_at > $2 AND st.created_at - interval '1 hour' <= $2
		  AND u.disabled = false AND u.deleted_at IS NULL`
	var u StaffUser
	switch err := p.db.QueryRowContext(ctx, q, tokenHash, now).Scan(
		&u.ID, &u.Username, &u.Email, &u.Role, &u.EmailVerified); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	return &u, nil
}

// revokeUserAccessTx deletes sign-in links first so that a link being redeemed at the same moment leaves no live session.
func revokeUserAccessTx(ctx context.Context, tx *sql.Tx, userID string) error {
	for _, stmt := range []string{
		`DELETE FROM setup_tokens WHERE user_id = $1`,
		`UPDATE sessions SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`,
		`UPDATE api_tokens SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`,
		`UPDATE trusted_devices SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`,
		`DELETE FROM account_migrations WHERE source_user_id = $1 AND state <> 'redeemed'`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, userID); err != nil {
			return err
		}
	}
	return nil
}

// UpsertOwner resets the Owner: it revokes all existing access and leaves a new email unverified.
func (p *PGRepo) UpsertOwner(ctx context.Context, id, username, email string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockOwnerPasswordTx(ctx, tx); err != nil {
		return err
	}
	var ownerID string
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO users (id, username, email, role) VALUES ($1, $2, NULLIF($3, ''), 'owner')
		 ON CONFLICT (username) DO UPDATE SET email = COALESCE(EXCLUDED.email, users.email), role = 'owner', owner_password_hash = NULL, disabled = false, deleted_at = NULL,
		   email_verified = users.email_verified AND (EXCLUDED.email IS NULL OR lower(users.email) = lower(EXCLUDED.email))
		 RETURNING id`,
		id, username, email).Scan(&ownerID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_totp WHERE user_id = $1`, ownerID); err != nil {
		return err
	}
	if err := revokeUserAccessTx(ctx, tx, ownerID); err != nil {
		return err
	}
	if err := writeOwnerPasswordFallbackFlag(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// OwnerUsername returns the single active owner or an empty string, preventing a second owner from being created.
func (p *PGRepo) OwnerUsername(ctx context.Context) (string, error) {
	var name string
	switch err := p.db.QueryRowContext(ctx,
		`SELECT username FROM users WHERE role = 'owner' AND deleted_at IS NULL ORDER BY created_at LIMIT 1`).Scan(&name); {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil
	case err != nil:
		return "", err
	default:
		return name, nil
	}
}

func (p *PGRepo) InsertOperator(ctx context.Context, id, username, email string) error {
	res, err := p.db.ExecContext(ctx,
		`INSERT INTO users (id, username, email, role)
		 SELECT $1::text, $2::text, NULLIF($3::text, ''), 'admin'::user_role
		 WHERE NOT EXISTS (SELECT 1 FROM users WHERE lower(username) = lower($2::text))`,
		id, username, email)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrConflict
		}
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrConflict
	}
	return err
}

func (p *PGRepo) ListUsers(ctx context.Context, opts ListUsersOpts) ([]UserView, int, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 100)
	offset := opts.Offset
	if offset < 0 {
		offset = 0
	}

	where := ` WHERE u.deleted_at IS NULL`
	var args []any
	argn := 0

	if opts.Query != "" {
		argn++
		where += fmt.Sprintf(` AND (u.username ILIKE $%[1]d OR u.email ILIKE $%[1]d OR EXISTS (SELECT 1 FROM account_links al
			WHERE al.user_id = u.id AND (al.player_name ILIKE $%[1]d OR al.mc_uuid::text ILIKE $%[1]d)))`, argn)
		args = append(args, "%"+likeEscaper.Replace(opts.Query)+"%")
	}
	if opts.Role != "" {
		argn++
		where += fmt.Sprintf(` AND u.role::text = $%d`, argn)
		args = append(args, opts.Role)
	}
	switch opts.Hidden {
	case "true":
		where += ` AND u.disabled = true`
	case "false":
		where += ` AND u.disabled = false`
	}

	var total int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM users u`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	q := `SELECT u.id, u.username, COALESCE(u.email, ''), u.role::text,
		u.disabled, u.email_verified,
		u.created_at, u.updated_at,
		COALESCE((SELECT count(*) FROM servers s WHERE s.owner_id = u.id AND s.deleted_at IS NULL), 0),
		` + playerNameOfUser + `, ` + playerUUIDOfUser + `
	  FROM users u` + where
	argn++
	q += fmt.Sprintf(` ORDER BY u.created_at DESC, u.id LIMIT $%d OFFSET $%d`, argn, argn+1)
	args = append(args, limit, offset)

	rows, err := p.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []UserView
	for rows.Next() {
		var v UserView
		if err := rows.Scan(&v.ID, &v.Username, &v.Email, &v.Role,
			&v.Disabled, &v.EmailVerified,
			&v.CreatedAt, &v.UpdatedAt, &v.ServerCount, &v.PlayerName, &v.MCUUID); err != nil {
			return nil, 0, err
		}
		out = append(out, v)
	}
	return out, total, rows.Err()
}

func (p *PGRepo) UserDetail(ctx context.Context, userID string) (*UserDetail, error) {
	const q = `SELECT u.id, u.username, COALESCE(u.email, ''), u.role::text,
		u.disabled, u.email_verified,
		u.created_at, u.updated_at, u.deleted_at,
		COALESCE((SELECT count(*) FROM servers s WHERE s.owner_id = u.id AND s.deleted_at IS NULL), 0),
		` + playerNameOfUser + `, ` + playerUUIDOfUser + `
	  FROM users u WHERE u.id = $1`
	var d UserDetail
	switch err := p.db.QueryRowContext(ctx, q, userID).Scan(
		&d.ID, &d.Username, &d.Email, &d.Role,
		&d.Disabled, &d.EmailVerified,
		&d.CreatedAt, &d.UpdatedAt, &d.DeletedAt, &d.ServerCount, &d.PlayerName, &d.MCUUID); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}

	links, err := p.ListUserLinks(ctx, userID)
	if err != nil {
		return nil, err
	}
	d.LinkedAccounts = links
	return &d, nil
}

func (p *PGRepo) CreateUser(ctx context.Context, input CreateUserInput, _ string) (*UserView, error) {
	const q = `INSERT INTO users (id, username, email, role)
		SELECT gen_random_uuid()::text, $1::text, NULLIF($2::text, ''), $3::user_role
		WHERE NOT EXISTS (SELECT 1 FROM users WHERE lower(username) = lower($1::text))
		ON CONFLICT (username) DO NOTHING
		RETURNING id, username, COALESCE(email, ''), role::text, disabled, email_verified,
			created_at, updated_at, 0`
	var v UserView
	switch err := p.db.QueryRowContext(ctx, q,
		input.Username, input.Email, input.Role).Scan(
		&v.ID, &v.Username, &v.Email, &v.Role,
		&v.Disabled, &v.EmailVerified,
		&v.CreatedAt, &v.UpdatedAt, &v.ServerCount); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrConflict
	case err != nil:
		return nil, err
	}
	return &v, nil
}

func (p *PGRepo) UpdateUser(ctx context.Context, userID string, patch UpdateUserInput, _ string) (*UserView, error) {
	if patch.Username == nil && patch.Email == nil && patch.Role == nil {
		return p.userView(ctx, userID)
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var prevRole, prevUsername string
	switch err := tx.QueryRowContext(ctx,
		`SELECT role::text, username FROM users WHERE id = $1 AND deleted_at IS NULL FOR NO KEY UPDATE`,
		userID).Scan(&prevRole, &prevUsername); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	if patch.Username != nil && *patch.Username != prevUsername {
		if err := requireFreeUsernameTx(ctx, tx, *patch.Username, userID); err != nil {
			return nil, err
		}
	}

	var sets []string
	var args []any
	argn := 0
	if patch.Username != nil {
		argn++
		sets = append(sets, fmt.Sprintf("username = $%d", argn))
		args = append(args, *patch.Username)
	}
	if patch.Email != nil {
		argn++
		// A changed address drops email_verified; only VerifyEmailOTP may assert it.
		sets = append(sets,
			fmt.Sprintf("email = NULLIF($%d, '')", argn),
			fmt.Sprintf("email_verified = (email_verified AND email IS NOT DISTINCT FROM NULLIF($%d, ''))", argn))
		args = append(args, *patch.Email)
	}
	if patch.Role != nil {
		argn++
		sets = append(sets, fmt.Sprintf("role = $%d::user_role", argn))
		args = append(args, *patch.Role)
	}
	argn++
	args = append(args, userID)

	q := "UPDATE users SET " + strings.Join(sets, ", ")
	q += fmt.Sprintf(` WHERE id = $%d AND deleted_at IS NULL`, argn)
	q += ` RETURNING id, username, COALESCE(email, ''), role::text, disabled,
		email_verified, created_at, updated_at,
		(SELECT count(*) FROM servers WHERE owner_id = users.id AND deleted_at IS NULL)`
	var v UserView
	switch err := tx.QueryRowContext(ctx, q, args...).Scan(
		&v.ID, &v.Username, &v.Email, &v.Role,
		&v.Disabled, &v.EmailVerified,
		&v.CreatedAt, &v.UpdatedAt, &v.ServerCount); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		if isUniqueViolation(err) {
			return nil, ErrConflict
		}
		return nil, err
	}
	if patch.Role != nil && *patch.Role != prevRole {
		if err := revokeUserAccessTx(ctx, tx, userID); err != nil {
			return nil, err
		}
		if !isOwnerRole(*patch.Role) {
			if _, err := tx.ExecContext(ctx,
				`UPDATE users SET owner_password_hash = NULL WHERE id = $1`, userID); err != nil {
				return nil, err
			}
		}
		if !staffRole(*patch.Role) {
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM account_links WHERE user_id = $1 AND NOT confirmed`, userID); err != nil {
				return nil, err
			}
		}
		if err := disableStrandedSchedulesTx(ctx, tx, userID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &v, nil
}

func requireFreeUsernameTx(ctx context.Context, tx *sql.Tx, username, exceptID string) error {
	var taken bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM users WHERE lower(username) = lower($1) AND id <> $2)`,
		username, exceptID).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return ErrConflict
	}
	return nil
}

func (p *PGRepo) userView(ctx context.Context, userID string) (*UserView, error) {
	const q = `SELECT id, username, COALESCE(email, ''), role::text, disabled,
		email_verified, created_at, updated_at,
		(SELECT count(*) FROM servers WHERE owner_id = users.id AND deleted_at IS NULL)
		FROM users WHERE id = $1 AND deleted_at IS NULL`
	var v UserView
	switch err := p.db.QueryRowContext(ctx, q, userID).Scan(
		&v.ID, &v.Username, &v.Email, &v.Role,
		&v.Disabled, &v.EmailVerified,
		&v.CreatedAt, &v.UpdatedAt, &v.ServerCount); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	return &v, nil
}

func lockOwnedServerNamesTx(ctx context.Context, tx *sql.Tx, userID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name FROM servers WHERE owner_id = $1 AND deleted_at IS NULL ORDER BY name FOR UPDATE`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var servers []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		servers = append(servers, name)
	}
	return servers, rows.Err()
}

// lockLiveOwnerTx serializes the ownership changes of one account and keeps it from being disabled or deleted meanwhile.
func lockLiveOwnerTx(ctx context.Context, tx *sql.Tx, userID string) error {
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, userID); err != nil {
		return err
	}
	var live int
	err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM users WHERE id = $1 AND NOT disabled AND deleted_at IS NULL FOR SHARE`, userID).Scan(&live)
	if errors.Is(err, sql.ErrNoRows) {
		return errForbidden
	}
	return err
}

func (p *PGRepo) DeleteUser(ctx context.Context, userID, _ string, takeDown func(context.Context, string) error) error {
	servers, err := p.closeAccount(ctx, userID)
	if err != nil {
		return err
	}
	// The answer has to arrive before the panel gives up waiting for it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	for _, name := range servers {
		if err := p.takeDownRetired(ctx, name, userID, takeDown); err != nil {
			log.Printf("api: stop %s of a deleted account; the cleanup job repeats it: %v", name, err)
		}
	}
	return nil
}

// takeDownRetired holds the server's row lock, so that a claim, a port change or a cancelled retirement waits for takeDown.
func (p *PGRepo) takeDownRetired(ctx context.Context, name, ownerID string, takeDown func(context.Context, string) error) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var held int
	err = tx.QueryRowContext(ctx,
		`SELECT 1 FROM servers
		 WHERE name = $1 AND owner_id = $2 AND deleted_at IS NULL AND retire_requested_at IS NOT NULL FOR UPDATE`,
		name, ownerID).Scan(&held)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return takeDown(ctx, name)
}

// closeAccount deletes the account, retires its servers and returns their names.
func (p *PGRepo) closeAccount(ctx context.Context, userID string) ([]string, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, userID); err != nil {
		return nil, err
	}
	var id string
	switch err := tx.QueryRowContext(ctx,
		`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR NO KEY UPDATE`, userID).Scan(&id); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	servers, err := lockOwnedServerNamesTx(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	var protected sql.NullString
	if err := tx.QueryRowContext(ctx,
		`SELECT string_agg(name, ', ' ORDER BY name) FROM servers WHERE owner_id = $1 AND deleted_at IS NULL AND protected`,
		userID).Scan(&protected); err != nil {
		return nil, err
	}
	if protected.Valid {
		return nil, newError(http.StatusConflict, "owns_protected_servers",
			"the account owns protected servers (%s); transfer them or turn their protection off first", protected.String)
	}

	if _, err := tx.ExecContext(ctx,
		`WITH retiring AS (
		   UPDATE servers
		   SET retire_requested_at = COALESCE(retire_requested_at, now()), retire_delete = retire_delete OR program
		   WHERE owner_id = $1 AND deleted_at IS NULL
		   RETURNING name)
		 DELETE FROM server_allowlist WHERE server_name IN (SELECT name FROM retiring)`,
		userID); err != nil {
		return nil, err
	}
	// Every transaction locks collaborators before schedules.
	if _, err := tx.ExecContext(ctx, `DELETE FROM server_collaborators WHERE user_id = $1`, userID); err != nil {
		return nil, err
	}
	for _, name := range servers {
		if err := disableServerSchedulesTx(ctx, tx, name); err != nil {
			return nil, err
		}
	}
	if err := disableAuthoredSchedulesTx(ctx, tx, userID); err != nil {
		return nil, err
	}

	if err := revokeUserAccessTx(ctx, tx, userID); err != nil {
		return nil, err
	}
	cleanupStmts := []string{
		`DELETE FROM webauthn_credentials WHERE user_id = $1`,
		`DELETE FROM user_totp WHERE user_id = $1`,
		`DELETE FROM account_links WHERE user_id = $1`,
		`UPDATE users SET disabled = true, deleted_at = now(), email_verified = false WHERE id = $1`,
	}
	for _, stmt := range cleanupStmts {
		if _, err := tx.ExecContext(ctx, stmt, userID); err != nil {
			return nil, err
		}
	}
	return servers, tx.Commit()
}

func (p *PGRepo) SetUserDisabled(ctx context.Context, userID string, disabled bool) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`UPDATE users SET disabled = $2 WHERE id = $1 AND deleted_at IS NULL`, userID, disabled)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}

	if disabled {
		if err := revokeUserAccessTx(ctx, tx, userID); err != nil {
			return err
		}
		if err := disableStrandedSchedulesTx(ctx, tx, userID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (p *PGRepo) GetQuotas(ctx context.Context, userID string) (*QuotaView, error) {
	if err := p.requireLiveUser(ctx, userID); err != nil {
		return nil, err
	}
	return readQuotaView(ctx, p.db, userID)
}

func readQuotaView(ctx context.Context, q rowQuerier, userID string) (*QuotaView, error) {
	v := QuotaView{UserID: userID, Custom: true}
	switch err := q.QueryRowContext(ctx,
		`SELECT max_servers, max_cpu_milli, max_memory_mb, max_storage_gb FROM quotas WHERE user_id = $1`, userID).Scan(
		&v.MaxServers, &v.MaxCPUMilli, &v.MaxMemoryMB, &v.MaxStorageGB); {
	case errors.Is(err, sql.ErrNoRows):
		v.Custom = false
	case err != nil:
		return nil, err
	}
	v.Revision = revisionOf(v)
	return &v, nil
}

func (p *PGRepo) requireLiveUser(ctx context.Context, userID string) error {
	var ok bool
	if err := p.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM users WHERE id = $1 AND deleted_at IS NULL)`,
		userID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

// lockQuotasTx serializes the quota changes of a live account; ErrConflict means that a non-empty revision is outdated.
func lockQuotasTx(ctx context.Context, tx *sql.Tx, userID, revision string) error {
	var live int
	switch err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM users WHERE id = $1 AND deleted_at IS NULL FOR NO KEY UPDATE`, userID).Scan(&live); {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return err
	}
	if revision == "" {
		return nil
	}
	stored, err := readQuotaView(ctx, tx, userID)
	if err != nil {
		return err
	}
	if stored.Revision != revision {
		return ErrConflict
	}
	return nil
}

func (p *PGRepo) SetQuotas(ctx context.Context, userID string, qi QuotaInput, setBy string) (*QuotaView, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if err := lockQuotasTx(ctx, tx, userID, qi.Revision); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO quotas (user_id, updated_by, max_servers, max_cpu_milli, max_memory_mb, max_storage_gb)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (user_id) DO UPDATE SET updated_by = EXCLUDED.updated_by,
		   max_servers = EXCLUDED.max_servers, max_cpu_milli = EXCLUDED.max_cpu_milli,
		   max_memory_mb = EXCLUDED.max_memory_mb, max_storage_gb = EXCLUDED.max_storage_gb`,
		userID, setBy, qi.MaxServers, qi.MaxCPUMilli, qi.MaxMemoryMB, qi.MaxStorageGB); err != nil {
		return nil, err
	}
	v, err := readQuotaView(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	return v, tx.Commit()
}

func (p *PGRepo) ClearQuotas(ctx context.Context, userID, revision string) (*QuotaView, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if err := lockQuotasTx(ctx, tx, userID, revision); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM quotas WHERE user_id = $1`, userID); err != nil {
		return nil, err
	}
	v, err := readQuotaView(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	return v, tx.Commit()
}

func (p *PGRepo) UserByEmail(ctx context.Context, email string) (*StaffUser, error) {
	// Case-insensitive verified-email lookup excludes disabled and deleted accounts to prevent sign-in after retirement.
	const q = `SELECT id, username, COALESCE(email, ''), role::text, email_verified
		FROM users WHERE lower(email) = lower($1) AND email_verified = true
		  AND disabled = false AND deleted_at IS NULL`
	var u StaffUser
	switch err := p.db.QueryRowContext(ctx, q, email).Scan(
		&u.ID, &u.Username, &u.Email, &u.Role, &u.EmailVerified); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	return &u, nil
}
