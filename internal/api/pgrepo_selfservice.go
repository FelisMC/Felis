package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var ErrSelfServiceDisabled = errors.New("self-service server creation is not enabled for this user")

// quotaCaps with no source permits unlimited claims but disables self-service creation.
type quotaCaps struct {
	MaxServers, MaxCPU, MaxMem, MaxStor sql.NullInt64
	Source                              string
}

// readQuota applies the enabled default to claims and resizes as well as creation when the user has no quota row.
func readQuota(ctx context.Context, q rowQuerier, userID string) (quotaCaps, error) {
	var c quotaCaps
	switch err := q.QueryRowContext(ctx,
		`SELECT max_servers, max_cpu_milli, max_memory_mb, max_storage_gb
		 FROM quotas WHERE user_id = $1`, userID).Scan(&c.MaxServers, &c.MaxCPU, &c.MaxMem, &c.MaxStor); {
	case err == nil:
		c.Source = "user"
		return c, nil
	case !errors.Is(err, sql.ErrNoRows):
		return c, err
	}
	var raw []byte
	switch err := q.QueryRowContext(ctx,
		`SELECT value FROM platform_settings WHERE key = $1`, selfServiceQuotaKey).Scan(&raw); {
	case errors.Is(err, sql.ErrNoRows):
		return c, nil
	case err != nil:
		return c, err
	}
	var d selfServiceQuota
	if err := json.Unmarshal(raw, &d); err != nil {
		return c, fmt.Errorf("default quota setting: %w", err)
	}
	if !d.Enabled {
		return c, nil
	}
	set := func(v *int) sql.NullInt64 {
		if v == nil {
			return sql.NullInt64{}
		}
		return sql.NullInt64{Int64: int64(*v), Valid: true}
	}
	c.MaxServers, c.MaxCPU, c.MaxMem, c.MaxStor = set(d.MaxServers), set(d.MaxCPUMilli), set(d.MaxMemoryMB), set(d.MaxStorageGB)
	c.Source = "default"
	return c, nil
}

