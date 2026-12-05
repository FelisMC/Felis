package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

func (p *PGRepo) ServerBySubdomain(ctx context.Context, subdomain string) (*ServerRecord, error) {
	const q = `SELECT s.name, sa.subdomain, COALESCE(s.owner_id, ''), s.protected, COALESCE(s.cached_phase, ''),
		s.retire_requested_at, s.retire_delete
		FROM server_aliases sa JOIN servers s ON s.name = sa.server_name
		WHERE sa.subdomain = $1 AND s.deleted_at IS NULL`
	var r ServerRecord
	var retireAt sql.NullTime
	var retireDelete bool
	switch err := p.db.QueryRowContext(ctx, q, subdomain).Scan(&r.Name, &r.Subdomain, &r.OwnerID, &r.Protected, &r.CachedPhase, &retireAt, &retireDelete); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	r.Retire = retireState(retireAt, retireDelete)
	return &r, nil
}

func (p *PGRepo) ServerByName(ctx context.Context, name string) (*ServerRecord, error) {
	const q = `SELECT s.name, COALESCE(sa.subdomain, ''), COALESCE(s.owner_id, ''), s.protected, s.claimed_at, COALESCE(s.cached_phase, ''),
		s.retire_requested_at, s.retire_delete, to_jsonb(s.tags)
		FROM servers s LEFT JOIN server_aliases sa ON sa.server_name = s.name
		WHERE s.name = $1 AND s.deleted_at IS NULL`
	var r ServerRecord
	var claimedAt, retireAt sql.NullTime
	var retireDelete bool
	var rawTags []byte
	switch err := p.db.QueryRowContext(ctx, q, name).Scan(&r.Name, &r.Subdomain, &r.OwnerID, &r.Protected, &claimedAt, &r.CachedPhase, &retireAt, &retireDelete, &rawTags); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	tags, err := decodeServerTags(rawTags)
	if err != nil {
		return nil, err
	}
	if claimedAt.Valid {
		t := claimedAt.Time
		r.ClaimedAt = &t
	}
	r.Retire = retireState(retireAt, retireDelete)
	r.Tags = tags
	return &r, nil
}

func retireState(at sql.NullTime, deleteServer bool) *RetireState {
	if !at.Valid {
		return nil
	}
	return &RetireState{RequestedAt: at.Time, Delete: deleteServer}
}

// QuotaCheck is advisory; ClaimServer and ResizeServer repeat the check under the user's lock.
func (p *PGRepo) QuotaCheck(ctx context.Context, userID string, excludeName string, incoming ResourceSpec) (bool, error) {
	return quotaFits(ctx, p.db, userID, excludeName, incoming)
}

func quotaFits(ctx context.Context, q rowQuerier, userID, excludeName string, incoming ResourceSpec) (bool, error) {
	caps, err := readQuota(ctx, q, userID)
	if err != nil {
		return false, err
	}
	if caps.Source == "" {
		return true, nil
	}
	return ownerQuotaFits(ctx, q, userID, excludeName, caps, incoming)
}

func ownerQuotaFits(ctx context.Context, q rowQuerier, userID, excludeName string, caps quotaCaps, incoming ResourceSpec) (bool, error) {
	var count, cpuSum, memSum, storSum int64
	if err := q.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(cached_cpu_milli), 0), COALESCE(SUM(cached_memory_mb), 0), COALESCE(SUM(cached_storage_mb), 0)
		 FROM servers WHERE owner_id = $1 AND deleted_at IS NULL AND name != $2`,
		userID, excludeName).Scan(&count, &cpuSum, &memSum, &storSum); err != nil {
		return false, err
	}

	return quotaAllows(caps.MaxServers, caps.MaxCPU, caps.MaxMem, caps.MaxStor, count, cpuSum, memSum, storSum, 1, incoming), nil
}

func (p *PGRepo) UpdateServerResources(ctx context.Context, name string, cpuMilli, memoryMB, storageMB int) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE servers SET cached_cpu_milli = $2, cached_memory_mb = $3, cached_storage_mb = $4 WHERE name = $1 AND deleted_at IS NULL`,
		name, cpuMilli, memoryMB, storageMB)
	return err
}

