//go:build pgint

package pgint

import (
	"context"
	"errors"
	"slices"
	"testing"

	"felis.lolicon.best/internal/api"
)

func TestNobodyClaimsAProgram(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "progclaim")
	name := "pc-" + suffix(t)
	if err := repo.SeedProgram(ctx, name, api.ResourceSpec{MemoryMB: 128, StorageMB: 1024}); err != nil {
		t.Fatal(err)
	}
	if claimed, err := repo.ClaimServer(ctx, name, u.ID); claimed || !errors.Is(err, api.ErrNotFound) {
		t.Errorf("claiming a program = %v, %v", claimed, err)
	}
	listed, err := repo.MyServers(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(listed, func(s api.MyServerView) bool { return s.Name == name }) {
		t.Error("a program is listed among the servers to claim")
	}
}