// ownerUsage totals the user's servers except excludeName.
func ownerUsage(ctx context.Context, q rowQuerier, userID, excludeName string) (QuotaUsage, error) {
	var u QuotaUsage
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(cached_cpu_milli), 0), COALESCE(SUM(cached_memory_mb), 0), COALESCE(SUM(cached_storage_mb), 0)
		 FROM servers WHERE owner_id = $1 AND deleted_at IS NULL AND name != $2`,
		userID, excludeName).Scan(&u.Servers, &u.CPUMilli, &u.MemoryMB, &u.StorageMB)
	return u, err
}

func oneServer(res ResourceSpec) QuotaUsage {
	return QuotaUsage{Servers: 1, CPUMilli: res.CPUMilli, MemoryMB: res.MemoryMB, StorageMB: res.StorageMB}
}

func (p *PGRepo) SelfServiceState(ctx context.Context, userID string) (QuotaState, error) {
	caps, err := readQuota(ctx, p.db, userID)
	if err != nil {
		return QuotaState{}, err
	}
	st := QuotaState{Source: caps.Source}
	if caps.Source != "" {
		st.Limits = &QuotaInput{
			MaxServers: nullToPtr(caps.MaxServers), MaxCPUMilli: nullToPtr(caps.MaxCPU),
			MaxMemoryMB: nullToPtr(caps.MaxMem), MaxStorageGB: nullToPtr(caps.MaxStor),
		}
	}
	st.Usage, err = ownerUsage(ctx, p.db, userID, "")
	return st, err
}

func nullToPtr(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int64)
	return &n
}

func (p *PGRepo) SeedServer(ctx context.Context, name, subdomain string, cpuMilli, memoryMB, storageMB int) error {
	res := ResourceSpec{CPUMilli: cpuMilli, MemoryMB: memoryMB, StorageMB: storageMB}
	_, err := p.seed(ctx, seedRow{name: name, subdomain: subdomain, res: res})
	return err
}

func (p *PGRepo) SeedOwnedServer(ctx context.Context, name, subdomain, userID string, res ResourceSpec) (time.Time, error) {
	return p.seed(ctx, seedRow{name: name, subdomain: subdomain, owner: userID, res: res})
}

func (p *PGRepo) SeedProgram(ctx context.Context, name, ownerID string, res ResourceSpec) (time.Time, error) {
	return p.seed(ctx, seedRow{name: name, subdomain: name, owner: ownerID, program: true, res: res})
}

type seedRow struct {
	name, subdomain string
	owner           string // empty leaves it unclaimed; set, their quota must allow it
	program         bool
	res             ResourceSpec
}

// seed returns the time of the claim, zero without an owner.
func (p *PGRepo) seed(ctx context.Context, row seedRow) (time.Time, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return time.Time{}, err
	}
	defer tx.Rollback()

	if row.owner != "" {
		if err := checkSeedOwnerTx(ctx, tx, row); err != nil {
			return time.Time{}, err
		}
	}
	var claimedAt sql.NullTime
	err = tx.QueryRowContext(ctx,
		`INSERT INTO servers (name, program, owner_id, claimed_at, cached_cpu_milli, cached_memory_mb, cached_storage_mb)
		 VALUES ($1, $2, NULLIF($3, ''), CASE WHEN $3 = '' THEN NULL ELSE clock_timestamp() END, $4, $5, $6)
		 ON CONFLICT (name) DO UPDATE SET program = EXCLUDED.program, owner_id = EXCLUDED.owner_id, claimed_at = EXCLUDED.claimed_at,
		   last_active_at = now(),
		   warned_3d_at = NULL, warned_1d_at = NULL, idle_notice_at = NULL, restored_backup_id = NULL, restored_at = NULL,
		   cached_phase = NULL, created_at = now(), deleted_at = NULL,
		   retire_requested_at = NULL, retire_delete = false, removal_started_at = NULL, protected = false, tags = '{}',
		   cached_cpu_milli = EXCLUDED.cached_cpu_milli, cached_memory_mb = EXCLUDED.cached_memory_mb,
		   cached_storage_mb = EXCLUDED.cached_storage_mb
		 WHERE `+seedReclaimable+`
		 RETURNING claimed_at`,
		row.name, row.program, row.owner, row.res.CPUMilli, row.res.MemoryMB, row.res.StorageMB).Scan(&claimedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, ErrServerExists
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("seed server row: %w", err)
	}
	if err := resetServerRowsTx(ctx, tx, row.name, row.subdomain); err != nil {
		return time.Time{}, err
	}
	return claimedAt.Time, tx.Commit()
}

func checkSeedOwnerTx(ctx context.Context, tx *sql.Tx, row seedRow) error {
	if err := lockLiveOwnerTx(ctx, tx, row.owner); err != nil {
		return err
	}
	caps, err := readQuota(ctx, tx, row.owner)
	if err != nil {
		return err
	}
	if caps.Source == "" {
		return ErrSelfServiceDisabled
	}
	if caps.MaxCPU.Valid && row.res.CPUMilli <= 0 {
		return ErrCPUQuotaRequired
	}
	return checkOwnerQuota(ctx, tx, row.owner, row.name, caps, oneServer(row.res))
}

func (p *PGRepo) DiscardSeededServer(ctx context.Context, name, ownerID string, claimedAt time.Time) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var res sql.Result
	if ownerID != "" {
		res, err = tx.ExecContext(ctx,
			`UPDATE servers SET deleted_at = now() WHERE name = $1 AND deleted_at IS NULL AND owner_id = $2 AND claimed_at = $3`,
			name, ownerID, claimedAt)
	} else {
		res, err = tx.ExecContext(ctx, `UPDATE servers SET deleted_at = now() WHERE name = $1 AND deleted_at IS NULL`, name)
	}
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM server_aliases WHERE server_name = $1`, name); err != nil {
			return err
		}
	}
	return tx.Commit()
}
