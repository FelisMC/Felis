package api

import (
	"context"
	"database/sql"
	"errors"
)

func (p *PGRepo) SetServerProtected(ctx context.Context, name string, protected bool, actorID string) (withdrawn bool, err error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var was, retiring, started bool
	switch err := tx.QueryRowContext(ctx,
		`SELECT protected, retire_requested_at IS NOT NULL, `+removalStarted+`
		 FROM servers WHERE name = $1 AND deleted_at IS NULL FOR UPDATE`, name).Scan(&was, &retiring, &started); {
	case errors.Is(err, sql.ErrNoRows):
		return false, ErrNotFound
	case err != nil:
		return false, err
	}
	if protected == was {
		return false, nil
	}
	if protected && started {
		return false, ErrRemovalStarted
	}
	if protected && retiring {
		if err := withdrawRetireTx(ctx, tx, name); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE servers SET protected = $2 WHERE name = $1`, name, protected); err != nil {
		return false, err
	}
	if protected {
		if err := adoptAdminSchedulesTx(ctx, tx, name, actorID); err != nil {
			return false, err
		}
	}
	return protected && retiring, tx.Commit()
}

// adoptAdminSchedulesTx keeps schedules running whose author loses access with the protection.
func adoptAdminSchedulesTx(ctx context.Context, tx *sql.Tx, server, actorID string) error {
	_, err := tx.ExecContext(ctx,
		`UPDATE server_schedules s SET author_id = $2
		 FROM users u, servers v
		 WHERE s.server_name = $1 AND v.name = s.server_name AND u.id = s.author_id
		   AND u.role = 'admin' AND NOT u.disabled AND u.deleted_at IS NULL AND u.id IS DISTINCT FROM v.owner_id
		   AND NOT EXISTS (SELECT 1 FROM server_collaborators c
		     WHERE c.server_name = s.server_name AND c.user_id = u.id AND c.role = 'manager')`,
		server, actorID)
	return err
}

func (p *PGRepo) ServerCollaborators(ctx context.Context, name string) ([]CollaboratorRecord, error) {
	const q = `SELECT sc.server_name, sc.user_id, u.username, ` + playerNameOfUser + `, COALESCE(u.email, ''), u.role::text,
		sc.role, COALESCE(sc.granted_by, ''), sc.created_at, sc.updated_at
		FROM server_collaborators sc
		JOIN users u ON u.id = sc.user_id
		WHERE sc.server_name = $1 AND u.deleted_at IS NULL
		ORDER BY sc.created_at ASC, u.username ASC`
	rows, err := p.db.QueryContext(ctx, q, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CollaboratorRecord{}
	for rows.Next() {
		var r CollaboratorRecord
		if err := rows.Scan(&r.ServerName, &r.UserID, &r.Username, &r.PlayerName, &r.Email, &r.UserRole,
			&r.Role, &r.GrantedBy, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *PGRepo) CollaboratorCandidates(ctx context.Context, server, query string, limit int) ([]CollaboratorCandidate, error) {
	if limit <= 0 {
		limit = 100
	}
	const q = `SELECT u.id, u.username, ` + playerNameOfUser + `, COALESCE(u.email, ''), u.role::text
		FROM users u
		WHERE u.deleted_at IS NULL AND NOT u.disabled AND u.role <> 'owner'
		  AND (u.username ILIKE $2 OR lower(u.email) = lower($4)
		    OR EXISTS (SELECT 1 FROM account_links al WHERE al.user_id = u.id AND al.player_name ILIKE $2))
		  AND NOT EXISTS (SELECT 1 FROM server_collaborators sc WHERE sc.server_name = $1 AND sc.user_id = u.id)
		  AND NOT EXISTS (SELECT 1 FROM servers s WHERE s.name = $1 AND s.owner_id = u.id)
		ORDER BY (u.role = 'admin') DESC, u.username ASC
		LIMIT $3`
	rows, err := p.db.QueryContext(ctx, q, server, "%"+likeEscaper.Replace(query)+"%", limit, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CollaboratorCandidate{}
	for rows.Next() {
		var c CollaboratorCandidate
		if err := rows.Scan(&c.ID, &c.Username, &c.PlayerName, &c.Email, &c.Role); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (p *PGRepo) UserCollaboratorRole(ctx context.Context, name, userID string) (string, error) {
	var role string
	err := p.db.QueryRowContext(ctx,
		`SELECT sc.role FROM server_collaborators sc
		 JOIN servers s ON s.name = sc.server_name
		 WHERE sc.server_name = $1 AND sc.user_id = $2 AND s.deleted_at IS NULL`,
		name, userID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return role, err
}

func (p *PGRepo) UserCollaboratorRoles(ctx context.Context, userID string) (map[string]string, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT sc.server_name, sc.role FROM server_collaborators sc
		 JOIN servers s ON s.name = sc.server_name
		 WHERE sc.user_id = $1 AND s.deleted_at IS NULL`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var name, role string
		if err := rows.Scan(&name, &role); err != nil {
			return nil, err
		}
		out[name] = role
	}
	return out, rows.Err()
}