func (p *PGRepo) UpdateUnownedServerResources(ctx context.Context, name string, cpuMilli, memoryMB, storageMB int) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE servers SET cached_cpu_milli = $2, cached_memory_mb = $3, cached_storage_mb = $4 WHERE name = $1 AND owner_id IS NULL AND deleted_at IS NULL`,
		name, cpuMilli, memoryMB, storageMB)
	return err
}

func cpuLimitExpanded(prev, to int) bool {
	if prev == 0 {
		return false
	}
	return to == 0 || to > prev
}

func resizeGrowsAny(prev, to ResourceSpec) bool {
	return to.CPUMilli > prev.CPUMilli ||
		cpuLimitExpanded(prev.CPUMilli, to.CPUMilli) ||
		to.MemoryMB > prev.MemoryMB ||
		to.StorageMB > prev.StorageMB
}

// resizeExpandsWithoutQuota allows tightening an uncapped server (0 -> positive) while blocking clears or growth.
func resizeExpandsWithoutQuota(prev, to ResourceSpec) bool {
	return cpuLimitExpanded(prev.CPUMilli, to.CPUMilli) ||
		to.MemoryMB > prev.MemoryMB ||
		to.StorageMB > prev.StorageMB
}

func validResizePolicy(policy ResizePolicy) error {
	switch policy {
	case ResizePolicyStandard, ResizePolicyAdmin:
		return nil
	default:
		return fmt.Errorf("unknown resize policy %d", policy)
	}
}

func resizeNeedsCPU(caps quotaCaps, prev, to ResourceSpec, policy ResizePolicy) (bool, error) {
	switch policy {
	case ResizePolicyStandard:
		return caps.MaxCPU.Valid && to.CPUMilli <= 0 && resizeGrowsAny(prev, to), nil
	case ResizePolicyAdmin:
		return caps.MaxCPU.Valid && prev.CPUMilli > 0 && to.CPUMilli <= 0, nil
	default:
		return false, fmt.Errorf("unknown resize policy %d", policy)
	}
}

func authorizeLockedResize(ctx context.Context, tx *sql.Tx, owner sql.NullString, name string, prev, to ResourceSpec, policy ResizePolicy) error {
	if !owner.Valid {
		switch policy {
		case ResizePolicyAdmin:
			return nil
		case ResizePolicyStandard:
			return ErrQuotaExceeded
		default:
			return fmt.Errorf("unknown resize policy %d", policy)
		}
	}
	caps, err := readQuota(ctx, tx, owner.String)
	if err != nil {
		return err
	}
	if caps.Source == "" {
		switch policy {
		case ResizePolicyAdmin:
			return nil
		case ResizePolicyStandard:
			if resizeExpandsWithoutQuota(prev, to) {
				return ErrQuotaExceeded
			}
			return nil
		default:
			return fmt.Errorf("unknown resize policy %d", policy)
		}
	}
	needCPU, err := resizeNeedsCPU(caps, prev, to, policy)
	if err != nil {
		return err
	}
	if needCPU {
		return ErrCPUQuotaRequired
	}
	if !resizeGrowsAny(prev, to) {
		return nil
	}
	ok, err := ownerQuotaFits(ctx, tx, owner.String, name, caps, to)
	if err != nil {
		return err
	}
	if !ok {
		return ErrQuotaExceeded
	}
	return nil
}

// ResizeServer locks the owner's lane before the server row and retries if ownership changes.
func (p *PGRepo) ResizeServer(ctx context.Context, name string, to ResourceSpec, policy ResizePolicy) (ResourceSpec, error) {
	if err := validResizePolicy(policy); err != nil {
		return ResourceSpec{}, err
	}
	for attempt := 1; ; attempt++ {
		prev, moved, err := p.resizeServer(ctx, name, to, policy)
		if !moved {
			return prev, err
		}
		if attempt == 3 {
			return ResourceSpec{}, fmt.Errorf("resize %s: its owner changed three times while it waited", name)
		}
	}
}

// resizeServer reports moved when ownership changed without writing anything.
func (p *PGRepo) resizeServer(ctx context.Context, name string, to ResourceSpec, policy ResizePolicy) (prev ResourceSpec, moved bool, err error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return ResourceSpec{}, false, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	var owner sql.NullString
	switch err := tx.QueryRowContext(ctx,
		`SELECT owner_id FROM servers WHERE name = $1 AND deleted_at IS NULL`, name).Scan(&owner); {
	case errors.Is(err, sql.ErrNoRows):
		return ResourceSpec{}, false, nil
	case err != nil:
		return ResourceSpec{}, false, err
	}
	if owner.Valid {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, owner.String); err != nil {
			return ResourceSpec{}, false, err
		}
	}
	var locked sql.NullString
	switch err := tx.QueryRowContext(ctx,
		`SELECT owner_id, cached_cpu_milli, cached_memory_mb, cached_storage_mb
		 FROM servers WHERE name = $1 AND deleted_at IS NULL FOR UPDATE`,
		name).Scan(&locked, &prev.CPUMilli, &prev.MemoryMB, &prev.StorageMB); {
	case errors.Is(err, sql.ErrNoRows):
		return ResourceSpec{}, false, nil
	case err != nil:
		return ResourceSpec{}, false, err
	}
	if locked != owner {
		return ResourceSpec{}, true, nil
	}

	if err := authorizeLockedResize(ctx, tx, owner, name, prev, to, policy); err != nil {
		return ResourceSpec{}, false, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE servers SET cached_cpu_milli = $2, cached_memory_mb = $3, cached_storage_mb = $4 WHERE name = $1`,
		name, to.CPUMilli, to.MemoryMB, to.StorageMB); err != nil {
		return ResourceSpec{}, false, err
	}
	return prev, false, tx.Commit()
}

