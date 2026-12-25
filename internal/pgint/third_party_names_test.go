//go:build pgint

package pgint

import (
	"context"
	"errors"
	"testing"

	"felis.lolicon.best/internal/api"
)

func TestThirdPartyNameReturnsTheLastOneForTheProfileNameAndSources(t *testing.T) {
	ctx := context.Background()
	id := testUUID(t)
	save := func(profile, game, sources string) {
		t.Helper()
		if err := repo.SaveThirdPartyName(ctx, id, profile, game, sources); err != nil {
			t.Fatalf("save %s as %s: %v", profile, game, err)
		}
	}
	missing := func(profile, sources, when string) {
		t.Helper()
		if got, err := repo.ThirdPartyName(ctx, id, profile, sources); !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("%s: name = %q, %v; want ErrNotFound", when, got, err)
		}
	}
	missing("Steve", "mojang-off", "unknown player")
	for _, game := range []string{"LS_Steve", "LS_Steve", "Steve"} {
		save("Steve", game, "mojang-off")
		if got, err := repo.ThirdPartyName(ctx, id, "Steve", "mojang-off"); err != nil || got != game {
			t.Fatalf("name = %q, %v; want %q", got, err, game)
		}
	}
	missing("Steve", "mojang-on", "after the sources changed")
	save("Steve", "Steve", "mojang-on")
	if got, err := repo.ThirdPartyName(ctx, id, "Steve", "mojang-on"); err != nil || got != "Steve" {
		t.Fatalf("name decided again under the new sources = %q, %v; want Steve", got, err)
	}
	save("Alex", "Alex", "mojang-on")
	missing("Steve", "mojang-on", "after a rename")
}
