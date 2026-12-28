//go:build pgint

package pgint

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/store"
)

func newLinkCode(t *testing.T, mcUUID string) string {
	t.Helper()
	code := "L" + strings.ToUpper(suffix(t)[:7])
	if err := repo.CreateLinkCode(context.Background(), code, mcUUID, "mojang", mustNow().Add(10*time.Minute)); err != nil {
		t.Fatalf("CreateLinkCode: %v", err)
	}
	return code
}

func linkByLookup(t *testing.T, userID, mcUUID string) {
	t.Helper()
	if err := repo.LinkAccount(context.Background(), userID, mcUUID, "mojang"); err != nil {
		t.Fatalf("LinkAccount: %v", err)
	}
}

func linkByCode(t *testing.T, userID, mcUUID string) {
	t.Helper()
	if _, _, err := repo.VerifyLinkCode(context.Background(), userID, newLinkCode(t, mcUUID), mustNow()); err != nil {
		t.Fatalf("VerifyLinkCode: %v", err)
	}
}

func assertLinkedTo(t *testing.T, mcUUID, want string) {
	t.Helper()
	if got, err := repo.UserByMCUUID(context.Background(), mcUUID); err != nil || got != want {
		t.Fatalf("holder of %s = %q, %v; want %q", mcUUID, got, err, want)
	}
}

func TestAnInGameCodeReplacesOnlyAnUnprovenStaffLink(t *testing.T) {
	ctx := context.Background()
	admin, player := newUser(t, "admin", "lnk-staff"), newUser(t, "user", "lnk-player")
	lookedUp, proven := testUUID(t), testUUID(t)
	linkByLookup(t, admin.ID, lookedUp)
	linkByCode(t, admin.ID, proven)

	if _, _, err := repo.VerifyLinkCode(ctx, player.ID, newLinkCode(t, lookedUp), mustNow()); err != nil {
		t.Fatalf("the player's code on a role the admin only looked up: %v", err)
	}
	assertLinkedTo(t, lookedUp, player.ID)
	if _, _, err := repo.VerifyLinkCode(ctx, player.ID, newLinkCode(t, proven), mustNow()); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("a code on a role the admin proved = %v, want ErrConflict", err)
	}
	assertLinkedTo(t, proven, admin.ID)
}

func TestSignInDropsAnUnprovenStaffLinkOnlyOnRequest(t *testing.T) {
	ctx := context.Background()
	admin := newUser(t, "admin", "lnk-staff")
	lookedUp, proven := testUUID(t), testUUID(t)
	linkByLookup(t, admin.ID, lookedUp)
	linkByCode(t, admin.ID, proven)

	code := newLinkCode(t, lookedUp)
	if _, err := repo.RedeemPlayerBindCode(ctx, "lnk-new-"+suffix(t), code, false, mustNow()); !errors.Is(err, api.ErrStaffLinkUnproven) {
		t.Fatalf("sign-in with a role the admin only looked up = %v, want ErrStaffLinkUnproven", err)
	}
	assertLinkedTo(t, lookedUp, admin.ID)
	playerID := "lnk-new-" + suffix(t)
	b, err := repo.RedeemPlayerBindCode(ctx, playerID, code, true, mustNow())
	if err != nil || b.UserID != playerID || b.ReplacedStaffID != admin.ID {
		t.Fatalf("sign-in of a player who is not staff = %+v, %v; want %q in place of %q", b, err, playerID, admin.ID)
	}
	assertLinkedTo(t, lookedUp, playerID)

	if _, err := repo.RedeemPlayerBindCode(ctx, "lnk-new-"+suffix(t), newLinkCode(t, proven), true, mustNow()); !errors.Is(err, api.ErrPlayerBindForbidden) {
		t.Fatalf("sign-in with a role the admin proved = %v, want ErrPlayerBindForbidden", err)
	}
	assertLinkedTo(t, proven, admin.ID)
}

func TestRefusedSignInKeepsTheUnprovenStaffLink(t *testing.T) {
	ctx := context.Background()
	admin, mcUUID := newUser(t, "admin", "lnk-staff"), testUUID(t)
	linkByLookup(t, admin.ID, mcUUID)
	mustExec(t, `INSERT INTO users (id, username, role) VALUES ($1, $2, 'user')`, "lnk-old-"+suffix(t), mcUUID)

	if _, err := repo.RedeemPlayerBindCode(ctx, "lnk-new-"+suffix(t), newLinkCode(t, mcUUID), true, mustNow()); !errors.Is(err, api.ErrPlayerAccountRetired) {
		t.Fatalf("sign-in while an old account holds the player's username = %v, want ErrPlayerAccountRetired", err)
	}
	assertLinkedTo(t, mcUUID, admin.ID)
}

