package api

import (
	"context"
	"database/sql"
	"errors"
)

// quotaExcess lists each cap that used plus incoming would pass; storage is compared in MB.
func quotaExcess(c quotaCaps, used, incoming QuotaUsage) []QuotaExcess {
	var out []QuotaExcess
	check := func(resource string, limit sql.NullInt64, scale int64, before, added int) {
		if after := int64(before + added); limit.Valid && after > limit.Int64*scale {
			out = append(out, QuotaExcess{Resource: resource, Limit: limit.Int64 * scale, Used: int64(before), After: after})
		}
	}
	check("servers", c.MaxServers, 1, used.Servers, incoming.Servers)
	check("cpu_milli", c.MaxCPU, 1, used.CPUMilli, incoming.CPUMilli)
	check("memory_mb", c.MaxMem, 1, used.MemoryMB, incoming.MemoryMB)
	check("storage_mb", c.MaxStor, 1024, used.StorageMB, incoming.StorageMB)
	return out
}

// assignState reads the current owner and the new owner's excess.
func assignState(ctx context.Context, q rowQuerier, name, userID string, res ResourceSpec, lock rowLock) (string, []QuotaExcess, error) {
	var live bool
	if err := q.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND disabled = false AND deleted_at IS NULL)`, userID).Scan(&live); err != nil {
		return "", nil, err
	}
	if !live {
		return "", nil, ErrUnknownAssignee
	}
	var owner string
	var retiring bool
	switch err := q.QueryRowContext(ctx,
		`SELECT COALESCE(owner_id, ''), retire_requested_at IS NOT NULL OR `+removalStarted+`
		 FROM servers WHERE name = $1 AND deleted_at IS NULL`+string(lock),
		name).Scan(&owner, &retiring); {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil, ErrNotFound
	case err != nil:
		return "", nil, err
	}
	switch {
	case retiring:
		return owner, nil, ErrAssignRetiring
	case owner == userID:
		return owner, nil, ErrAlreadyOwner
	}
	caps, err := readQuota(ctx, q, userID)
	if err != nil {
		return "", nil, err
	}
	used, err := ownerUsage(ctx, q, userID, name)
	if err != nil {
		return "", nil, err
	}
	over := quotaExcess(caps, used, oneServer(res))
	if caps.MaxCPU.Valid && res.CPUMilli <= 0 && int64(used.CPUMilli) <= caps.MaxCPU.Int64 {
		milli := int64(used.CPUMilli)
		over = append(over, QuotaExcess{Resource: "cpu_milli", Limit: caps.MaxCPU.Int64, Used: milli, After: milli, Unlimited: true})
	}
	return owner, over, nil
}

func (p *PGRepo) AssignPreview(ctx context.Context, name, userID string, res ResourceSpec) (string, []QuotaExcess, error) {
	return assignState(ctx, p.db, name, userID, res, noRowLock)
}

func (p *PGRepo) AssignServer(ctx context.Context, name, userID string, expectedOwner *string, res ResourceSpec, allowOver bool) (string, []QuotaExcess, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()

	// The same per-user lock as claims keeps the quota sums and the ownership write consistent.
	switch err := lockLiveOwnerTx(ctx, tx, userID); {
	case errors.Is(err, errForbidden):
		return "", nil, ErrUnknownAssignee
	case err != nil:
		return "", nil, err
	}
	previous, over, err := assignState(ctx, tx, name, userID, res, rowLockUpdate)
	if err != nil {
		return previous, nil, err
	}
	if expectedOwner != nil && *expectedOwner != previous {
		return previous, nil, ErrConflict
	}
	if len(over) > 0 && !allowOver {
		return previous, over, ErrQuotaExceeded
	}
	if err := carryWorldTx(ctx, tx, name); err != nil {
		return "", nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE servers SET owner_id = $2, claimed_at = now(), last_active_at = now(),
		        warned_3d_at = NULL, warned_1d_at = NULL, idle_notice_at = NULL
		 WHERE name = $1`, name, userID); err != nil {
		return "", nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM server_collaborators WHERE server_name = $1`, name); err != nil {
		return "", nil, err
	}
	if err := disableServerSchedulesTx(ctx, tx, name); err != nil {
		return "", nil, err
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	return previous, over, nil
}
