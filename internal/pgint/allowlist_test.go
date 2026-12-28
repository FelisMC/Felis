//go:build pgint

package pgint

import (
	"context"
	"testing"
)

func TestRejoiningUpdatesTheNameButNotARevokedWakeRight(t *testing.T) {
	ctx := context.Background()
	name, player := "wake-"+suffix(t), testUUID(t)
	seedOwnerless(t, name, 128)
	join := func(playerName, want string, canWake bool) {
		t.Helper()
		if err := repo.RecordJoin(ctx, name, player, playerName); err != nil {
			t.Fatalf("RecordJoin(%q): %v", playerName, err)
		}
		entries, err := repo.ServerAllowlist(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].PlayerName != want || entries[0].CanWake != canWake {
			t.Fatalf("after joining as %q = %+v; want one entry named %q with can_wake %v", playerName, entries, want, canWake)
		}
	}
	join("", "", true)
	join("Stone_Miner", "Stone_Miner", true)
	if err := repo.SetAllowlistWake(ctx, name, player, false); err != nil {
		t.Fatal(err)
	}
	join("Iron_Miner", "Iron_Miner", false)
	join("", "Iron_Miner", false)
}