func TestLinkOnlyCodeOpensNoExistingAccount(t *testing.T) {
	ctx := context.Background()
	player, linked, unlinked := newUser(t, "user", "lnk-player"), testUUID(t), testUUID(t)
	linkByCode(t, player.ID, linked)
	linkOnlyCode := func(mcUUID string) string {
		t.Helper()
		code := "M" + strings.ToUpper(suffix(t)[:7])
		if err := repo.CreateLinkOnlyCode(ctx, code, mcUUID, "mojang", mustNow().Add(10*time.Minute)); err != nil {
			t.Fatalf("CreateLinkOnlyCode: %v", err)
		}
		return code
	}

	if b, err := repo.RedeemPlayerBindCode(ctx, "lnk-new-"+suffix(t), linkOnlyCode(linked), false, mustNow()); !errors.Is(err, api.ErrCodeLinkOnly) {
		t.Fatalf("sign-in to an existing account = %+v, %v; want ErrCodeLinkOnly", b, err)
	}
	if _, _, err := repo.VerifyLinkCode(ctx, player.ID, linkOnlyCode(unlinked), mustNow()); err != nil {
		t.Fatalf("link on the account page: %v", err)
	}
	assertLinkedTo(t, unlinked, player.ID)
}

func TestProfileLinkBehindADemotionIsRefused(t *testing.T) {
	ctx := context.Background()
	admin, mcUUID := newUser(t, "admin", "lnk-demoted"), testUUID(t)
	demotion, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer demotion.Rollback()
	if _, err := demotion.Exec(`UPDATE users SET role = 'user' WHERE id = $1`, admin.ID); err != nil {
		t.Fatalf("demote: %v", err)
	}
	linked := make(chan error, 1)
	go func() { linked <- repo.LinkStaffAccount(ctx, admin.ID, mcUUID, "mojang") }()
	waitForLockWait(t, "SELECT 1 FROM users")
	if err := demotion.Commit(); err != nil {
		t.Fatalf("commit the demotion: %v", err)
	}
	if err := <-linked; !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("link behind the demotion = %v, want ErrNotFound", err)
	}
	if rowExists(t, `SELECT 1 FROM account_links WHERE mc_uuid = $1`, mcUUID) {
		t.Fatal("the refused link was stored")
	}
}

func TestCodesOfOnePlayerRedeemedTogetherEndInOneAccount(t *testing.T) {
	ctx := context.Background()
	other, mcUUID := newUser(t, "user", "lnk-other"), testUUID(t)
	codes := []string{newLinkCode(t, mcUUID), newLinkCode(t, mcUUID), newLinkCode(t, mcUUID)}

	hold, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer hold.Rollback()
	if _, err := hold.Exec(`LOCK TABLE account_links IN SHARE MODE`); err != nil {
		t.Fatalf("lock: %v", err)
	}
	type signIn struct {
		userID string
		err    error
	}
	signIns, verified := make(chan signIn, 2), make(chan error, 1)
	for _, code := range codes[:2] {
		newID := "lnk-new-" + suffix(t)
		go func() {
			b, err := repo.RedeemPlayerBindCode(ctx, newID, code, false, mustNow())
			signIns <- signIn{b.UserID, err}
		}()
	}
	go func() {
		_, _, err := repo.VerifyLinkCode(ctx, other.ID, codes[2], mustNow())
		verified <- err
	}()
	waitForLockWaiters(t, "", 3)
	if err := hold.Commit(); err != nil {
		t.Fatalf("release: %v", err)
	}

	a, b := <-signIns, <-signIns
	if a.err != nil || b.err != nil || a.userID != b.userID {
		t.Fatalf("sign-ins = %+v and %+v, want one account", a, b)
	}
	assertLinkedTo(t, mcUUID, a.userID)
	err = <-verified
	if a.userID == other.ID && err != nil {
		t.Fatalf("the account page got the link but answered %v", err)
	}
	if a.userID != other.ID && !errors.Is(err, api.ErrConflict) {
		t.Fatalf("the account page answered %v for a role of another account, want ErrConflict", err)
	}
}

