//go:build pgint

package pgint

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/reaper"
)

func seedOwnedServer(t *testing.T, name, ownerID string, deleted bool) {
	t.Helper()
	var deletedAt any
	if deleted {
		deletedAt = mustNow()
	}
	mustExec(t, `INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb, owner_id, deleted_at)
		VALUES ($1, 100, 128, 1, $2, $3)`, name, ownerID, deletedAt)
}

func serverOwner(t *testing.T, name string) string {
	t.Helper()
	var owner string
	if err := db.QueryRow(`SELECT COALESCE(owner_id, '') FROM servers WHERE name = $1`, name).Scan(&owner); err != nil {
		t.Fatalf("owner of %s: %v", name, err)
	}
	return owner
}

func liveMigrations(t *testing.T, sourceID string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM account_migrations WHERE source_user_id = $1 AND state <> 'redeemed'`,
		sourceID).Scan(&n); err != nil {
		t.Fatalf("count live migrations: %v", err)
	}
	return n
}

func startToCode(t *testing.T, sourceID, targetID, codeHash string, now, expiresAt time.Time) {
	t.Helper()
	ctx := context.Background()
	if err := repo.StartMigration(ctx, "mig-"+suffix(t), sourceID, now); err != nil {
		t.Fatalf("StartMigration: %v", err)
	}
	if err := repo.ConfirmMigration(ctx, sourceID, "passkey", "sess-src", now); err != nil {
		t.Fatalf("ConfirmMigration: %v", err)
	}
	if err := repo.IssueMigrationCode(ctx, sourceID, targetID, "sess-src", codeHash, now, expiresAt); err != nil {
		t.Fatalf("IssueMigrationCode: %v", err)
	}
}

func TestMigrationConfirmBelongsToOneSessionBriefly(t *testing.T) {
	ctx := context.Background()
	src := newUser(t, "user", "migw-src")
	dst := newUser(t, "user", "migw-dst")
	t0 := mustNow().Truncate(time.Second)
	const window = 10 * time.Minute
	if err := repo.StartMigration(ctx, "migw-"+suffix(t), src.ID, t0); err != nil {
		t.Fatalf("StartMigration: %v", err)
	}
	if err := repo.ConfirmMigration(ctx, src.ID, "passkey", "sess-a", t0); err != nil {
		t.Fatalf("confirm on a: %v", err)
	}
	if m, err := repo.MigrationForSource(ctx, src.ID); err != nil || m.ConfirmSession != "sess-a" {
		t.Fatalf("after confirm on a = %+v, %v; want it recorded against sess-a", m, err)
	}
	for _, bad := range []struct {
		what, session string
		at            time.Time
	}{
		{"another session", "sess-b", t0.Add(time.Minute)},
		{"a caller with no session", "", t0.Add(time.Minute)},
		{"the same session once the window closed", "sess-a", t0.Add(window)},
	} {
		if err := repo.IssueMigrationCode(ctx, src.ID, dst.ID, bad.session, "h-"+bad.session, bad.at, bad.at.Add(10*time.Minute)); !errors.Is(err, api.ErrConflict) {
			t.Fatalf("issue from %s = %v, want ErrConflict", bad.what, err)
		}
	}
	if err := repo.ConfirmMigration(ctx, src.ID, "passkey", "sess-a", t0.Add(window-time.Second)); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("confirm again on a while its confirmation holds = %v, want ErrConflict", err)
	}

	// Another session proves a factor of its own and takes the confirmation over.
	t1 := t0.Add(time.Minute)
	if err := repo.ConfirmMigration(ctx, src.ID, "email_otp", "sess-b", t1); err != nil {
		t.Fatalf("confirm on b: %v", err)
	}
	if err := repo.IssueMigrationCode(ctx, src.ID, dst.ID, "sess-a", "h-a", t1, t1.Add(10*time.Minute)); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("issue from a after b confirmed = %v, want ErrConflict", err)
	}
	issueAt := t1.Add(window - time.Second)
	if err := repo.IssueMigrationCode(ctx, src.ID, dst.ID, "sess-b", "h-b", issueAt, issueAt.Add(10*time.Minute)); err != nil {
		t.Fatalf("issue from b inside its window: %v", err)
	}

	// A live code stands until it expires; then a new step-up clears it.
	expiry := issueAt.Add(10 * time.Minute)
	if err := repo.ConfirmMigration(ctx, src.ID, "passkey", "sess-a", expiry.Add(-time.Second)); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("confirm over a live code = %v, want ErrConflict", err)
	}
	if err := repo.ConfirmMigration(ctx, src.ID, "passkey", "sess-a", expiry); err != nil {
		t.Fatalf("confirm once the code expired: %v", err)
	}
	m, err := repo.MigrationForSource(ctx, src.ID)
	if err != nil || m.State != "confirmed" || m.ConfirmSession != "sess-a" || m.TargetUserID != "" || m.CodeExpiresAt != nil {
		t.Fatalf("after confirming over the expired code = %+v, %v; want confirmed on a, no target, no code", m, err)
	}
	var hash sql.NullString
	if err := db.QueryRow(`SELECT code_hash FROM account_migrations WHERE id = $1`, m.ID).Scan(&hash); err != nil || hash.Valid {
		t.Fatalf("code hash after the new confirmation = %v, %v; want NULL", hash, err)
	}

	// The same session's own confirmation lapses too, and a fresh one replaces it.
	if err := repo.ConfirmMigration(ctx, src.ID, "passkey", "sess-a", expiry.Add(window)); err != nil {
		t.Fatalf("confirm again on a after its window: %v", err)
	}
}

func TestTheOwnerAccountCannotBeMigratedAway(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	ownerID, name := "usr-mo-"+sfx, "mig-owner-"+sfx
	if err := repo.UpsertOwner(ctx, ownerID, name, ""); err != nil {
		t.Fatalf("UpsertOwner: %v", err)
	}
	dst := newUser(t, "user", "mo-dst")
	t0 := mustNow()
	for _, step := range []func() error{
		func() error { return repo.StartMigration(ctx, "mo-"+sfx, ownerID, t0) },
		func() error { return repo.ConfirmMigration(ctx, ownerID, "passkey", "sess", t0) },
		func() error {
			return repo.IssueMigrationCode(ctx, ownerID, dst.ID, "sess", "h-mo-"+sfx, t0, t0.Add(10*time.Minute))
		},
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.RedeemMigration(ctx, dst.ID, "h-mo-"+sfx, t0.Add(time.Minute)); !errors.Is(err, api.ErrLinkCodeInvalid) {
		t.Fatalf("redeeming the owner's migration = %v, want ErrLinkCodeInvalid", err)
	}
	if d, err := repo.UserDetail(ctx, ownerID); err != nil || d.DeletedAt != nil {
		t.Fatalf("the owner after the refused redeem = %+v, %v; want it live", d, err)
	}
}

func TestHostRecoveryRevivesARetiredOwner(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	ownerID, name := "usr-ro-"+sfx, "retired-owner-"+sfx
	if err := repo.UpsertOwner(ctx, ownerID, name, ""); err != nil {
		t.Fatalf("UpsertOwner: %v", err)
	}
	mustExec(t, `UPDATE users SET deleted_at = now() WHERE id = $1`, ownerID)
	if err := repo.UpsertOwner(ctx, "usr-new-"+sfx, name, ""); err != nil {
		t.Fatalf("UpsertOwner on the retired account: %v", err)
	}
	if d, err := repo.UserDetail(ctx, ownerID); err != nil || d.DeletedAt != nil {
		t.Fatalf("the recovered owner = %+v, %v; want it live", d, err)
	}
}

func TestHostRecoveryKeepsTheOwnersEmailUnlessItIsReplaced(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	ownerID, name, addr := "usr-em-"+sfx, "mail-owner-"+sfx, "owner-"+sfx+"@example.net"
	if err := repo.UpsertOwner(ctx, ownerID, name, addr); err != nil {
		t.Fatalf("UpsertOwner: %v", err)
	}
	for _, tc := range []struct {
		name, entered, wantEmail string
		wantVerified             bool
	}{
		{"nothing entered", "", addr, true},
		{"same address in another case", strings.ToUpper(addr), strings.ToUpper(addr), true},
		{"another address", "new-" + addr, "new-" + addr, false},
	} {
		mustExec(t, `UPDATE users SET email = $2, email_verified = true, owner_password_hash = 'hash' WHERE id = $1`, ownerID, addr)
		mustExec(t, `INSERT INTO user_totp (user_id, secret_enc) VALUES ($1, 'secret')`, ownerID)
		if err := repo.UpsertOwner(ctx, "usr-ignored-"+sfx, name, tc.entered); err != nil {
			t.Fatalf("%s: UpsertOwner: %v", tc.name, err)
		}
		var email string
		var verified, passwordLeft, totpLeft bool
		if err := db.QueryRowContext(ctx,
			`SELECT COALESCE(email, ''), email_verified, owner_password_hash IS NOT NULL,
			        EXISTS(SELECT 1 FROM user_totp WHERE user_id = users.id)
			   FROM users WHERE id = $1`, ownerID).Scan(&email, &verified, &passwordLeft, &totpLeft); err != nil {
			t.Fatal(err)
		}
		if email != tc.wantEmail || verified != tc.wantVerified {
			t.Errorf("%s: email = %q verified=%v, want %q verified=%v", tc.name, email, verified, tc.wantEmail, tc.wantVerified)
		}
		if passwordLeft || totpLeft {
			t.Errorf("%s: password left=%v, authenticator left=%v; the reset must drop both", tc.name, passwordLeft, totpLeft)
		}
	}
}

func TestHostRecoveryEndsTheOwnersExistingAccess(t *testing.T) {
	ctx := context.Background()
	sfx, now := suffix(t), mustNow()
	ownerID, name, device := "usr-ac-"+sfx, "access-owner-"+sfx, "device-"+sfx
	if err := repo.UpsertOwner(ctx, ownerID, name, ""); err != nil {
		t.Fatalf("UpsertOwner: %v", err)
	}
	session := newSession(t, ownerID, "recovery", now.Add(time.Hour))
	_, key := newKey(t, ownerID, "recovery", nil)
	if err := repo.UpsertTrustedDevice(ctx, ownerID, device, session, now, now.Add(time.Hour), 10); err != nil {
		t.Fatalf("UpsertTrustedDevice: %v", err)
	}

	if err := repo.UpsertOwner(ctx, "usr-ignored-"+sfx, name, ""); err != nil {
		t.Fatalf("UpsertOwner as recovery: %v", err)
	}
	if _, err := repo.SessionUser(ctx, session, now); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("session after the recovery = %v, want ErrNotFound", err)
	}
	if _, _, err := repo.APITokenUser(ctx, key, now); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("API key after the recovery = %v, want ErrNotFound", err)
	}
	if active, err := repo.IsTrustedDeviceActive(ctx, ownerID, device, now); err != nil || active {
		t.Errorf("remembered device after the recovery = %v, %v; want it forgotten", active, err)
	}
}

func TestUsernamesIgnoreCaseWhileOlderPairsKeepTheirOwn(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	lower, upper := "mixed-"+sfx, strings.ToUpper("mixed-"+sfx)
	mustExec(t, `INSERT INTO users (id, username, role) VALUES ($1, $1, 'user'), ($2, $2, 'user')`, lower, upper)
	for _, name := range []string{lower, upper} {
		if u, err := repo.UserByUsername(ctx, name); err != nil || u.ID != name {
			t.Errorf("sign-in as %s = %+v, %v; want that account", name, u, err)
		}
	}

	solo := newUser(t, "user", "solo")
	shouted := strings.ToUpper(solo.Username)
	if u, err := repo.UserByUsername(ctx, shouted); err != nil || u.ID != solo.ID {
		t.Errorf("sign-in as %s = %+v, %v; want %s", shouted, u, err, solo.Username)
	}
	if _, err := repo.CreateUser(ctx, api.CreateUserInput{Username: shouted, Role: "user"}, "pgint"); !errors.Is(err, api.ErrConflict) {
		t.Errorf("creating %s beside %s = %v, want ErrConflict", shouted, solo.Username, err)
	}
	if err := repo.InsertOperator(ctx, "usr-op-"+sfx, shouted, ""); !errors.Is(err, api.ErrConflict) {
		t.Errorf("creating the operator %s beside %s = %v, want ErrConflict", shouted, solo.Username, err)
	}
	other := newUser(t, "user", "renamed")
	if _, err := repo.UpdateUser(ctx, other.ID, api.UpdateUserInput{Username: &shouted}, "pgint"); !errors.Is(err, api.ErrConflict) {
		t.Errorf("renaming to %s beside %s = %v, want ErrConflict", shouted, solo.Username, err)
	}
	if _, err := repo.UpdateUser(ctx, solo.ID, api.UpdateUserInput{Username: &shouted}, "pgint"); err != nil {
		t.Errorf("changing the case of the own name: %v", err)
	}
}

func TestAQuotaSavedFromAnOldPageKeepsTheNewerOne(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "quota-stale")
	opened, err := repo.GetQuotas(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	memory, servers := 4096, 6
	saved, err := repo.SetQuotas(ctx, u.ID, api.QuotaInput{MaxMemoryMB: &memory, Revision: opened.Revision}, "pgint")
	if err != nil {
		t.Fatalf("first save: %v", err)
	}
	if _, err := repo.SetQuotas(ctx, u.ID, api.QuotaInput{MaxServers: &servers, Revision: opened.Revision}, "pgint"); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("second save from the same page = %v, want ErrConflict", err)
	}
	stored, err := repo.GetQuotas(ctx, u.ID)
	if err != nil || stored.MaxMemoryMB == nil || *stored.MaxMemoryMB != memory || stored.MaxServers != nil {
		t.Fatalf("stored quota = %+v, %v; want only the first save", stored, err)
	}
	both := api.QuotaInput{MaxMemoryMB: &memory, MaxServers: &servers, Revision: saved.Revision}
	if _, err := repo.SetQuotas(ctx, u.ID, both, "pgint"); err != nil {
		t.Fatalf("save on top of the present quota: %v", err)
	}
}

func TestMigrationUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	for round := 0; round < 5; round++ {
		src := newUser(t, "user", "migr-src")
		dst := newUser(t, "user", "migr-dst")
		srv := "mr-" + suffix(t)
		seedOwnedServer(t, srv, src.ID, false)
		startToCode(t, src.ID, dst.ID, "h-race", now, now.Add(10*time.Minute))

		var wg sync.WaitGroup
		errs := make([]error, 4)
		redeemed := make([]*api.RedeemedMigration, 4)
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				redeemed[i], errs[i] = repo.RedeemMigration(ctx, dst.ID, "h-race", now)
			}(i)
		}
		wg.Wait()
		won, lost := 0, 0
		for i, err := range errs {
			switch {
			case err == nil && slices.Equal(redeemed[i].Servers, []string{srv}):
				won++
			case errors.Is(err, api.ErrLinkCodeInvalid):
				lost++
			default:
				t.Fatalf("round %d: redeem %d = %+v, %v", round, i, redeemed[i], err)
			}
		}
		if won != 1 || lost != 3 {
			t.Fatalf("round %d: racing redeems: %d won, %d refused; want 1, 3", round, won, lost)
		}
		if owner := serverOwner(t, srv); owner != dst.ID {
			t.Fatalf("round %d: server owner = %s, want the target", round, owner)
		}
	}

	src := newUser(t, "user", "migs-src")
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = repo.StartMigration(ctx, "migs-"+suffix(t), src.ID, now)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("racing start %d: %v", i, err)
		}
	}
	if n := liveMigrations(t, src.ID); n != 1 {
		t.Fatalf("live migrations after 8 racing starts = %d, want 1", n)
	}
}

func waitForLockWait(t *testing.T, prefix string) {
	t.Helper()
	waitForLockWaiters(t, prefix, 1)
}

func waitForLockWaiters(t *testing.T, prefix string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND ltrim(query) LIKE $1 || '%'`,
			prefix).Scan(&n); err != nil {
			t.Fatalf("read pg_stat_activity: %v", err)
		}
		if n >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("fewer than %d statements %q waited on a lock within 5s", want, prefix)
}

