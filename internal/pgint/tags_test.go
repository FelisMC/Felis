//go:build pgint

package pgint

import (
	"context"
	"errors"
	"slices"
	"testing"

	"felis.lolicon.best/internal/api"
)

func TestTagsSavedFromAnOldPageKeepTheNewerOnes(t *testing.T) {
	ctx := context.Background()
	name := "tags-" + suffix(t)
	seedOwnedServer(t, name, newUser(t, "user", "tags").ID, false)
	opened, theirs, mine := []string{}, []string{"survival"}, []string{"creative"}

	if err := repo.SetServerTags(ctx, name, theirs, opened); err != nil {
		t.Fatalf("first save: %v", err)
	}
	if err := repo.SetServerTags(ctx, name, mine, opened); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("tags saved from an old page: %v, want a conflict", err)
	}
	if stored, err := repo.ServerTags(ctx); err != nil || !slices.Equal(stored[name], theirs) {
		t.Fatalf("stored tags = %v, %v; want the first save", stored[name], err)
	}
	if err := repo.SetServerTags(ctx, name, theirs, opened); err != nil {
		t.Fatalf("repeating the first save: %v", err)
	}
	if err := repo.SetServerTags(ctx, name, mine, theirs); err != nil {
		t.Fatalf("save from the reloaded page: %v", err)
	}
	if err := repo.SetServerTags(ctx, "gone-"+name, mine, opened); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("tags of an unknown server: %v, want not found", err)
	}
}