// HasAnyCollaboratorAccess reports whether the user owns or collaborates on a live server.
func (p *PGRepo) HasAnyCollaboratorAccess(ctx context.Context, userID string) (bool, error) {
	var ok bool
	err := p.db.QueryRowContext(ctx,
		`SELECT EXISTS(
			SELECT 1 FROM server_collaborators sc
			JOIN servers s ON s.name = sc.server_name
			WHERE sc.user_id = $1 AND s.deleted_at IS NULL
		) OR EXISTS(SELECT 1 FROM servers WHERE owner_id = $1 AND deleted_at IS NULL)`, userID).Scan(&ok)
	return ok, err
}

func (p *PGRepo) UpsertServerCollaborator(ctx context.Context, name, ownerID, userID, role, grantedBy string) (*CollaboratorRecord, error) {
	return p.writeCollaborator(ctx, name, ownerID, userID,
		`INSERT INTO server_collaborators (server_name, user_id, role, granted_by)
		 VALUES ($1, $2, $3, NULLIF($4, ''))
		 ON CONFLICT (server_name, user_id)
		 DO UPDATE SET role = EXCLUDED.role, granted_by = EXCLUDED.granted_by, updated_at = now()`,
		role, grantedBy)
}

func (p *PGRepo) ChangeCollaboratorRole(ctx context.Context, name, ownerID, userID, from, role, grantedBy string) (*CollaboratorRecord, error) {
	rec, err := p.writeCollaborator(ctx, name, ownerID, userID,
		`UPDATE server_collaborators SET role = $3, granted_by = NULLIF($4, ''), updated_at = now()
		 WHERE server_name = $1 AND user_id = $2 AND role IN ($3, $5)`,
		role, grantedBy, from)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrCollaboratorChanged
	}
	return rec, err
}

// writeCollaborator runs write, whose $1 and $2 are the server and the user, and returns sql.ErrNoRows when it wrote no row.
func (p *PGRepo) writeCollaborator(ctx context.Context, name, ownerID, userID, write string, args ...any) (*CollaboratorRecord, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var rec CollaboratorRecord
	switch err := tx.QueryRowContext(ctx,
		`SELECT username, COALESCE(email, ''), role::text FROM users
		 WHERE id = $1 AND NOT disabled AND deleted_at IS NULL FOR SHARE`, userID).
		Scan(&rec.Username, &rec.Email, &rec.UserRole); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, errUnknownCollaborator
	case err != nil:
		return nil, err
	}
	if err := requireServerOwnerTx(ctx, tx, name, ownerID); err != nil {
		return nil, err
	}
	const returning = ` RETURNING server_name, user_id, role, COALESCE(granted_by, ''), created_at, updated_at`
	if err := tx.QueryRowContext(ctx, write+returning, append([]any{name, userID}, args...)...).Scan(
		&rec.ServerName, &rec.UserID, &rec.Role, &rec.GrantedBy, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
		return nil, err
	}
	if err := disableStrandedSchedulesTx(ctx, tx, userID); err != nil {
		return nil, err
	}
	return &rec, tx.Commit()
}

// requireServerOwnerTx keeps the server's owner unchanged until the transaction ends.
func requireServerOwnerTx(ctx context.Context, tx *sql.Tx, name, ownerID string) error {
	var owner string
	err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(owner_id, '') FROM servers WHERE name = $1 AND deleted_at IS NULL FOR SHARE`, name).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err == nil && owner != ownerID {
		return ErrConflict
	}
	return err
}

func (p *PGRepo) DeleteServerCollaborator(ctx context.Context, name, userID string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx,
		`DELETE FROM server_collaborators WHERE server_name = $1 AND user_id = $2`,
		name, userID)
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
	if err := disableStrandedSchedulesTx(ctx, tx, userID); err != nil {
		return err
	}
	return tx.Commit()
}