func TestStartMigrationBehindARedeem(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	src := newUser(t, "user", "migb-src")
	dst := newUser(t, "user", "migb-dst")
	srv := "mbr-" + suffix(t)
	seedOwnedServer(t, srv, src.ID, false)
	startToCode(t, src.ID, dst.ID, "h-behind", now, now.Add(10*time.Minute))

	// Hold the source's server so the redeem stops after locking the migration row.
	hold, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer hold.Rollback()
	if _, err := hold.Exec(`SELECT 1 FROM servers WHERE name = $1 FOR UPDATE`, srv); err != nil {
		t.Fatalf("hold server: %v", err)
	}
	redeemed := make(chan error, 1)
	go func() {
		_, err := repo.RedeemMigration(ctx, dst.ID, "h-behind", now)
		redeemed <- err
	}()
	waitForLockWait(t, "SELECT name FROM servers WHERE owner_id")
	started := make(chan error, 1)
	go func() { started <- repo.StartMigration(ctx, "migb-"+suffix(t), src.ID, now) }()
	waitForLockWait(t, "DELETE FROM account_migrations")
	if err := hold.Commit(); err != nil {
		t.Fatalf("release server: %v", err)
	}
	if err := <-redeemed; err != nil {
		t.Fatalf("redeem: %v", err)
	}
	if err := <-started; !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("restart behind the redeem = %v, want ErrNotFound", err)
	}
	if n := liveMigrations(t, src.ID); n != 0 {
		t.Fatalf("live migrations for the retired source = %d, want 0", n)
	}
}

