//go:build pgint

package pgint

import (
	"context"
	"errors"
	"strings"
	"testing"

	"felis.lolicon.best/internal/api"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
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

func TestResizeServerOwnerWithoutQuota(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "rsnq")
	name := "rsnq-" + suffix(t)
	size := api.ResourceSpec{CPUMilli: 1000, MemoryMB: 1024, StorageMB: 2}
	seedSized(t, name, u.ID, size)

	grown := api.ResourceSpec{CPUMilli: 1000, MemoryMB: 2048, StorageMB: 2}
	if _, err := repo.ResizeServer(ctx, name, grown, api.ResizePolicyStandard); !errors.Is(err, api.ErrResizeNoQuota) {
		t.Fatalf("resize to %+v = %v, want ErrResizeNoQuota", grown, err)
	}
	if got := cachedSize(t, name); got != size {
		t.Fatalf("cache after the refusal = %+v, want %+v", got, size)
	}
	if _, err := repo.ResizeServer(ctx, name, grown, api.ResizePolicyAdmin); err != nil {
		t.Fatalf("raise by an administrator: %v", err)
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

type fixedServers []api.ServerInfo

func (s fixedServers) ListServers(context.Context) ([]api.ServerInfo, error) { return s, nil }

func TestSizeOfAnInterruptedResizeIsCorrected(t *testing.T) {
	ctx := context.Background()
	name := "swep-" + suffix(t)
	before := api.ResourceSpec{CPUMilli: 1000, MemoryMB: 4096, StorageMB: 1024}
	grown := api.ResourceSpec{CPUMilli: 1000, MemoryMB: 8192, StorageMB: 1024}
	seedSized(t, name, newUser(t, "user", "swep").ID, before)
	sized := func(memory string) fixedServers {
		limits := corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse(memory)}
		return fixedServers{{Name: name, StorageSize: "1Gi", Resources: corev1.ResourceRequirements{Limits: limits}}}
	}
	sweep := &api.SizeSweep{Cluster: sized("4Gi"), Repo: repo}
	run := func(when string, want api.ResourceSpec) {
		t.Helper()
		if err := sweep.Run(ctx); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if got := cachedSize(t, name); got != want {
			t.Fatalf("%s: cached size = %+v, want %+v", when, got, want)
		}
	}

	if _, err := repo.ResizeServer(ctx, name, grown, api.ResizePolicyAdmin); err != nil {
		t.Fatalf("ResizeServer: %v", err)
	}
	run("while the resize may still be running", grown)
	run("after the resize was interrupted", before)
}

func TestCPUQuotaRefusesTheClaimOfAServerWithoutACPULimit(t *testing.T) {
	ctx := context.Background()
	capped, free := newUser(t, "user", "ccpu-cap"), newUser(t, "user", "ccpu-free")
	name := "ccpu-" + suffix(t)
	seedSized(t, name, "", api.ResourceSpec{MemoryMB: 1024, StorageMB: 1})
	cores := 2000
	if _, err := repo.SetQuotas(ctx, capped.ID, api.QuotaInput{MaxCPUMilli: &cores}, "pgint"); err != nil {
		t.Fatalf("SetQuotas: %v", err)
	}
	if ok, err := repo.ClaimServer(ctx, name, capped.ID); err == nil || ok || !strings.Contains(err.Error(), "CPU limit") {
		t.Fatalf("claim under a CPU quota = %v, %v; want a refusal that names the CPU limit", ok, err)
	}
	if owner := serverOwner(t, name); owner != "" {
		t.Fatalf("the refused claim made %q the owner", owner)
	}
	if ok, err := repo.ClaimServer(ctx, name, free.ID); err != nil || !ok {
		t.Fatalf("claim without a CPU quota = %v, %v", ok, err)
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
