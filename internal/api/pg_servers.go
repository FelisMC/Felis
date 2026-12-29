package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"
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
		s.retire_requested_at, s.retire_delete, to_jsonb(s.tags), COALESCE(s.claimed_at, s.created_at), s.last_active_at, s.idle_notice_at, ` + removalStarted + `,
		EXISTS (SELECT 1 FROM world_backups b WHERE b.server_name = s.name AND b.status = 'present'
		  AND b.reason IN ('released', 'inactive_15d') AND b.corrupt_at IS NULL AND b.offsite_at IS NULL AND b.created_at >= s.retire_requested_at)
		FROM servers s LEFT JOIN server_aliases sa ON sa.server_name = s.name
		WHERE s.name = $1 AND s.deleted_at IS NULL`
	var r ServerRecord
	var claimedAt, retireAt, noticeAt sql.NullTime
	var lastActive time.Time
	var retireDelete, awaitingOffsite bool
	var rawTags []byte
	switch err := p.db.QueryRowContext(ctx, q, name).Scan(&r.Name, &r.Subdomain, &r.OwnerID, &r.Protected, &claimedAt, &r.CachedPhase,
		&retireAt, &retireDelete, &rawTags, &r.HeldSince, &lastActive, &noticeAt, &r.RemovalStarted, &awaitingOffsite); {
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
	if r.Retire != nil {
		r.Retire.AwaitingOffsite = awaitingOffsite
	}
	r.Idle = idleNotice(lastActive, noticeAt, r.Protected || retireAt.Valid)
	r.Tags = tags
	return &r, nil
}

// idleNotice is nil for a kept server, which the reaper does not remove for inactivity.
func idleNotice(lastActive time.Time, noticeAt sql.NullTime, kept bool) *IdleNotice {
	if !noticeAt.Valid || kept {
		return nil
	}
	return &IdleNotice{LastActiveAt: lastActive, NoticeAt: noticeAt.Time}
}

func retireState(at sql.NullTime, deleteServer bool) *RetireState {
	if !at.Valid {
		return nil
	}
	return &RetireState{RequestedAt: at.Time, Delete: deleteServer}
}

// QuotaCheck is advisory; ClaimServer and ResizeServer repeat the check under the user's lock.
func (p *PGRepo) QuotaCheck(ctx context.Context, userID string, excludeName string, incoming ResourceSpec) error {
	caps, err := readQuota(ctx, p.db, userID)
	if err != nil {
		return err
	}
	if caps.Source == "" {
		return nil
	}
	return checkOwnerQuota(ctx, p.db, userID, excludeName, caps, oneServer(incoming))
}

// checkOwnerQuota returns a QuotaExceededError when incoming does not fit beside the user's servers other than excludeName.
func checkOwnerQuota(ctx context.Context, q rowQuerier, userID, excludeName string, caps quotaCaps, incoming QuotaUsage) error {
	used, err := ownerUsage(ctx, q, userID, excludeName)
	if err != nil {
		return err
	}
	if over := quotaExcess(caps, used, incoming); len(over) > 0 {
		return &QuotaExceededError{Over: over}
	}
	return nil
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

// ServerResources returns the cached sizes of all live servers by name.
func (p *PGRepo) ServerResources(ctx context.Context) (map[string]ResourceSpec, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT name, cached_cpu_milli, cached_memory_mb, cached_storage_mb FROM servers WHERE deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ResourceSpec{}
	for rows.Next() {
		var name string
		var size ResourceSpec
		if err := rows.Scan(&name, &size.CPUMilli, &size.MemoryMB, &size.StorageMB); err != nil {
			return nil, err
		}
		out[name] = size
	}
	return out, rows.Err()
}

// correctServerResources leaves a size alone that has changed since it was read.
func (p *PGRepo) correctServerResources(ctx context.Context, name string, d sizeDrift) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE servers SET cached_cpu_milli = $2, cached_memory_mb = $3, cached_storage_mb = $4
		 WHERE name = $1 AND cached_cpu_milli = $5 AND cached_memory_mb = $6 AND cached_storage_mb = $7 AND deleted_at IS NULL`,
		name, d.actual.CPUMilli, d.actual.MemoryMB, d.actual.StorageMB, d.cached.CPUMilli, d.cached.MemoryMB, d.cached.StorageMB)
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

// resizeNeedsCPU expects a policy already checked by validResizePolicy.
func resizeNeedsCPU(caps quotaCaps, prev, to ResourceSpec, policy ResizePolicy) bool {
	if !caps.MaxCPU.Valid || to.CPUMilli > 0 {
		return false
	}
	if policy == ResizePolicyAdmin {
		return prev.CPUMilli > 0
	}
	return resizeGrowsAny(prev, to)
}