// untouched checks that a refused redeem left the source, its servers and session, and the issued code as they were.
func untouched(t *testing.T, what, srcID, session string, servers ...string) {
	t.Helper()
	for _, s := range servers {
		if owner := serverOwner(t, s); owner != srcID {
			t.Fatalf("%s moved %s to %s", what, s, owner)
		}
	}
	var live, sessionLive bool
	if err := db.QueryRow(`SELECT NOT disabled AND deleted_at IS NULL FROM users WHERE id = $1`, srcID).Scan(&live); err != nil {
		t.Fatalf("read source: %v", err)
	}
	if err := db.QueryRow(`SELECT revoked_at IS NULL FROM sessions WHERE token_hash = $1`, session).Scan(&sessionLive); err != nil {
		t.Fatalf("read source session: %v", err)
	}
	if !live || !sessionLive {
		t.Fatalf("%s: source live=%v, session live=%v; want both", what, live, sessionLive)
	}
	if m, err := repo.MigrationForSource(context.Background(), srcID); err != nil || m.State != "code_issued" {
		t.Fatalf("%s: migration = %+v, %v; want still code_issued", what, m, err)
	}
}

// holdLane takes a user's claim lane (ClaimServer's advisory lock) in a transaction the caller ends.
func holdLane(t *testing.T, userIDs ...string) *sql.Tx {
	t.Helper()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	for _, id := range userIDs {
		if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext($1))`, id); err != nil {
			tx.Rollback()
			t.Fatalf("hold lane: %v", err)
		}
	}
	return tx
}

func TestMigrationRedeemWaitsForClaims(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	n := func(v int) *int { return &v }
	for _, lane := range []string{"target", "source"} {
		src := newUser(t, "user", "migw-src")
		dst := newUser(t, "user", "migw-dst")
		sfx := suffix(t)
		mine, claimed := "mwa-"+sfx, "mwc-"+sfx
		seedOwnedServer(t, mine, src.ID, false)
		seedOwnedServer(t, "mwown-"+sfx, dst.ID, false)
		mustExec(t, `INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb) VALUES ($1, 100, 128, 1)`, claimed)
		if _, err := repo.SetQuotas(ctx, dst.ID, api.QuotaInput{MaxServers: n(2)}, "pgint"); err != nil {
			t.Fatalf("SetQuotas: %v", err)
		}
		session := newSession(t, src.ID, "migw-src", now.Add(time.Hour))
		startToCode(t, src.ID, dst.ID, "h-wait", now, now.Add(10*time.Minute))
		claimer := dst.ID
		if lane == "source" {
			claimer = src.ID
		}

		hold := holdLane(t, claimer)
		redeemed := make(chan error, 1)
		go func() {
			_, err := repo.RedeemMigration(ctx, dst.ID, "h-wait", now)
			redeemed <- err
		}()
		waitForLockWait(t, "SELECT pg_advisory_xact_lock")
		if _, err := hold.Exec(`UPDATE servers SET owner_id = $2 WHERE name = $1`, claimed, claimer); err != nil {
			t.Fatalf("%s claim: %v", lane, err)
		}
		if err := hold.Commit(); err != nil {
			t.Fatalf("%s claim commit: %v", lane, err)
		}
		if err := <-redeemed; !errors.Is(err, api.ErrQuotaExceeded) {
			t.Fatalf("redeem behind a %s claim = %v, want ErrQuotaExceeded", lane, err)
		}
		untouched(t, "a redeem behind a "+lane+" claim", src.ID, session, mine)
	}
}

func TestMigrationRefusesAServerWithoutACPULimitUnderACPUQuota(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	src, dst := newUser(t, "user", "migc-src"), newUser(t, "user", "migc-dst")
	srv := "mcpu-" + suffix(t)
	seedOwnedServer(t, srv, src.ID, false)
	mustExec(t, `UPDATE servers SET cached_cpu_milli = 0 WHERE name = $1`, srv)
	cores := 2000
	if _, err := repo.SetQuotas(ctx, dst.ID, api.QuotaInput{MaxCPUMilli: &cores}, "pgint"); err != nil {
		t.Fatalf("SetQuotas: %v", err)
	}
	session := newSession(t, src.ID, "migc-src", now.Add(time.Hour))
	startToCode(t, src.ID, dst.ID, "h-cpu", now, now.Add(10*time.Minute))
	if _, err := repo.RedeemMigration(ctx, dst.ID, "h-cpu", now); !errors.Is(err, api.ErrCPUQuotaRequired) {
		t.Fatalf("redeem with a server without a CPU limit = %v, want ErrCPUQuotaRequired", err)
	}
	untouched(t, "the refused redeem", src.ID, session, srv)

	mustExec(t, `UPDATE servers SET cached_cpu_milli = 1000 WHERE name = $1`, srv)
	if _, err := repo.RedeemMigration(ctx, dst.ID, "h-cpu", now); err != nil {
		t.Fatalf("redeem after the CPU limit was set: %v", err)
	}
	if owner := serverOwner(t, srv); owner != dst.ID {
		t.Fatalf("server owner after the redeem = %s, want the target", owner)
	}
}

func TestCrossingMigrationsDoNotDeadlock(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	x := newUser(t, "user", "migx-a")
	y := newUser(t, "user", "migx-b")
	sfx := suffix(t)
	seedOwnedServer(t, "mxa-"+sfx, x.ID, false)
	seedOwnedServer(t, "mxb-"+sfx, y.ID, false)
	startToCode(t, x.ID, y.ID, "h-x", now, now.Add(10*time.Minute))
	startToCode(t, y.ID, x.ID, "h-y", now, now.Add(10*time.Minute))

	hold := holdLane(t, x.ID, y.ID)
	errs := make(chan error, 2)
	go func() { _, err := repo.RedeemMigration(ctx, y.ID, "h-x", now); errs <- err }()
	go func() { _, err := repo.RedeemMigration(ctx, x.ID, "h-y", now); errs <- err }()
	waitForLockWaiters(t, "SELECT pg_advisory_xact_lock", 2)
	if err := hold.Commit(); err != nil {
		t.Fatalf("release lanes: %v", err)
	}
	redeemed, refused := 0, 0
	for i := 0; i < 2; i++ {
		switch err := <-errs; {
		case err == nil:
			redeemed++
		case errors.Is(err, api.ErrLinkCodeInvalid):
			refused++
		default:
			t.Fatalf("crossing redeem: %v", err)
		}
	}
	if redeemed != 1 || refused != 1 {
		t.Fatalf("crossing redeems: %d redeemed, %d refused; want 1 and 1", redeemed, refused)
	}
	var survivor string
	if err := db.QueryRow(`SELECT id FROM users WHERE id IN ($1, $2) AND NOT disabled AND deleted_at IS NULL`,
		x.ID, y.ID).Scan(&survivor); err != nil {
		t.Fatalf("read the remaining account: %v", err)
	}
	for _, name := range []string{"mxa-" + sfx, "mxb-" + sfx} {
		if owner := serverOwner(t, name); owner != survivor {
			t.Fatalf("%s belongs to %s, want the remaining account %s", name, owner, survivor)
		}
	}
}

func TestMigrationRedeemRefusesAnAccountRetiredMeanwhile(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	for _, retired := range []string{"target", "source"} {
		src := newUser(t, "user", "migr-src")
		dst := newUser(t, "user", "migr-dst")
		srv := "mrt-" + suffix(t)
		seedOwnedServer(t, srv, src.ID, false)
		startToCode(t, src.ID, dst.ID, "h-retired", now, now.Add(10*time.Minute))
		gone := dst.ID
		if retired == "source" {
			gone = src.ID
		}

		hold := holdLane(t, gone)
		redeemed := make(chan error, 1)
		go func() {
			_, err := repo.RedeemMigration(ctx, dst.ID, "h-retired", now)
			redeemed <- err
		}()
		waitForLockWait(t, "SELECT pg_advisory_xact_lock")
		if _, err := hold.Exec(`UPDATE users SET disabled = true, deleted_at = $2 WHERE id = $1`, gone, now); err != nil {
			t.Fatalf("retire the %s: %v", retired, err)
		}
		if err := hold.Commit(); err != nil {
			t.Fatalf("retire the %s commit: %v", retired, err)
		}
		if err := <-redeemed; !errors.Is(err, api.ErrLinkCodeInvalid) {
			t.Fatalf("redeem behind the removal of the %s = %v, want ErrLinkCodeInvalid", retired, err)
		}
		if owner := serverOwner(t, srv); owner != src.ID {
			t.Fatalf("redeem behind the removal of the %s moved the server to %s", retired, owner)
		}
	}
}

func TestMigrationTakesTheBackupsAlong(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	src := newUser(t, "user", "migk-src")
	dst := newUser(t, "user", "migk-dst")
	sfx := suffix(t)
	srv, copyID, archiveID := "mbk-"+sfx, "bk-mig-"+sfx, "bk-mig-gone-"+sfx
	seedOwnedServer(t, srv, src.ID, false)
	mustExec(t, `UPDATE servers SET claimed_at = $2 WHERE name = $1`, srv, now.Add(-72*time.Hour))
	seedWorldCopy(t, copyID, srv, src.ID, "manual", now.Add(-time.Hour), now.Add(30*24*time.Hour))
	seedWorldCopy(t, archiveID, "mbk-gone-"+sfx, src.ID, "inactive_15d", now.Add(-time.Hour), now.Add(30*24*time.Hour))
	startToCode(t, src.ID, dst.ID, "h-backups", now, now.Add(10*time.Minute))
	if _, err := repo.RedeemMigration(ctx, dst.ID, "h-backups", now); err != nil {
		t.Fatalf("RedeemMigration: %v", err)
	}

	if b, err := repo.LatestWorldCopy(ctx, srv); err != nil || b.ID != copyID {
		t.Fatalf("LatestWorldCopy after the migration = (%+v, %v), want %s", b, err, copyID)
	}
	if list, total, err := repo.BackupsForUser(ctx, dst.ID, api.BackupListOpts{Limit: 10}); err != nil || total != 2 {
		t.Fatalf("backups of the new owner = %+v (%d), %v; want both", list, total, err)
	}
	detached, _, err := repo.BackupsForUser(ctx, dst.ID, api.BackupListOpts{Detached: true, Limit: 10})
	if err != nil || len(detached) != 1 || detached[0].ID != archiveID {
		t.Fatalf("backups without their server = %+v, %v; want only %s", detached, err, archiveID)
	}

	lateID := "bk-mig-late-" + sfx
	if err := reaper.NewPGStore(db).InsertBackup(ctx, reaper.BackupRecord{ID: lateID, ServerName: srv, FormerOwner: src.ID,
		BackupRef: "/archives/" + lateID + ".tar.gz", SizeBytes: 1, Reason: "manual", ExpiresAt: now.Add(30 * 24 * time.Hour)}); err != nil {
		t.Fatalf("record a backup that began before the migration: %v", err)
	}
	if b, err := repo.LatestWorldCopy(ctx, srv); err != nil || b.ID != lateID {
		t.Fatalf("LatestWorldCopy after the late backup = (%+v, %v), want %s", b, err, lateID)
	}
}

func TestRevokeAllUserSessionsIsScoped(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	u := newUser(t, "user", "rall")
	other := newUser(t, "user", "rall-other")
	a := newSession(t, u.ID, "rall-a", now.Add(time.Hour))
	b := newSession(t, u.ID, "rall-b", now.Add(time.Hour))
	old := newSession(t, u.ID, "rall-old", now.Add(time.Hour))
	theirs := newSession(t, other.ID, "rall-theirs", now.Add(time.Hour))
	earlier := now.Add(-time.Hour).Truncate(time.Microsecond)
	mustExec(t, `UPDATE sessions SET revoked_at = $2 WHERE token_hash = $1`, old, earlier)
	_, key := newKey(t, u.ID, "rall", nil)
	link, theirLink := "rall-link-"+suffix(t), "rall-their-link-"+suffix(t)
	for hash, id := range map[string]string{link: u.ID, theirLink: other.ID} {
		if err := repo.CreateSetupToken(ctx, hash, id, now.Add(time.Hour)); err != nil {
			t.Fatalf("CreateSetupToken: %v", err)
		}
	}
	redeem := func(hash string) error {
		_, err := repo.RedeemSetupToken(ctx, hash, now, api.NewSession{TokenHash: "by-" + hash, CreatedAt: now, ExpiresAt: now.Add(time.Hour)})
		return err
	}

	startToCode(t, u.ID, other.ID, "h-rall", now, now.Add(10*time.Minute))

	if err := repo.RevokeAllUserSessions(ctx, u.ID); err != nil {
		t.Fatalf("RevokeAllUserSessions: %v", err)
	}
	if _, err := repo.RedeemMigration(ctx, other.ID, "h-rall", now); !errors.Is(err, api.ErrLinkCodeInvalid) {
		t.Fatalf("migration code after revoke-all = %v, want ErrLinkCodeInvalid", err)
	}
	if err := redeem(link); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("sign-in link after revoke-all = %v, want ErrNotFound", err)
	}
	if _, _, err := repo.APITokenUser(ctx, key, now); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("API key after revoke-all = %v, want ErrNotFound", err)
	}
	if err := redeem(theirLink); err != nil {
		t.Fatalf("another account's sign-in link after revoke-all: %v", err)
	}
	for _, h := range []string{a, b} {
		if _, err := repo.SessionUser(ctx, h, now); !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("session %s after revoke-all = %v, want ErrNotFound", h, err)
		}
	}
	if _, err := repo.SessionUser(ctx, theirs, now); err != nil {
		t.Fatalf("another account's session after revoke-all: %v", err)
	}
	var revokedAt time.Time
	if err := db.QueryRow(`SELECT revoked_at FROM sessions WHERE token_hash = $1`, old).Scan(&revokedAt); err != nil {
		t.Fatalf("read old session: %v", err)
	}
	if !sameMicro(revokedAt, earlier) {
		t.Fatalf("an already-revoked session's revoked_at moved from %v to %v", earlier, revokedAt)
	}
	if err := repo.RevokeAllUserSessions(ctx, newUser(t, "user", "rall-none").ID); err != nil {
		t.Fatalf("revoke-all with no sessions = %v, want nil", err)
	}
}

func TestDeleteAllPasskeyCredentialsIsScoped(t *testing.T) {
	ctx := context.Background()
	seed := func(userID string) {
		t.Helper()
		mustExec(t, `INSERT INTO webauthn_credentials (id, user_id, credential_id, public_key) VALUES ($1, $2, $3, 'pk')`,
			"cred-"+suffix(t), userID, "cid-"+suffix(t))
	}
	count := func(userID string) int {
		t.Helper()
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM webauthn_credentials WHERE user_id = $1`, userID).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	u := newUser(t, "user", "pkall")
	other := newUser(t, "user", "pkall-other")
	seed(u.ID)
	seed(u.ID)
	seed(other.ID)
	if err := repo.DeleteAllPasskeyCredentialsForUser(ctx, u.ID); err != nil {
		t.Fatalf("DeleteAllPasskeyCredentialsForUser: %v", err)
	}
	if got, theirs := count(u.ID), count(other.ID); got != 0 || theirs != 1 {
		t.Fatalf("after delete-all: %d left for the account, %d for the other; want 0, 1", got, theirs)
	}
	if err := repo.DeleteAllPasskeyCredentialsForUser(ctx, u.ID); err != nil {
		t.Fatalf("delete-all with none left = %v, want nil", err)
	}
}

