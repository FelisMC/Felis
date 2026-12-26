//go:build pgint

package pgint

import (
	"context"
	"errors"
	"testing"

	"felis.lolicon.best/internal/api"
)

func blacklisted(t *testing.T, mcUUID string) bool {
	t.Helper()
	barred, err := repo.IsUsernameBlacklisted(context.Background(), mcUUID)
	if err != nil {
		t.Fatalf("IsUsernameBlacklisted: %v", err)
	}
	return barred
}

func TestPlayerBlacklistBarsAndReleasesAnIdentity(t *testing.T) {
	ctx := context.Background()
	entry := api.BlacklistEntry{MCUUID: testUUID(t), Username: "griefer", Reason: "griefing", BlacklistedAt: mustNow()}

	if added, err := repo.AddPlayerBlacklist(ctx, entry); err != nil || !added {
		t.Fatalf("add = %v, %v; want a new entry", added, err)
	}
	if !blacklisted(t, entry.MCUUID) {
		t.Fatal("a listed identity can still log in")
	}
	again := entry
	again.Reason = "another reason"
	if added, err := repo.AddPlayerBlacklist(ctx, again); err != nil || added {
		t.Fatalf("add again = %v, %v; want no new entry", added, err)
	}
	entries, err := repo.ListPlayerBlacklist(ctx)
	if err != nil {
		t.Fatalf("ListPlayerBlacklist: %v", err)
	}
	var reason string
	for _, e := range entries {
		if e.MCUUID == entry.MCUUID {
			reason = e.Reason
		}
	}
	if reason != entry.Reason {
		t.Fatalf("listed reason = %q, want %q", reason, entry.Reason)
	}
	if err := repo.RemovePlayerBlacklist(ctx, entry.MCUUID); err != nil {
		t.Fatalf("RemovePlayerBlacklist: %v", err)
	}
	if blacklisted(t, entry.MCUUID) {
		t.Fatal("a removed identity is still barred")
	}
	if err := repo.RemovePlayerBlacklist(ctx, entry.MCUUID); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("remove again = %v, want ErrNotFound", err)
	}
}

func TestPlayerBlacklistRefusesStaffIdentities(t *testing.T) {
	ctx := context.Background()
	admin := newUser(t, "admin", "blk-staff")
	mcUUID := testUUID(t)
	if err := repo.LinkAccount(ctx, admin.ID, mcUUID, "mojang"); err != nil {
		t.Fatalf("LinkAccount: %v", err)
	}
	entry := api.BlacklistEntry{MCUUID: mcUUID, Reason: "griefing", BlacklistedAt: mustNow()}
	if added, err := repo.AddPlayerBlacklist(ctx, entry); err != nil || !added {
		t.Fatalf("add an identity an admin only looked up = %v, %v; want a new entry", added, err)
	}
	if err := repo.RemovePlayerBlacklist(ctx, mcUUID); err != nil {
		t.Fatalf("RemovePlayerBlacklist: %v", err)
	}
	mustExec(t, `UPDATE account_links SET confirmed = true WHERE mc_uuid = $1`, mcUUID)
	if _, err := repo.AddPlayerBlacklist(ctx, entry); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("add an admin's identity = %v, want ErrConflict", err)
	}
	if blacklisted(t, mcUUID) {
		t.Fatal("the refused identity was barred")
	}
}