// authorizeUnownedResize leaves growth to administrators because no owner's quota limits the server.
func authorizeUnownedResize(prev, to ResourceSpec, policy ResizePolicy) error {
	if policy == ResizePolicyAdmin || !resizeExpandsWithoutQuota(prev, to) {
		return nil
	}
	return ErrResizeAdminOnly
}

// authorizeLockedResize expects a policy already checked by validResizePolicy.
func authorizeLockedResize(ctx context.Context, tx *sql.Tx, owner sql.NullString, prev, to ResourceSpec, policy ResizePolicy) error {
	if !owner.Valid {
		return authorizeUnownedResize(prev, to, policy)
	}
	admin := policy == ResizePolicyAdmin
	caps, err := readQuota(ctx, tx, owner.String)
	if err != nil {
		return err
	}
	if caps.Source == "" {
		if admin || !resizeExpandsWithoutQuota(prev, to) {
			return nil
		}
		return ErrResizeNoQuota
	}
	if resizeNeedsCPU(caps, prev, to, policy) {
		return ErrCPUQuotaRequired
	}
	if !resizeGrowsAny(prev, to) {
		return nil
	}
	return checkOwnerQuota(ctx, tx, owner.String, "", caps, QuotaUsage{
		CPUMilli: to.CPUMilli - prev.CPUMilli, MemoryMB: to.MemoryMB - prev.MemoryMB, StorageMB: to.StorageMB - prev.StorageMB,
	})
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
	defer tx.Rollback()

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

	if err := authorizeLockedResize(ctx, tx, owner, prev, to, policy); err != nil {
		return ResourceSpec{}, false, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE servers SET cached_cpu_milli = $2, cached_memory_mb = $3, cached_storage_mb = $4 WHERE name = $1`,
		name, to.CPUMilli, to.MemoryMB, to.StorageMB); err != nil {
		return ResourceSpec{}, false, err
	}
	return prev, false, tx.Commit()
}

var errClaimCPULimitRequired = newError(http.StatusForbidden, "claim_cpu_limit_required",
	"your account has a total CPU quota and this server has no CPU limit; an administrator must set a CPU limit on the server before it can be claimed")

func (p *PGRepo) ClaimServer(ctx context.Context, name, userID string) (bool, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	if err := lockLiveOwnerTx(ctx, tx, userID); err != nil {
		return false, err
	}

	var owned sql.NullString
	var retiring, protected bool
	var cached ResourceSpec
	switch err := tx.QueryRowContext(ctx,
		`SELECT owner_id, retire_requested_at IS NOT NULL OR `+removalStarted+`, protected,
		        cached_cpu_milli, cached_memory_mb, cached_storage_mb
		 FROM servers WHERE name = $1 AND deleted_at IS NULL FOR UPDATE`,
		name).Scan(&owned, &retiring, &protected, &cached.CPUMilli, &cached.MemoryMB, &cached.StorageMB); {
	case errors.Is(err, sql.ErrNoRows):
		return false, ErrNotFound
	case err != nil:
		return false, err
	}
	switch {
	case owned.Valid:
		return false, nil
	case retiring:
		return false, errServerRetiring
	case protected:
		return false, errServerProtected
	}

	caps, err := readQuota(ctx, tx, userID)
	if err != nil {
		return false, err
	}
	if caps.MaxCPU.Valid && cached.CPUMilli <= 0 {
		return false, errClaimCPULimitRequired
	}
	if err := checkOwnerQuota(ctx, tx, userID, name, caps, oneServer(cached)); err != nil {
		return false, err
	}
	if err := carryWorldTx(ctx, tx, name); err != nil {
		return false, err
	}

	res, err := tx.ExecContext(ctx,
		`UPDATE servers SET owner_id = $2, claimed_at = now(), last_active_at = now(),
		        warned_3d_at = NULL, warned_1d_at = NULL, idle_notice_at = NULL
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

func (p *PGRepo) RequestRetire(ctx context.Context, name, owner string, deleteServer, protected bool) (RetireState, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return RetireState{}, err
	}
	defer tx.Rollback()
	var st RetireState
	switch err := tx.QueryRowContext(ctx,
		`UPDATE servers
		    SET retire_requested_at = COALESCE(retire_requested_at, now()), retire_delete = retire_delete OR $2
		  WHERE name = $1 AND deleted_at IS NULL AND protected = $3 AND COALESCE(owner_id, '') = $4
		  RETURNING retire_requested_at, retire_delete`, name, deleteServer, protected, owner).Scan(&st.RequestedAt, &st.Delete); {
	case errors.Is(err, sql.ErrNoRows):
		return RetireState{}, ErrConflict
	case err != nil:
		return RetireState{}, err
	}
	if deleteServer {
		if err := refuseEntryTargetTx(ctx, tx, name); err != nil {
			return RetireState{}, err
		}
	}
	return st, tx.Commit()
}

// refuseEntryTargetTx blocks settings changes until the deletion commits, so a policy saved at the same moment is seen here or sees the deletion.
func refuseEntryTargetTx(ctx context.Context, tx *sql.Tx, name string) error {
	if _, err := tx.ExecContext(ctx, `LOCK TABLE platform_settings IN SHARE MODE`); err != nil {
		return err
	}
	var targeted bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM platform_settings
		 WHERE key = $1 AND $2 IN (value->>'defaultServer', value->>'fallbackServer'))`,
		entryPolicyKey, name).Scan(&targeted); err != nil {
		return err
	}
	if targeted {
		return errEntryTarget
	}
	return nil
}

// removalStarted ignores the mark of an interrupted removal once the server was used, claimed or given up again.
const removalStarted = `COALESCE(removal_started_at > GREATEST(last_active_at, claimed_at, retire_requested_at), false)`

// CancelRetire locks the row so a racing staff deletion cannot be cancelled by the owner.
func (p *PGRepo) CancelRetire(ctx context.Context, name string, mayCancelDelete bool) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var deleteServer, started bool
	switch err := tx.QueryRowContext(ctx,
		`SELECT retire_delete, `+removalStarted+` FROM servers WHERE name = $1 AND deleted_at IS NULL FOR UPDATE`,
		name).Scan(&deleteServer, &started); {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return err
	}
	if deleteServer && !mayCancelDelete {
		return ErrConflict
	}
	if started {
		return ErrRemovalStarted
	}
	if err := withdrawRetireTx(ctx, tx, name); err != nil {
		return err
	}
	return tx.Commit()
}

// withdrawRetireTx leaves a deleted account's server without an owner.
func withdrawRetireTx(ctx context.Context, tx *sql.Tx, name string) error {
	var ownerDeleted bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM servers s JOIN users u ON u.id = s.owner_id
		 WHERE s.name = $1 AND u.deleted_at IS NOT NULL)`, name).Scan(&ownerDeleted); err != nil {
		return err
	}
	if ownerDeleted {
		if err := carryWorldTx(ctx, tx, name); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx,
		`UPDATE servers SET retire_requested_at = NULL, retire_delete = false,
		   owner_id = (SELECT u.id FROM users u WHERE u.id = servers.owner_id AND u.deleted_at IS NULL)
		 WHERE name = $1`, name)
	return err
}