func TestUnlinkedPlayerCannotReenterViaBindCode(t *testing.T) {
	ctx := context.Background()
	t0 := mustNow().Truncate(time.Second)
	mcUUID := testUUID(t)
	code1 := "U1" + strings.ToUpper(suffix(t)[:6])
	code2 := "U2" + strings.ToUpper(suffix(t)[:6])

	if err := repo.CreateLinkCode(ctx, code1, mcUUID, "mojang", t0.Add(10*time.Minute)); err != nil {
		t.Fatalf("CreateLinkCode 1: %v", err)
	}
	orig, err := repo.RedeemPlayerBindCode(ctx, "pgint-orig-"+suffix(t), code1, false, t0)
	if err != nil {
		t.Fatalf("RedeemPlayerBindCode 1: %v", err)
	}
	origID := orig.UserID

	if err := repo.UnlinkAccount(ctx, origID, mcUUID); err != nil {
		t.Fatalf("UnlinkAccount: %v", err)
	}

	if err := repo.CreateLinkCode(ctx, code2, mcUUID, "mojang", t0.Add(10*time.Minute)); err != nil {
		t.Fatalf("CreateLinkCode 2: %v", err)
	}
	next, err := repo.RedeemPlayerBindCode(ctx, "pgint-next-"+suffix(t), code2, false, t0)
	if err != nil {
		t.Fatalf("RedeemPlayerBindCode 2: %v", err)
	}
	if next.UserID == origID {
		t.Fatalf("unlinked UUID re-entered original user %q", origID)
	}

	legacyUUID := testUUID(t)
	legacyID := "pgint-legacy-" + suffix(t)
	mustExec(t, `INSERT INTO users (id, username, role, created_at) VALUES ($1, $2, 'user', $3)`, legacyID, legacyUUID, t0)
	code3 := "U3" + strings.ToUpper(suffix(t)[:6])
	if err := repo.CreateLinkCode(ctx, code3, legacyUUID, "mojang", t0.Add(10*time.Minute)); err != nil {
		t.Fatalf("CreateLinkCode 3: %v", err)
	}
	got, err := repo.RedeemPlayerBindCode(ctx, "pgint-fresh-"+suffix(t), code3, false, t0)
	if !errors.Is(err, api.ErrPlayerAccountRetired) {
		t.Fatalf("legacy unlinked username redeem = (%q, %v), want ErrPlayerAccountRetired", got.UserID, err)
	}
	var linkedCount int
	if err := db.QueryRow(`SELECT count(*) FROM account_links WHERE mc_uuid = $1`, legacyUUID).Scan(&linkedCount); err != nil {
		t.Fatalf("count legacy links: %v", err)
	}
	if linkedCount != 0 {
		t.Fatalf("legacy unlinked UUID gained %d account_links rows, want 0", linkedCount)
	}
}

