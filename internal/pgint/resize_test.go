//go:build pgint

package pgint

import (
	"context"
	"errors"
	"testing"

	"felis.lolicon.best/internal/api"
)

func seedSized(t *testing.T, name, ownerID string, size api.ResourceSpec) {
	t.Helper()
	var owner any
	if ownerID != "" {
		owner = ownerID
	}
	mustExec(t, `INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb, owner_id)
		VALUES ($1, $2, $3, $4, $5)`, name, size.CPUMilli, size.MemoryMB, size.StorageMB, owner)
}

func cachedSize(t *testing.T, name string) api.ResourceSpec {
	t.Helper()
	var s api.ResourceSpec
	if err := db.QueryRow(`SELECT cached_cpu_milli, cached_memory_mb, cached_storage_mb FROM servers WHERE name = $1`,
		name).Scan(&s.CPUMilli, &s.MemoryMB, &s.StorageMB); err != nil {
		t.Fatalf("cached size of %s: %v", name, err)
	}
	return s
}

func TestResizeServerWaitsForClaims(t *testing.T) {
	ctx := context.Background()
	n := func(v int) *int { return &v }
	u := newUser(t, "user", "rszw")
	sfx := suffix(t)
	a, claimed := "rswa-"+sfx, "rswc-"+sfx
	seedSized(t, a, u.ID, api.ResourceSpec{CPUMilli: 1000, MemoryMB: 1024, StorageMB: 1})
	seedSized(t, claimed, "", api.ResourceSpec{CPUMilli: 1000, MemoryMB: 1024, StorageMB: 1})
	if _, err := repo.SetQuotas(ctx, u.ID, api.QuotaInput{MaxCPUMilli: n(2000)}, "pgint"); err != nil {
		t.Fatalf("SetQuotas: %v", err)
	}

	hold := holdLane(t, u.ID)
	defer hold.Rollback()
	resized := make(chan error, 1)
	go func() {
		_, err := repo.ResizeServer(ctx, a, api.ResourceSpec{CPUMilli: 1500, MemoryMB: 1024, StorageMB: 1}, api.ResizePolicyStandard)
		resized <- err
	}()
	waitForLockWait(t, "SELECT pg_advisory_xact_lock")
	if _, err := hold.Exec(`UPDATE servers SET owner_id = $2 WHERE name = $1`, claimed, u.ID); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := hold.Commit(); err != nil {
		t.Fatalf("claim commit: %v", err)
	}
	if err := <-resized; !errors.Is(err, api.ErrQuotaExceeded) {
		t.Fatalf("resize behind a claim = %v, want ErrQuotaExceeded", err)
	}
	if got := cachedSize(t, a); got.CPUMilli != 1000 {
		t.Fatalf("cache = %+v, want cpu still 1000", got)
	}
}

func TestResizeServerFollowsNewOwner(t *testing.T) {
	ctx := context.Background()
	n := func(v int) *int { return &v }
	was := newUser(t, "user", "rszo-was")
	now := newUser(t, "user", "rszo-now")
	a := "rsoa-" + suffix(t)
	seedSized(t, a, was.ID, api.ResourceSpec{CPUMilli: 1000, MemoryMB: 1024, StorageMB: 1})
	if _, err := repo.SetQuotas(ctx, now.ID, api.QuotaInput{MaxCPUMilli: n(1000)}, "pgint"); err != nil {
		t.Fatalf("SetQuotas: %v", err)
	}

	hold := holdLane(t, was.ID)
	defer hold.Rollback()
	resized := make(chan error, 1)
	go func() {
		_, err := repo.ResizeServer(ctx, a, api.ResourceSpec{CPUMilli: 1500, MemoryMB: 1024, StorageMB: 1}, api.ResizePolicyStandard)
		resized <- err
	}()
	waitForLockWait(t, "SELECT pg_advisory_xact_lock")
	mustExec(t, `UPDATE servers SET owner_id = $2 WHERE name = $1`, a, now.ID)
	if err := hold.Commit(); err != nil {
		t.Fatalf("release lane: %v", err)
	}
	if err := <-resized; !errors.Is(err, api.ErrQuotaExceeded) {
		t.Fatalf("resize of a server that changed hands = %v, want ErrQuotaExceeded from the new owner's cap", err)
	}
	if got := cachedSize(t, a); got.CPUMilli != 1000 {
		t.Fatalf("cache = %+v, want cpu still 1000", got)
	}
}