// RecordActivity locks the rows in name order, the order in which deleting an account locks its servers.
func (p *PGRepo) RecordActivity(ctx context.Context, names []string) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE servers SET last_active_at = now(), warned_3d_at = NULL, warned_1d_at = NULL, idle_notice_at = NULL
		 WHERE name IN (SELECT name FROM servers
		   WHERE name = ANY($1::text[]) AND deleted_at IS NULL ORDER BY name FOR UPDATE)`, names)
	return err
}

func (p *PGRepo) RecordJoin(ctx context.Context, name, mcUUID, playerName string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx,
		`UPDATE servers SET last_active_at = now(), warned_3d_at = NULL, warned_1d_at = NULL, idle_notice_at = NULL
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
		`INSERT INTO server_allowlist AS sa (server_name, mc_uuid, player_name) VALUES ($1, $2, NULLIF($3::text, ''))
		 ON CONFLICT (server_name, mc_uuid) DO UPDATE SET player_name = EXCLUDED.player_name
		 WHERE EXCLUDED.player_name <> COALESCE(sa.player_name, '')`,
		name, mcUUID, playerName); err != nil {
		return fmt.Errorf("append allowlist: %w", err)
	}
	return tx.Commit()
}

func (p *PGRepo) MyServers(ctx context.Context, userID string) ([]MyServerView, error) {
	const q = `SELECT s.name, COALESCE(sa.subdomain, ''),
		COALESCE(s.owner_id = $1, false) AS owned,
		(s.owner_id IS NULL AND s.retire_requested_at IS NULL AND NOT s.protected) AS claimable,
		s.protected, COALESCE(sc.role, ''),
		COALESCE(s.cached_phase, ''), s.retire_requested_at, s.retire_delete, to_jsonb(s.tags), s.last_active_at, s.idle_notice_at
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
		var retireAt, noticeAt sql.NullTime
		var lastActive time.Time
		var retireDelete bool
		var rawTags []byte
		if err := rows.Scan(&v.Name, &v.Subdomain, &v.Owned, &v.Claimable, &v.Protected, &collabRole, &v.Phase, &retireAt, &retireDelete, &rawTags,
			&lastActive, &noticeAt); err != nil {
			return nil, err
		}
		serverOwner := ""
		if v.Owned {
			serverOwner = userID
		}
		v.AccessRole = effectiveAccessRole(serverAccessInput{
			UserID:       userID,
			PlatformRole: string(RoleUser),
			ServerOwner:  serverOwner,
			Protected:    v.Protected,
			CollabRole:   collabRole,
		})
		if v.AccessRole != AccessRoleNone {
			v.Retiring = retireState(retireAt, retireDelete)
			v.Idle = idleNotice(lastActive, noticeAt, v.Protected || retireAt.Valid)
			if v.Tags, err = decodeServerTags(rawTags); err != nil {
				return nil, err
			}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (p *PGRepo) ServerOwners(ctx context.Context) (map[string]ServerOwnership, error) {
	const q = `SELECT s.name, COALESCE(s.owner_id, ''), COALESCE(NULLIF(u.email, ''), u.username, ''), COALESCE(u.username, ''),
		s.protected, s.retire_requested_at, s.retire_delete, s.last_active_at, s.idle_notice_at, ` + removalStarted + `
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
		var retireAt, noticeAt sql.NullTime
		var lastActive time.Time
		var retireDelete bool
		if err := rows.Scan(&name, &o.OwnerID, &o.Owner, &o.Username, &o.Protected, &retireAt, &retireDelete, &lastActive, &noticeAt, &o.RemovalStarted); err != nil {
			return nil, err
		}
		o.Retire = retireState(retireAt, retireDelete)
		o.Idle = idleNotice(lastActive, noticeAt, o.Protected || retireAt.Valid)
		out[name] = o
	}
	return out, rows.Err()
}