func TestAuthenticatorKeepsWorkingUntilItsReplacementIsConfirmed(t *testing.T) {
	ctx := context.Background()
	t0 := mustNow().Truncate(time.Second)
	u := newUser(t, "admin", "pgint-totp")
	old, first, second := []byte("old"), []byte("first"), []byte("second")
	stage := func(secret []byte) {
		t.Helper()
		if err := repo.StageTOTP(ctx, u.ID, secret, t0); err != nil {
			t.Fatalf("StageTOTP %s: %v", secret, err)
		}
	}
	active := func() string {
		t.Helper()
		rec, err := repo.GetTOTP(ctx, u.ID)
		if err != nil || rec.Pending {
			t.Fatalf("GetTOTP = %+v, %v; want an enabled authenticator", rec, err)
		}
		return string(rec.SecretEnc)
	}

	stage(old)
	if _, err := repo.ConfirmTOTP(ctx, u.ID, old, 100, t0, nil); err != nil {
		t.Fatalf("confirm the first authenticator: %v", err)
	}
	stage(first)
	stage(second)
	if _, err := repo.ConfirmTOTP(ctx, u.ID, first, 5, t0, nil); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("confirming a superseded secret = %v, want ErrNotFound", err)
	}
	if got := active(); got != "old" {
		t.Fatalf("active secret before the replacement is confirmed = %q, want old", got)
	}
	if ok, err := repo.ConsumeTOTPStep(ctx, u.ID, old, 101); err != nil || !ok {
		t.Fatalf("a code of the old authenticator = %v, %v; want it accepted", ok, err)
	}
	if _, err := repo.ConfirmTOTP(ctx, u.ID, second, 7, t0, nil); err != nil {
		t.Fatalf("confirm the replacement: %v", err)
	}
	if ok, err := repo.ConsumeTOTPStep(ctx, u.ID, old, 102); err != nil || ok {
		t.Fatalf("a code of the replaced authenticator = %v, %v; want it refused", ok, err)
	}
	if got := active(); got != "second" {
		t.Fatalf("active secret after the replacement = %q, want second", got)
	}
	if _, err := repo.ConfirmTOTP(ctx, u.ID, second, 8, t0, nil); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("confirming twice = %v, want ErrNotFound", err)
	}
}