func (p *PGRepo) ClaimServer(ctx context.Context, name, userID string, clearOwner func(context.Context, string) error) (bool, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	// Serializes this user's claims so the quota aggregate and the ownership write see one state.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, userID); err != nil {
		return false, err
	}

	var owned sql.NullString
	var retiring, protected bool
	var cpu, mem, stor int
	switch err := tx.QueryRowContext(ctx,
		`SELECT owner_id, retire_requested_at IS NOT NULL, protected, cached_cpu_milli, cached_memory_mb, cached_storage_mb
		 FROM servers WHERE name = $1 AND deleted_at IS NULL FOR UPDATE`,
		name).Scan(&owned, &retiring, &protected, &cpu, &mem, &stor); {
	case errors.Is(err, sql.ErrNoRows):
		return false, ErrNotFound
	case err != nil:
		return false, err
	}
	if owned.Valid {
		return false, nil
	}
	if retiring || protected {
		return false, nil
	}

	caps, err := readQuota(ctx, tx, userID)
	if err != nil {
		return false, err
	}
	maxServers, maxCPU, maxMem, maxStor := caps.MaxServers, caps.MaxCPU, caps.MaxMem, caps.MaxStor
	var count, cpuSum, memSum, storSum int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(cached_cpu_milli), 0), COALESCE(SUM(cached_memory_mb), 0), COALESCE(SUM(cached_storage_mb), 0)
		 FROM servers WHERE owner_id = $1 AND deleted_at IS NULL AND name != $2`,
		userID, name).Scan(&count, &cpuSum, &memSum, &storSum); err != nil {
		return false, err
	}
	if !quotaAllows(maxServers, maxCPU, maxMem, maxStor, count, cpuSum, memSum, storSum,
		1, ResourceSpec{CPUMilli: cpu, MemoryMB: mem, StorageMB: stor}) {
		return false, ErrQuotaExceeded
	}
	if clearOwner != nil {
		if err := clearOwner(ctx, name); err != nil {
			return false, err
		}
	}

	res, err := tx.ExecContext(ctx,
		`UPDATE servers SET owner_id = $2, claimed_at = now(), last_active_at = now(), warned_3d_at = NULL, warned_1d_at = NULL, tags = '{}'
		 WHERE name = $1 AND owner_id IS NULL AND protected = false AND deleted_at IS NULL AND retire_requested_at IS NULL`,
		name, userID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 1 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM server_allowlist WHERE server_name = $1`, name); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM server_collaborators WHERE server_name = $1`, name); err != nil {
		return false, err
	}
	if err := disableServerSchedulesTx(ctx, tx, name); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// quotaAllows treats invalid caps as unlimited; storage caps use GB.
func quotaAllows(maxServers, maxCPU, maxMem, maxStor sql.NullInt64,
	count, cpuSum, memSum, storSum, incomingCount int64, incoming ResourceSpec) bool {
	if maxServers.Valid && count+incomingCount > maxServers.Int64 {
		return false
	}
	if maxCPU.Valid && cpuSum+int64(incoming.CPUMilli) > maxCPU.Int64 {
		return false
	}
	if maxMem.Valid && memSum+int64(incoming.MemoryMB) > maxMem.Int64 {
		return false
	}
	if maxStor.Valid && storSum+int64(incoming.StorageMB) > maxStor.Int64*1024 {
		return false
	}
	return true
}

func (p *PGRepo) RequestRetire(ctx context.Context, name string, deleteServer bool) (RetireState, error) {
	var st RetireState
	switch err := p.db.QueryRowContext(ctx,
		`UPDATE servers
		    SET retire_requested_at = COALESCE(retire_requested_at, now()),
		        retire_delete = retire_delete OR $2
		  WHERE name = $1 AND deleted_at IS NULL
		  RETURNING retire_requested_at, retire_delete`, name, deleteServer).Scan(&st.RequestedAt, &st.Delete); {
	case errors.Is(err, sql.ErrNoRows):
		return RetireState{}, ErrNotFound
	case err != nil:
		return RetireState{}, err
	}
	return st, nil
}

// CancelRetire locks the row so a racing staff deletion cannot be cancelled by the owner.
func (p *PGRepo) CancelRetire(ctx context.Context, name string, mayCancelDelete bool) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit
	var deleteServer bool
	switch err := tx.QueryRowContext(ctx,
		`SELECT retire_delete FROM servers WHERE name = $1 AND deleted_at IS NULL FOR UPDATE`,
		name).Scan(&deleteServer); {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return err
	}
	if deleteServer && !mayCancelDelete {
		return ErrConflict
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE servers SET retire_requested_at = NULL, retire_delete = false WHERE name = $1`, name); err != nil {
		return err
	}
	return tx.Commit()
}