func TestResizeServerWithoutOwner(t *testing.T) {
	ctx := context.Background()
	free := "rsfm-" + suffix(t)
	size := api.ResourceSpec{CPUMilli: 1000, MemoryMB: 1024, StorageMB: 2}
	seedSized(t, free, "", size)

	for _, grown := range []api.ResourceSpec{
		{CPUMilli: 1500, MemoryMB: 1024, StorageMB: 2},
		{CPUMilli: 0, MemoryMB: 1024, StorageMB: 2},
		{CPUMilli: 500, MemoryMB: 2048, StorageMB: 2},
		{CPUMilli: 500, MemoryMB: 512, StorageMB: 3},
	} {
		if _, err := repo.ResizeServer(ctx, free, grown, api.ResizePolicyStandard); !errors.Is(err, api.ErrResizeAdminOnly) {
			t.Fatalf("resize to %+v = %v, want ErrResizeAdminOnly", grown, err)
		}
	}
	if got := cachedSize(t, free); got != size {
		t.Fatalf("cache after refusals = %+v, want %+v", got, size)
	}

	smaller := api.ResourceSpec{CPUMilli: 500, MemoryMB: 512, StorageMB: 1}
	if _, err := repo.ResizeServer(ctx, free, smaller, api.ResizePolicyStandard); err != nil {
		t.Fatalf("reduce: %v", err)
	}
	if got := cachedSize(t, free); got != smaller {
		t.Fatalf("cache after the reduction = %+v, want %+v", got, smaller)
	}
	if _, err := repo.ResizeServer(ctx, free, size, api.ResizePolicyAdmin); err != nil {
		t.Fatalf("growth by an administrator: %v", err)
	}
}

func TestResizeServerWaitsForAClaimOfAFreeServer(t *testing.T) {
	ctx := context.Background()
	n := func(v int) *int { return &v }
	claimer := newUser(t, "user", "rszf")
	free := "rsfc-" + suffix(t)
	seedSized(t, free, "", api.ResourceSpec{CPUMilli: 1000, MemoryMB: 1024, StorageMB: 1})
	if _, err := repo.SetQuotas(ctx, claimer.ID, api.QuotaInput{MaxCPUMilli: n(1000)}, "pgint"); err != nil {
		t.Fatalf("SetQuotas: %v", err)
	}

	hold, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer hold.Rollback()
	if _, err := hold.Exec(`SELECT 1 FROM servers WHERE name = $1 FOR UPDATE`, free); err != nil {
		t.Fatalf("hold server: %v", err)
	}
	if _, err := hold.Exec(`UPDATE servers SET owner_id = $2 WHERE name = $1`, free, claimer.ID); err != nil {
		t.Fatalf("claim: %v", err)
	}
	resized := make(chan error, 1)
	go func() {
		_, err := repo.ResizeServer(ctx, free, api.ResourceSpec{CPUMilli: 1500, MemoryMB: 1024, StorageMB: 1}, api.ResizePolicyStandard)
		resized <- err
	}()
	waitForLockWait(t, "SELECT owner_id, cached_cpu_milli")
	if err := hold.Commit(); err != nil {
		t.Fatalf("claim commit: %v", err)
	}
	if err := <-resized; !errors.Is(err, api.ErrQuotaExceeded) {
		t.Fatalf("resize behind a claim of a free server = %v, want ErrQuotaExceeded", err)
	}
	if got := cachedSize(t, free); got.CPUMilli != 1000 {
		t.Fatalf("cache = %+v, want cpu still 1000", got)
	}
}