func TestConcurrentRemovalsKeepOneSignInMethod(t *testing.T) {
	ctx := context.Background()
	now := mustNow().Truncate(time.Second)
	on := api.SignInSupport{Mail: true, OpensTOTP: func(string, []byte) bool { return true }}
	u := newUser(t, "admin", "lastm")
	mustExec(t, `UPDATE users SET email = $2, email_verified = true WHERE id = $1`, u.ID, "lastm-"+suffix(t)+"@example.net")
	if err := repo.StageTOTP(ctx, u.ID, []byte("sealed"), now); err != nil {
		t.Fatalf("StageTOTP: %v", err)
	}
	if _, err := repo.ConfirmTOTP(ctx, u.ID, []byte("sealed"), 1, now, nil); err != nil {
		t.Fatalf("ConfirmTOTP: %v", err)
	}
	newAddress := "lastm-" + suffix(t) + "@example.net"

	hold, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = hold.Rollback() }()
	if _, err := hold.Exec(`SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, u.ID); err != nil {
		t.Fatalf("hold the account: %v", err)
	}
	errs := make(chan error, 2)
	go func() {
		_, err := repo.ChangeOwnEmail(ctx, u.ID, newAddress, on, api.KeptAccess{})
		errs <- err
	}()
	waitForLockWait(t, "%users")
	go func() {
		_, err := repo.RemoveOwnTOTP(ctx, u.ID, on, api.KeptAccess{})
		errs <- err
	}()
	waitForLockWaiters(t, "%users", 2)
	if err := hold.Commit(); err != nil {
		t.Fatalf("release the account: %v", err)
	}

	removed, refused := 0, 0
	for range 2 {
		switch err := <-errs; {
		case err == nil:
			removed++
		case errors.Is(err, api.ErrLastLoginMethod):
			refused++
		default:
			t.Fatalf("concurrent removal: %v", err)
		}
	}
	if removed != 1 || refused != 1 {
		t.Fatalf("%d removed, %d refused; want 1 and 1", removed, refused)
	}
}

func TestUnlinkCountsAnAuthenticatorReachableByUsername(t *testing.T) {
	ctx := context.Background()
	t0 := mustNow().Truncate(time.Second)
	withTOTP := func(userID string) {
		t.Helper()
		if err := repo.StageTOTP(ctx, userID, []byte("sealed"), t0); err != nil {
			t.Fatalf("StageTOTP: %v", err)
		}
		if _, err := repo.ConfirmTOTP(ctx, userID, []byte("sealed"), 1, t0, nil); err != nil {
			t.Fatalf("ConfirmTOTP: %v", err)
		}
	}

	named := newUser(t, "user", "pgint-unl")
	namedUUID := testUUID(t)
	if err := repo.LinkAccount(ctx, named.ID, namedUUID, "mojang"); err != nil {
		t.Fatalf("LinkAccount: %v", err)
	}
	withTOTP(named.ID)
	on := api.SignInSupport{OpensTOTP: func(string, []byte) bool { return true }}
	if _, err := repo.UnlinkOwnAccount(ctx, named.ID, namedUUID, on, api.KeptAccess{}); err != nil {
		t.Fatalf("unlink with an authenticator under a kept username = %v, want nil", err)
	}

	playerUUID := testUUID(t)
	code := "T1" + strings.ToUpper(suffix(t)[:6])
	if err := repo.CreateLinkCode(ctx, code, playerUUID, "mojang", t0.Add(10*time.Minute)); err != nil {
		t.Fatalf("CreateLinkCode: %v", err)
	}
	player, err := repo.RedeemPlayerBindCode(ctx, "pgint-unl-p-"+suffix(t), code, false, t0)
	if err != nil {
		t.Fatalf("RedeemPlayerBindCode: %v", err)
	}
	withTOTP(player.UserID)
	if _, err := repo.UnlinkOwnAccount(ctx, player.UserID, playerUUID, on, api.KeptAccess{}); !errors.Is(err, api.ErrLastLoginMethod) {
		t.Fatalf("unlink whose username is the UUID = %v, want ErrLastLoginMethod", err)
	}
}

func TestOnlyAnInGameCodeConfirmsALink(t *testing.T) {
	ctx := context.Background()
	t0 := mustNow().Truncate(time.Second)
	confirmed := func(userID, mcUUID string) bool {
		t.Helper()
		links, err := repo.ListUserLinks(ctx, userID)
		if err != nil {
			t.Fatalf("ListUserLinks: %v", err)
		}
		for _, l := range links {
			if l.MCUUID == mcUUID {
				return l.Confirmed
			}
		}
		t.Fatalf("link %s missing from %+v", mcUUID, links)
		return false
	}

	staff := newUser(t, "admin", "pgint-cnf")
	staffUUID := testUUID(t)
	if err := repo.LinkAccount(ctx, staff.ID, staffUUID, "mojang"); err != nil {
		t.Fatalf("LinkAccount: %v", err)
	}
	if confirmed(staff.ID, staffUUID) {
		t.Fatal("a link made by lookup reads as confirmed")
	}
	code := "C1" + strings.ToUpper(suffix(t)[:6])
	if err := repo.CreateLinkCode(ctx, code, staffUUID, "mojang", t0.Add(10*time.Minute)); err != nil {
		t.Fatalf("CreateLinkCode: %v", err)
	}
	if _, _, err := repo.VerifyLinkCode(ctx, staff.ID, code, t0); err != nil {
		t.Fatalf("VerifyLinkCode on the owner's own link: %v", err)
	}
	if !confirmed(staff.ID, staffUUID) {
		t.Fatal("the owner redeemed an in-game code, but the link still reads as unconfirmed")
	}

	playerUUID := testUUID(t)
	code = "C2" + strings.ToUpper(suffix(t)[:6])
	if err := repo.CreateLinkCode(ctx, code, playerUUID, "mojang", t0.Add(10*time.Minute)); err != nil {
		t.Fatalf("CreateLinkCode: %v", err)
	}
	player, err := repo.RedeemPlayerBindCode(ctx, "pgint-cnf-p-"+suffix(t), code, false, t0)
	if err != nil {
		t.Fatalf("RedeemPlayerBindCode: %v", err)
	}
	if !confirmed(player.UserID, playerUUID) {
		t.Fatal("a player created by a bind code reads as unconfirmed")
	}

	linked := newUser(t, "user", "pgint-cnf")
	linkedUUID := testUUID(t)
	if err := repo.LinkAccount(ctx, linked.ID, linkedUUID, "mojang"); err != nil {
		t.Fatalf("LinkAccount: %v", err)
	}
	code = "C4" + strings.ToUpper(suffix(t)[:6])
	if err := repo.CreateLinkCode(ctx, code, linkedUUID, "mojang", t0.Add(10*time.Minute)); err != nil {
		t.Fatalf("CreateLinkCode: %v", err)
	}
	if b, err := repo.RedeemPlayerBindCode(ctx, "", code, false, t0); err != nil || b.UserID != linked.ID {
		t.Fatalf("RedeemPlayerBindCode for a linked player = %q, %v; want %q", b.UserID, err, linked.ID)
	}
	if !confirmed(linked.ID, linkedUUID) {
		t.Fatal("a linked player signed in with an in-game code, but the link still reads as unconfirmed")
	}
}

func TestDemotingAnAdminRemovesUnconfirmedLinks(t *testing.T) {
	ctx := context.Background()
	now := mustNow().Truncate(time.Second)
	admin := newUser(t, "admin", "pgint-demote")
	lookedUp, proven := testUUID(t), testUUID(t)
	for _, id := range []string{lookedUp, proven} {
		if err := repo.LinkAccount(ctx, admin.ID, id, "mojang"); err != nil {
			t.Fatalf("LinkAccount: %v", err)
		}
	}
	code := "C3" + strings.ToUpper(suffix(t)[:6])
	if err := repo.CreateLinkCode(ctx, code, proven, "mojang", now.Add(10*time.Minute)); err != nil {
		t.Fatalf("CreateLinkCode: %v", err)
	}
	if _, _, err := repo.VerifyLinkCode(ctx, admin.ID, code, now); err != nil {
		t.Fatalf("VerifyLinkCode: %v", err)
	}
	if _, err := repo.UpdateUser(ctx, admin.ID, api.UpdateUserInput{Role: new("user")}, "pgint"); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	if id, err := repo.UserByMCUUID(ctx, lookedUp); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("unconfirmed link after the demotion = %q, %v; want ErrNotFound", id, err)
	}
	if id, err := repo.UserByMCUUID(ctx, proven); err != nil || id != admin.ID {
		t.Fatalf("confirmed link after the demotion = %q, %v; want %q", id, err, admin.ID)
	}
}