// OwnerFor gives the address of the owner to the platform Owner only.
func (o ServerOwnership) OwnerFor(p *Principal) string {
	if p.IsOwner() {
		return o.Owner
	}
	return o.Username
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

// seedReclaimable lets a new server take a row only once no create still in flight can own it.
const seedReclaimable = `servers.deleted_at IS NOT NULL OR servers.created_at < now() - interval '10 minutes'`

func (p *PGRepo) SeedServer(ctx context.Context, name, subdomain string, cpuMilli, memoryMB, storageMB int) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var seeded string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (name) DO UPDATE SET owner_id = NULL, claimed_at = NULL, last_active_at = now(),
		   warned_3d_at = NULL, warned_1d_at = NULL, idle_notice_at = NULL, restored_backup_id = NULL, restored_at = NULL,
		   cached_phase = NULL, created_at = now(), deleted_at = NULL,
		   retire_requested_at = NULL, retire_delete = false, removal_started_at = NULL, protected = false, tags = '{}',
		   cached_cpu_milli = EXCLUDED.cached_cpu_milli, cached_memory_mb = EXCLUDED.cached_memory_mb,
		   cached_storage_mb = EXCLUDED.cached_storage_mb
		 WHERE `+seedReclaimable+`
		 RETURNING name`,
		name, cpuMilli, memoryMB, storageMB).Scan(&seeded)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrServerExists
	}
	if err != nil {
		return fmt.Errorf("seed server row: %w", err)
	}
	if err := resetServerRowsTx(ctx, tx, name, subdomain); err != nil {
		return err
	}
	return tx.Commit()
}

// resetServerRowsTx drops what an earlier server of the same name left and binds the subdomain to the new one.
func resetServerRowsTx(ctx context.Context, tx *sql.Tx, name, subdomain string) error {
	for _, q := range []string{
		`DELETE FROM server_allowlist WHERE server_name = $1`,
		`DELETE FROM server_collaborators WHERE server_name = $1`,
		`DELETE FROM server_aliases WHERE server_name = $1`,
		`DELETE FROM server_schedules WHERE server_name = $1`,
		`DELETE FROM server_mod_tags WHERE server_name = $1`,
		`UPDATE servers s SET world_seq = ` + newestSeq + ` WHERE s.name = $1`,
	} {
		if _, err := tx.ExecContext(ctx, q, name); err != nil {
			return fmt.Errorf("clear an earlier server's rows: %w", err)
		}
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
	return nil
}

func (p *PGRepo) PatchServerPorts(ctx context.Context, name, ownerID string, apply func() error) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var owner string
	var retiring bool
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(owner_id, ''), retire_requested_at IS NOT NULL FROM servers WHERE name = $1 AND deleted_at IS NULL FOR UPDATE`,
		name).Scan(&owner, &retiring); err != nil {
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
		if !isManager && owner != ownerID {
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