func (p *PGRepo) RecordJoin(ctx context.Context, name, mcUUID string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	res, err := tx.ExecContext(ctx,
		`UPDATE servers SET last_active_at = now(), warned_3d_at = NULL, warned_1d_at = NULL
		 WHERE name = $1 AND deleted_at IS NULL`, name)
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
		`INSERT INTO server_allowlist (server_name, mc_uuid) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		name, mcUUID); err != nil {
		return fmt.Errorf("append allowlist: %w", err)
	}
	return tx.Commit()
}

func (p *PGRepo) MyServers(ctx context.Context, userID string) ([]MyServerView, error) {
	const q = `SELECT s.name, COALESCE(sa.subdomain, ''),
		COALESCE(s.owner_id = $1, false) AS owned,
		(s.owner_id IS NULL AND s.retire_requested_at IS NULL AND NOT s.protected) AS claimable,
		s.protected, COALESCE(sc.role, ''),
		COALESCE(s.cached_phase, ''), s.retire_requested_at, s.retire_delete, to_jsonb(s.tags)
		FROM servers s
		LEFT JOIN server_aliases sa ON sa.server_name = s.name
		LEFT JOIN server_collaborators sc ON sc.server_name = s.name AND sc.user_id = $1
		WHERE s.deleted_at IS NULL AND (s.owner_id = $1 OR sc.user_id IS NOT NULL OR (s.owner_id IS NULL AND NOT s.protected))
		ORDER BY s.name`
	rows, err := p.db.QueryContext(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MyServerView
	for rows.Next() {
		var v MyServerView
		var collabRole string
		var retireAt sql.NullTime
		var retireDelete bool
		var rawTags []byte
		if err := rows.Scan(&v.Name, &v.Subdomain, &v.Owned, &v.Claimable, &v.Protected, &collabRole, &v.Phase, &retireAt, &retireDelete, &rawTags); err != nil {
			return nil, err
		}
		serverOwner := ""
		if v.Owned {
			serverOwner = userID
		}
		v.AccessRole = effectiveAccessRole(serverAccessInput{
			UserID:       userID,
			PlatformRole: "user",
			ServerOwner:  serverOwner,
			Protected:    v.Protected,
			CollabRole:   collabRole,
		})
		if v.AccessRole != AccessRoleNone {
			v.Retiring = retireState(retireAt, retireDelete)
			if v.Tags, err = decodeServerTags(rawTags); err != nil {
				return nil, err
			}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (p *PGRepo) ServerOwners(ctx context.Context) (map[string]ServerOwnership, error) {
	const q = `SELECT s.name, COALESCE(s.owner_id, ''), COALESCE(NULLIF(u.email, ''), u.username, ''),
		s.protected, s.retire_requested_at, s.retire_delete
		FROM servers s LEFT JOIN users u ON u.id = s.owner_id
		WHERE s.deleted_at IS NULL`
	rows, err := p.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]ServerOwnership)
	for rows.Next() {
		var name string
		var o ServerOwnership
		var retireAt sql.NullTime
		var retireDelete bool
		if err := rows.Scan(&name, &o.OwnerID, &o.Owner, &o.Protected, &retireAt, &retireDelete); err != nil {
			return nil, err
		}
		o.Retire = retireState(retireAt, retireDelete)
		out[name] = o
	}
	return out, rows.Err()
}

func (p *PGRepo) ServerNoticeRecipients(ctx context.Context, server string) ([]string, error) {
	var owner sql.NullString
	err := p.db.QueryRowContext(ctx, `SELECT owner_id FROM servers WHERE name = $1 AND deleted_at IS NULL`, server).Scan(&owner)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	const active = `email_verified AND COALESCE(email, '') <> '' AND NOT disabled AND deleted_at IS NULL`
	q, args := `SELECT email FROM users WHERE role = 'owner' AND `+active+` ORDER BY email`, []any{}
	if owner.String != "" {
		q, args = `SELECT email FROM users WHERE id = $1 AND `+active, []any{owner.String}
	}
	rows, err := p.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, err
		}
		out = append(out, email)
	}
	return out, rows.Err()
}

// SeedServer may leave a losing alias when same-name creates race across the database and cluster writes.
func (p *PGRepo) SeedServer(ctx context.Context, name, subdomain string, cpuMilli, memoryMB, storageMB int) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (name) DO UPDATE SET owner_id = NULL, claimed_at = NULL, last_active_at = now(),
		   warned_3d_at = NULL, warned_1d_at = NULL, cached_phase = NULL, created_at = now(), deleted_at = NULL,
		   retire_requested_at = NULL, retire_delete = false, protected = false, tags = '{}',
		   cached_cpu_milli = EXCLUDED.cached_cpu_milli, cached_memory_mb = EXCLUDED.cached_memory_mb,
		   cached_storage_mb = EXCLUDED.cached_storage_mb`,
		name, cpuMilli, memoryMB, storageMB); err != nil {
		return fmt.Errorf("seed server row: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM server_allowlist WHERE server_name = $1`, name); err != nil {
		return fmt.Errorf("clear an earlier allowlist: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM server_collaborators WHERE server_name = $1`, name); err != nil {
		return fmt.Errorf("clear earlier collaborators: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM server_aliases WHERE server_name = $1`, name); err != nil {
		return fmt.Errorf("clear earlier aliases: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM server_schedules WHERE server_name = $1`, name); err != nil {
		return fmt.Errorf("clear earlier schedules: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO server_aliases (subdomain, server_name) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		subdomain, name); err != nil {
		return fmt.Errorf("seed subdomain alias: %w", err)
	}
	var boundTo string
	if err := tx.QueryRowContext(ctx,
		`SELECT server_name FROM server_aliases WHERE subdomain = $1`, subdomain).Scan(&boundTo); err != nil {
		return fmt.Errorf("confirm subdomain alias: %w", err)
	}
	if boundTo != name {
		return ErrConflict
	}
	return tx.Commit()
}

func (p *PGRepo) PatchServerPorts(ctx context.Context, name, ownerID string, apply func() error) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var owner string
	var protected, retiring bool
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(owner_id, ''), protected, retire_requested_at IS NOT NULL FROM servers WHERE name = $1 AND deleted_at IS NULL FOR UPDATE`,
		name).Scan(&owner, &protected, &retiring); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if ownerID != "" {
		var isManager bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS(SELECT 1 FROM server_collaborators WHERE server_name = $1 AND user_id = $2 AND role = 'manager')`,
			name, ownerID).Scan(&isManager); err != nil {
			return err
		}
		if !isManager && (protected || owner != ownerID) {
			return errForbidden
		}
		var live bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS(SELECT 1 FROM users WHERE id = $1 AND NOT disabled AND deleted_at IS NULL)`,
			ownerID).Scan(&live); err != nil {
			return err
		}
		if !live {
			return errForbidden
		}
		if retiring {
			return errServerRetiring
		}
	}
	if err := apply(); err != nil {
		return err
	}
	return tx.Commit()
}
