//go:build pgint

package pgint

import (
	"context"
	"errors"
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
	if err := repo.SetServerTags(ctx, name, []string{"survival"}, nil); err != nil {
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

	if _, _, err := repo.AssignServer(ctx, name, to.ID, nil, api.ResourceSpec{CPUMilli: 100, MemoryMB: 128, StorageMB: 1}, true); err != nil {
		t.Fatal(err)
	}
	if tags, allowed := settings(); !slices.Equal(tags, []string{"survival"}) || !allowed {
		t.Fatalf("after assignment tags=%v allowlisted=%v; want both kept", tags, allowed)
	}

	helper := newUser(t, "user", "keep-helper")
	if _, err := repo.UpsertServerCollaborator(ctx, name, to.ID, helper.ID, api.CollabRoleManager, to.ID); err != nil {
		t.Fatal(err)
	}
	if err := reaper.NewPGStore(db).ReleaseWorld(ctx, name, time.Now(), func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if left, err := repo.ServerCollaborators(ctx, name); err != nil || len(left) != 0 {
		t.Fatalf("collaborators of the released server = %+v, %v; want none", left, err)
	}
	if ok, err := repo.ClaimServer(ctx, name, claimer.ID); err != nil || !ok {
		t.Fatalf("claim after release = %v, %v", ok, err)
	}
	if tags, allowed := settings(); len(tags) != 0 || allowed {
		t.Fatalf("after release and claim tags=%v allowlisted=%v; want the former owner's settings gone", tags, allowed)
	}
}

func TestCPUQuotaRefusesTheAssignmentOfAServerWithoutACPULimit(t *testing.T) {
	ctx := context.Background()
	capped := newUser(t, "user", "acpu-cap")
	name := "acpu-" + suffix(t)
	size := api.ResourceSpec{MemoryMB: 1024, StorageMB: 1}
	seedSized(t, name, "", size)
	cores := 2000
	if _, err := repo.SetQuotas(ctx, capped.ID, api.QuotaInput{MaxCPUMilli: &cores}, "pgint"); err != nil {
		t.Fatalf("SetQuotas: %v", err)
	}
	want := []api.QuotaExcess{{Resource: "cpu_milli", Limit: 2000, Unlimited: true}}
	if _, over, err := repo.AssignServer(ctx, name, capped.ID, nil, size, false); !errors.Is(err, api.ErrQuotaExceeded) || !slices.Equal(over, want) {
		t.Fatalf("assignment under a CPU quota = %+v, %v; want %+v and ErrQuotaExceeded", over, err, want)
	}
	if owner := serverOwner(t, name); owner != "" {
		t.Fatalf("the refused assignment made %q the owner", owner)
	}
	if _, _, err := repo.AssignServer(ctx, name, capped.ID, nil, size, true); err != nil || serverOwner(t, name) != capped.ID {
		t.Fatalf("assignment above the quota by choice = %v, owner %q", err, serverOwner(t, name))
	}
}

func TestOnlyOneOfTwoSimultaneousAssignmentsSucceeds(t *testing.T) {
	ctx := context.Background()
	from, a, b := newUser(t, "user", "twice-from"), newUser(t, "user", "twice-a"), newUser(t, "user", "twice-b")
	name := "twice-" + suffix(t)
	seedOwnedServer(t, name, from.ID, false)
	size := api.ResourceSpec{CPUMilli: 100, MemoryMB: 128, StorageMB: 1}

	type result struct {
		to  string
		err error
	}
	results := make(chan result, 2)
	for _, to := range []string{a.ID, b.ID} {
		go func() {
			_, _, err := repo.AssignServer(ctx, name, to, &from.ID, size, true)
			results <- result{to, err}
		}()
	}
	winner, conflicts := "", 0
	for range 2 {
		switch r := <-results; {
		case r.err == nil:
			winner = r.to
		case errors.Is(r.err, api.ErrConflict):
			conflicts++
		default:
			t.Fatalf("assignment to %s: %v", r.to, r.err)
		}
	}
	if owner := serverOwner(t, name); conflicts != 1 || owner != winner {
		t.Fatalf("%d of 2 assignments refused, owner %q, reported winner %q; want one refusal and the winner as owner", conflicts, owner, winner)
	}
}
