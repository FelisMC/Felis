//go:build pgint

package pgint

import (
	"context"
	"errors"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
)

// setDefaultQuota stores the default quota as PUT /settings/self-service does and removes it when the test ends.
func setDefaultQuota(t *testing.T, raw string) {
	t.Helper()
	ctx := context.Background()
	if err := repo.SetSetting(ctx, "self_service_quota", []byte(raw)); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM platform_settings WHERE key = 'self_service_quota'`)
	})
}

func seedOwnerless(t *testing.T, name string, memMB int) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(),
		`INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb) VALUES ($1, 0, $2, 1024)`, name, memMB); err != nil {
		t.Fatalf("seed %s: %v", name, err)
	}
}

func TestSeedOwnedServerRejectsLiveRowAndScopesDiscard(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "seedrace")
	other := newUser(t, "user", "seedother")
	setDefaultQuota(t, `{"enabled":true,"max_servers":2,"max_cpu_milli":null,"max_memory_mb":8192,"max_storage_gb":null}`)
	name := "dup-" + suffix(t)
	res := api.ResourceSpec{MemoryMB: 2048, StorageMB: 10240}

	wonAt, err := repo.SeedOwnedServer(ctx, name, name, u.ID, res)
	if err != nil {
		t.Fatalf("first SeedOwnedServer: %v", err)
	}
	if _, err := repo.SeedOwnedServer(ctx, name, name, u.ID, res); !errors.Is(err, api.ErrServerExists) {
		t.Fatalf("second SeedOwnedServer = %v, want ErrServerExists", err)
	}
	if err := repo.DiscardSeededServer(ctx, name, other.ID, wonAt); err != nil {
		t.Fatal(err)
	}
	if err := repo.DiscardSeededServer(ctx, name, u.ID, wonAt.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	rec, err := repo.ServerByName(ctx, name)
	if err != nil || rec.OwnerID != u.ID {
		t.Fatalf("mismatched discard removed live row: %+v (%v)", rec, err)
	}
	if bySub, err := repo.ServerBySubdomain(ctx, name); err != nil || bySub.Name != name {
		t.Fatalf("mismatched discard removed subdomain alias: %+v (%v)", bySub, err)
	}
}
