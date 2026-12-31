//go:build pgint

package pgint

import (
	"context"
	"errors"
	"slices"
	"testing"

	"felis.lolicon.best/internal/api"
)

func TestProgramsCountTowardsTheQuotaOfTheirOwner(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "progquota")
	setDefaultQuota(t, `{"enabled":true,"max_servers":2,"max_cpu_milli":null,"max_memory_mb":1024,"max_storage_gb":null}`)
	small := api.ResourceSpec{MemoryMB: 128, StorageMB: 1024}
	if _, err := repo.SeedProgram(ctx, "pq-a-"+suffix(t), u.ID, small); err != nil {
		t.Fatalf("first program: %v", err)
	}
	if _, err := repo.SeedProgram(ctx, "pq-b-"+suffix(t), u.ID, api.ResourceSpec{MemoryMB: 1024, StorageMB: 1024}); !errors.Is(err, api.ErrQuotaExceeded) {
		t.Errorf("a program over the memory quota = %v, want ErrQuotaExceeded", err)
	}
	if _, err := repo.SeedProgram(ctx, "pq-c-"+suffix(t), u.ID, small); err != nil {
		t.Fatalf("second program: %v", err)
	}
	name := "pq-d-" + suffix(t)
	if _, err := repo.SeedOwnedServer(ctx, name, name, u.ID, small); !errors.Is(err, api.ErrQuotaExceeded) {
		t.Errorf("a server beside two programs = %v, want ErrQuotaExceeded", err)
	}
}

func TestNobodyClaimsAProgram(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "progclaim")
	name := "pc-" + suffix(t)
	if _, err := repo.SeedProgram(ctx, name, "", api.ResourceSpec{MemoryMB: 128, StorageMB: 1024}); err != nil {
		t.Fatal(err)
	}
	if claimed, err := repo.ClaimServer(ctx, name, u.ID); claimed || !errors.Is(err, api.ErrNotFound) {
		t.Errorf("claiming a program of the staff = %v, %v", claimed, err)
	}
	listed, err := repo.MyServers(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(listed, func(s api.MyServerView) bool { return s.Name == name }) {
		t.Error("a program is listed among the servers to claim")
	}
}

func TestAClosedAccountsProgramsAreDeletedAndItsServersReleased(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "progclose")
	setDefaultQuota(t, `{"enabled":true,"max_servers":null,"max_cpu_milli":null,"max_memory_mb":null,"max_storage_gb":null}`)
	program, server := "px-"+suffix(t), "sx-"+suffix(t)
	res := api.ResourceSpec{MemoryMB: 128, StorageMB: 1024}
	if _, err := repo.SeedProgram(ctx, program, u.ID, res); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SeedOwnedServer(ctx, server, server, u.ID, res); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteUser(ctx, u.ID, "pgint", func(context.Context, string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for name, wantDelete := range map[string]bool{program: true, server: false} {
		rec, err := repo.ServerByName(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if rec.Retire == nil || rec.Retire.Delete != wantDelete {
			t.Errorf("%s of the closed account: %+v, want deletion %v", name, rec.Retire, wantDelete)
		}
	}
}
