//go:build pgint

package pgint

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestModTagsEndWithTheirServer(t *testing.T) {
	ctx := context.Background()
	name := "modtags-" + suffix(t)
	tag := name + ":mallets"
	seedOwnedServer(t, name, newUser(t, "user", "modtags").ID, false)

	want := func(when string, served, read bool) {
		t.Helper()
		servers, err := repo.ModTags(ctx)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if got := slices.ContainsFunc(servers, func(tags map[string][]string) bool { return slices.Contains(tags["tags/item"], tag) }); got != served {
			t.Errorf("%s: the proxy gets the tag = %t, want %t", when, got, served)
		}
		at, err := repo.ModTagsReadAt(ctx)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if _, got := at[name]; got != read {
			t.Errorf("%s: the server counts as read = %t, want %t", when, got, read)
		}
	}

	for range 2 {
		if err := repo.SaveModTags(ctx, name, map[string][]string{"tags/item": {tag}}, time.Now()); err != nil {
			t.Fatalf("save: %v", err)
		}
	}
	want("after a scan", true, true)
	mustExec(t, `UPDATE servers SET deleted_at = now() WHERE name = $1`, name)
	want("after the deletion", false, false)
	if err := repo.SeedServer(ctx, name, name, 100, 128, 1); err != nil {
		t.Fatalf("a new server of the same name: %v", err)
	}
	want("for a new server of the same name", false, false)
	if err := repo.SaveModTags(ctx, "gone-"+name, map[string][]string{"tags/item": {tag}}, time.Now()); err != nil {
		t.Fatalf("a scan that ends after the deletion: %v", err)
	}
}
