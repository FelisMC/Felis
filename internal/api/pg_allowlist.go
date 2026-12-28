package api

import "context"

func (p *PGRepo) UserInAllowlist(ctx context.Context, name, userID string) (bool, error) {
	const q = `SELECT EXISTS(
		SELECT 1 FROM server_allowlist sa JOIN account_links al ON al.mc_uuid = sa.mc_uuid
		WHERE sa.server_name = $1 AND al.user_id = $2 AND sa.revoked_at IS NULL)`
	var ok bool
	err := p.db.QueryRowContext(ctx, q, name, userID).Scan(&ok)
	return ok, err
}

func (p *PGRepo) UUIDInAllowlist(ctx context.Context, name, mcUUID string) (bool, error) {
	const q = `SELECT EXISTS(
		SELECT 1 FROM server_allowlist WHERE server_name = $1 AND mc_uuid = $2 AND revoked_at IS NULL)`
	var ok bool
	err := p.db.QueryRowContext(ctx, q, name, mcUUID).Scan(&ok)
	return ok, err
}

func (p *PGRepo) ServerAllowlist(ctx context.Context, name string) ([]AllowlistEntry, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT sa.mc_uuid::text, COALESCE(al.player_name, sa.player_name, ''), COALESCE(u.username, ''), sa.added_at, sa.revoked_at IS NULL
		   FROM server_allowlist sa
		   LEFT JOIN account_links al ON al.mc_uuid = sa.mc_uuid
		   LEFT JOIN users u ON u.id = al.user_id AND u.deleted_at IS NULL
		  WHERE sa.server_name = $1
		  ORDER BY sa.added_at DESC, sa.mc_uuid`, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AllowlistEntry{}
	for rows.Next() {
		var e AllowlistEntry
		if err := rows.Scan(&e.MCUUID, &e.PlayerName, &e.Username, &e.AddedAt, &e.CanWake); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (p *PGRepo) SetAllowlistWake(ctx context.Context, name, mcUUID string, canWake bool) error {
	res, err := p.db.ExecContext(ctx,
		`UPDATE server_allowlist
		    SET revoked_at = CASE WHEN $3 THEN NULL ELSE COALESCE(revoked_at, now()) END
		  WHERE server_name = $1 AND mc_uuid = $2`, name, mcUUID, canWake)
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
