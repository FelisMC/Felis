//go:build pgint

package pgint

import (
	"context"
	"slices"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/reaper"
)

func TestOwnershipChangesKeepSettingsUntilRelease(t *testing.T) {
	ctx := context.Background()
	from, to, claimer := newUser(t, "user", "keep-from"), newUser(t, "user", "keep-to"), newUser(t, "user", "keep-claim")
	name := "keep-settings-" + suffix(t)
	seedOwnedServer(t, name, from.ID, false)
	if err := repo.SetServerTags(ctx, name, []string{"survival"}); err != nil {
		t.Fatal(err)
	}
	player := testUUID(t)
	mustExec(t, `INSERT INTO server_allowlist (server_name, mc_uuid) VALUES ($1, $2)`, name, player)
	settings := func() ([]string, bool) {
		t.Helper()
		tags, err := repo.ServerTags(ctx)
		if err != nil {
			t.Fatal(err)
		}
		allowed, err := repo.UUIDInAllowlist(ctx, name, player)
		if err != nil {
			t.Fatal(err)
		}
		return tags[name], allowed
	}

	if _, _, err := repo.AssignServer(ctx, name, to.ID, api.ResourceSpec{CPUMilli: 100, MemoryMB: 128, StorageMB: 1}, true); err != nil {
		t.Fatal(err)
	}
	if tags, allowed := settings(); !slices.Equal(tags, []string{"survival"}) || !allowed {
		t.Fatalf("after assignment tags=%v allowlisted=%v; want both kept", tags, allowed)
	}

	if err := reaper.NewPGStore(db).ReleaseWorld(ctx, name, time.Now(), func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.ClaimServer(ctx, name, claimer.ID); err != nil || !ok {
		t.Fatalf("claim after release = %v, %v", ok, err)
	}
	if tags, allowed := settings(); len(tags) != 0 || allowed {
		t.Fatalf("after release and claim tags=%v allowlisted=%v; want the former owner's settings gone", tags, allowed)
	}
}