func TestUpgradeKeepsOnlyProvenLinksConfirmed(t *testing.T) {
	ctx := context.Background()
	drv, ms := emptySchema(t)
	var released []store.Migration
	for _, m := range ms {
		if m.Version <= 47 {
			released = append(released, m)
		}
	}
	if _, err := store.Up(ctx, drv, released); err != nil {
		t.Fatalf("migrate to v0.1.0: %v", err)
	}

	linkedAt := mustNow().Add(-time.Hour)
	audit := func(userID, actor, action, target string, after time.Duration) {
		t.Helper()
		if _, err := drv.DB().Exec(
			`INSERT INTO audit_logs (actor, source, action, server_name, actor_user_id, created_at) VALUES ($1, 'external', $2, $3, $4, $5)`,
			actor, action, target, userID, linkedAt.Add(after)); err != nil {
			t.Fatalf("audit %s: %v", action, err)
		}
	}
	uuids := map[string]string{}
	for _, u := range []struct{ id, role string }{
		{"owner", "owner"}, {"looked-up", "admin"}, {"linked-by-owner", "admin"}, {"no-record", "admin"}, {"by-code", "admin"}, {"player", "user"},
	} {
		uuids[u.id] = testUUID(t)
		if _, err := drv.DB().Exec(`INSERT INTO users (id, username, role) VALUES ($1, $1, $2)`, u.id, u.role); err != nil {
			t.Fatalf("user %s: %v", u.id, err)
		}
		if _, err := drv.DB().Exec(`INSERT INTO account_links (user_id, mc_uuid, verified_at) VALUES ($1, $2, $3)`, u.id, uuids[u.id], linkedAt); err != nil {
			t.Fatalf("link %s: %v", u.id, err)
		}
	}
	audit("owner", "owner", "account.link", "", time.Second)
	audit("looked-up", "looked-up", "account.link_profile", "", time.Second)
	audit("looked-up", "looked-up", "account.link", "", time.Minute)
	audit("owner", "owner", "user.link_account", "linked-by-owner", time.Second)
	audit("linked-by-owner", "linked-by-owner", "account.link", "", time.Minute)
	audit("by-code", "by-code", "account.link", "", time.Second)
	audit("player", "mc:"+uuids["player"], "account.bind_redeem", "", time.Second)

	if _, err := store.Up(ctx, drv, ms); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	for id, want := range map[string]bool{
		"owner": true, "looked-up": false, "linked-by-owner": false, "no-record": false, "by-code": true, "player": true,
	} {
		var confirmed bool
		if err := drv.DB().QueryRow(`SELECT confirmed FROM account_links WHERE user_id = $1`, id).Scan(&confirmed); err != nil || confirmed != want {
			t.Errorf("link of %s confirmed = %v, %v; want %v", id, confirmed, err, want)
		}
	}
}

func TestUpgradeKeepsLinksThatHaveNoPlayerName(t *testing.T) {
	ctx := context.Background()
	drv, ms := emptySchema(t)
	var earlier []store.Migration
	for _, m := range ms {
		if m.Version <= 66 {
			earlier = append(earlier, m)
		}
	}
	if _, err := store.Up(ctx, drv, earlier); err != nil {
		t.Fatalf("migrate to the release before player names: %v", err)
	}
	mcUUID := testUUID(t)
	if _, err := drv.DB().Exec(`INSERT INTO users (id, username, role) VALUES ('player', $1, 'user')`, mcUUID); err != nil {
		t.Fatalf("user: %v", err)
	}
	if _, err := drv.DB().Exec(`INSERT INTO account_links (user_id, mc_uuid, verified_at, confirmed) VALUES ('player', $1, $2, true)`, mcUUID, mustNow()); err != nil {
		t.Fatalf("link: %v", err)
	}

	if _, err := store.Up(ctx, drv, ms); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	upgraded := api.NewPGRepo(drv.DB())
	links, err := upgraded.ListUserLinks(ctx, "player")
	if err != nil || len(links) != 1 || links[0].MCUUID != mcUUID || !links[0].Confirmed || links[0].PlayerName != "" {
		t.Fatalf("links after the upgrade = %+v, %v; want the confirmed link without a name", links, err)
	}
	if users, _, err := upgraded.ListUsers(ctx, api.ListUsersOpts{}); err != nil || len(users) != 1 || users[0].Username != mcUUID {
		t.Fatalf("users after the upgrade = %+v, %v; want the player", users, err)
	}

	if err := upgraded.SavePlayerName(ctx, mcUUID, "Stone_Miner"); err != nil {
		t.Fatalf("SavePlayerName: %v", err)
	}
	found, _, err := upgraded.ListUsers(ctx, api.ListUsersOpts{Query: "stone_m"})
	if err != nil || len(found) != 1 || found[0].ID != "player" || found[0].PlayerName != "Stone_Miner" {
		t.Fatalf("search by the player's name = %+v, %v; want the player", found, err)
	}
}
