//go:build pgint

package pgint

import (
	"context"
	"errors"
	"strings"
	"testing"

	"felis.lolicon.best/internal/api"
)

func TestThirdPartyNameReturnsTheLastOneForTheProfileNameAndSources(t *testing.T) {
	ctx := context.Background()
	id, tail := testUUID(t), suffix(t)
	steve, prefixedSteve, alex := "S"+tail, "LS_S"+tail, "A"+tail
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
	missing(steve, "mojang-off", "unknown player")
	for _, game := range []string{prefixedSteve, prefixedSteve, strings.ToLower(prefixedSteve), steve} {
		save(steve, game, "mojang-off")
		if got, err := repo.ThirdPartyName(ctx, id, steve, "mojang-off"); err != nil || got != game {
			t.Fatalf("name = %q, %v; want %q", got, err, game)
		}
	}
	missing(steve, "mojang-on", "after the sources changed")
	save(steve, steve, "mojang-on")
	if got, err := repo.ThirdPartyName(ctx, id, steve, "mojang-on"); err != nil || got != steve {
		t.Fatalf("name decided again under the new sources = %q, %v; want %q", got, err, steve)
	}
	save(alex, alex, "mojang-on")
	missing(steve, "mojang-on", "after a rename")
}

func TestThirdPartyNameStaysWithItsFirstPlayer(t *testing.T) {
	ctx := context.Background()
	holder, other, tail := testUUID(t), testUUID(t), suffix(t)
	name, renamed := "S"+tail, "A"+tail
	for _, game := range []string{name, renamed} {
		if err := repo.SaveThirdPartyName(ctx, holder, game, game, "sources"); err != nil {
			t.Fatalf("save %s: %v", game, err)
		}
	}
	for _, game := range []string{name, strings.ToUpper(name), renamed} {
		if err := repo.SaveThirdPartyName(ctx, other, game, game, "sources"); !errors.Is(err, api.ErrConflict) {
			t.Fatalf("a second player takes %s: %v, want ErrConflict", game, err)
		}
	}
	if got, err := repo.ThirdPartyName(ctx, other, name, "sources"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("the refused player has the name %q, %v; want ErrNotFound", got, err)
	}
	for player, want := range map[string]bool{holder: true, other: false} {
		if held, err := repo.HoldsThirdPartyName(ctx, player, strings.ToUpper(name)); err != nil || held != want {
			t.Fatalf("%s holds the earlier name = %v, %v; want %v", player, held, err, want)
		}
	}
	if err := repo.SaveThirdPartyName(ctx, holder, name, name, "sources"); err != nil {
		t.Fatalf("the first player returns to %s: %v", name, err)
	}
	if got, err := repo.ThirdPartyName(ctx, holder, name, "sources"); err != nil || got != name {
		t.Fatalf("name after the return = %q, %v; want %q", got, err, name)
	}
}
