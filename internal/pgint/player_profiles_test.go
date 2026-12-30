//go:build pgint

package pgint

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"felis.lolicon.best/internal/api"
)

func TestPlayersByNameFindsWhoLastLoggedInUnderTheName(t *testing.T) {
	ctx := context.Background()
	first, second, tail := testUUID(t), testUUID(t), suffix(t)
	name, renamed, unknown := "S"+tail, "A"+tail, "U"+tail
	login := func(id, gameName string) {
		t.Helper()
		if err := repo.SavePlayerProfile(ctx, id, gameName, ""); err != nil {
			t.Fatalf("login of %s: %v", gameName, err)
		}
	}
	find := func(when string, want map[string]string) {
		t.Helper()
		got, err := repo.PlayersByName(ctx, []string{name, strings.ToUpper(name), renamed, unknown})
		if err != nil || !maps.Equal(got, want) {
			t.Fatalf("%s: players = %v, %v; want %v", when, got, err, want)
		}
	}
	find("before any login", map[string]string{})
	login(first, name)
	find("after one login", map[string]string{name: first, strings.ToUpper(name): first})
	login(first, renamed)
	login(second, name)
	find("after the name went to another player", map[string]string{name: second, strings.ToUpper(name): second, renamed: first})
	login(first, name)
	find("after the first player took the name back", map[string]string{name: first, strings.ToUpper(name): first})
}

func TestPlayerSkinIsThatOfTheLatestLogin(t *testing.T) {
	ctx := context.Background()
	id := testUUID(t)
	if skin, err := repo.PlayerSkin(ctx, id); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("skin before any login = %q, %v; want ErrNotFound", skin, err)
	}
	for _, want := range []string{"https://skins.example/a.png", "https://skins.example/b.png", ""} {
		if err := repo.SavePlayerProfile(ctx, id, "Steve", want); err != nil {
			t.Fatalf("login: %v", err)
		}
		if skin, err := repo.PlayerSkin(ctx, id); err != nil || skin != want {
			t.Fatalf("skin = %q, %v; want %q", skin, err, want)
		}
	}
}

func TestUsersShowTheLinkedPlayerTheyAreNamedAfter(t *testing.T) {
	ctx := context.Background()
	user := newUser(t, "user", "avatar")
	shown := func(when, wantUUID, wantName string) {
		t.Helper()
		detail, err := repo.UserDetail(ctx, user.ID)
		if err != nil || detail.MCUUID != wantUUID || detail.PlayerName != wantName {
			t.Fatalf("%s: detail = %+v, %v; want player %s %q", when, detail, err, wantUUID, wantName)
		}
		users, _, err := repo.ListUsers(ctx, api.ListUsersOpts{Query: user.Username})
		if err != nil || len(users) != 1 || users[0].MCUUID != wantUUID || users[0].PlayerName != wantName {
			t.Fatalf("%s: list = %+v, %v; want player %s %q", when, users, err, wantUUID, wantName)
		}
	}
	shown("without a link", "", "")
	first, second := testUUID(t), testUUID(t)
	for _, id := range []string{first, second} {
		if err := repo.LinkAccount(ctx, user.ID, id, "mojang"); err != nil {
			t.Fatalf("link: %v", err)
		}
	}
	shown("before either player logged in", first, "")
	if err := repo.SavePlayerName(ctx, second, "Alex"); err != nil {
		t.Fatalf("SavePlayerName: %v", err)
	}
	shown("after the second player logged in", second, "Alex")
}
