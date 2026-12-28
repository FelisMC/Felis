//go:build pgint

// Package pgint holds Postgres contract tests; it drops the public schema of the database named by FELIS_TEST_PG_URL (name must contain "pgint").
package pgint

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/store"
	"felis.lolicon.best/internal/submit"
)

var (
	db   *sql.DB
	repo *api.PGRepo
)

func TestMain(m *testing.M) {
	dsn := os.Getenv("FELIS_TEST_PG_URL")
	if dsn == "" {
		fmt.Fprintln(os.Stderr, `pgint: FELIS_TEST_PG_URL must name a throwaway test database (its name must contain "pgint")`)
		os.Exit(1)
	}
	u, err := url.Parse(dsn)
	if err != nil || !strings.Contains(strings.TrimPrefix(u.Path, "/"), "pgint") {
		fmt.Fprintf(os.Stderr, "pgint: refusing %q: the database name must contain \"pgint\"\n", dsn)
		os.Exit(1)
	}
	ctx := context.Background()
	drv, err := store.Open(ctx, dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pgint: open: %v\n", err)
		os.Exit(1)
	}
	defer drv.Close()
	for _, stmt := range []string{"DROP SCHEMA IF EXISTS public CASCADE", "CREATE SCHEMA public"} {
		if _, err := drv.DB().ExecContext(ctx, stmt); err != nil {
			fmt.Fprintf(os.Stderr, "pgint: reset schema: %v\n", err)
			os.Exit(1)
		}
	}
	ms, err := store.LoadMigrations()
	if err != nil {
		fmt.Fprintf(os.Stderr, "pgint: load migrations: %v\n", err)
		os.Exit(1)
	}
	if _, err := store.Up(ctx, drv, ms); err != nil {
		fmt.Fprintf(os.Stderr, "pgint: migrate: %v\n", err)
		os.Exit(1)
	}
	db = drv.DB()
	repo = api.NewPGRepo(db)
	os.Exit(m.Run())
}

func suffix(t *testing.T) string {
	t.Helper()
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return hex.EncodeToString(b[:])
}

func testUUID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func newUser(t *testing.T, role, prefix string) *api.UserView {
	t.Helper()
	u, err := repo.CreateUser(context.Background(),
		api.CreateUserInput{Username: prefix + "-" + suffix(t), Role: role}, "pgint")
	if err != nil {
		t.Fatalf("CreateUser(%s): %v", role, err)
	}
	return u
}

func mustNow() time.Time { return time.Now().UTC() }

func TestOnboardingEmailOTPRejectsTakenEmail(t *testing.T) {
	ctx := context.Background()
	a, b := newUser(t, "user", "take-a"), newUser(t, "user", "take-b")
	addr := "shared-" + suffix(t) + "@example.net"
	now := mustNow()
	purpose := "onboard_email"

	if err := repo.CreateEmailOTP(ctx, "tka-"+suffix(t), a.ID, addr, "h-a", purpose, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("CreateEmailOTP(a): %v", err)
	}
	if _, _, err := repo.VerifyEmailOTP(ctx, a.ID, purpose, "h-a", now, api.KeptAccess{}); err != nil {
		t.Fatalf("verify a: %v", err)
	}
	if err := repo.CreateEmailOTP(ctx, "tkb-"+suffix(t), b.ID, addr, "h-b", purpose, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("CreateEmailOTP(b): %v", err)
	}
	if _, _, err := repo.VerifyEmailOTP(ctx, b.ID, purpose, "h-b", now, api.KeptAccess{}); !errors.Is(err, api.ErrEmailTaken) {
		t.Fatalf("second account proving a taken email = %v, want ErrEmailTaken", err)
	}
	assertConsumed(t, b.ID, purpose, false)
	// Uppercased: the unique index keys on lower(email).
	if _, err := db.ExecContext(ctx,
		`UPDATE users SET email = $2, email_verified = true WHERE id = $1`, b.ID, strings.ToUpper(addr)); err == nil {
		t.Fatal("a direct duplicate verified-email write succeeded; users_verified_email_unique is missing")
	}
	own := "own-" + suffix(t) + "@example.net"
	if err := repo.CreateEmailOTP(ctx, "tkb2-"+suffix(t), b.ID, own, "h-b2", purpose, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("CreateEmailOTP(b, own): %v", err)
	}
	if _, _, err := repo.VerifyEmailOTP(ctx, b.ID, purpose, "h-b2", now, api.KeptAccess{}); err != nil {
		t.Fatalf("b must still be able to prove its own address: %v", err)
	}
}

func TestOTPFailureBudgetContract(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "otp-budget")
	purpose := "login_email"
	addr := "budget-" + suffix(t) + "@example.net"
	mustExec(t, `UPDATE users SET email = $2 WHERE id = $1`, u.ID, addr)
	start := mustNow().Truncate(time.Second)
	mint := func(hash string, at time.Time) {
		t.Helper()
		if err := repo.CreateEmailOTP(ctx, "bud-"+suffix(t), u.ID, addr, hash, purpose, at.Add(5*time.Minute)); err != nil {
			t.Fatalf("CreateEmailOTP: %v", err)
		}
	}

	// Ten wrong guesses spread over three codes; the per-code cap (5) is never hit.
	var tripped *api.OTPAccountLockedError
	for i := 0; i < 10; i++ {
		at := start.Add(time.Duration(i) * time.Minute)
		if i%4 == 0 {
			mint("h-good", at)
		}
		err := repo.ConsumeLoginEmailOTP(ctx, u.ID, purpose, "", "h-wrong", at)
		if i < 9 {
			if !errors.Is(err, api.ErrOTPInvalid) {
				t.Fatalf("wrong guess %d = %v, want ErrOTPInvalid", i+1, err)
			}
			continue
		}
		if !errors.As(err, &tripped) || !tripped.JustLocked {
			t.Fatalf("10th wrong guess = %v, want a fresh *OTPAccountLockedError", err)
		}
	}
	if want := start.Add(24 * time.Hour); !tripped.Until.Equal(want) {
		t.Fatalf("lock until %v, want %v (window opened by the first wrong guess)", tripped.Until, want)
	}

	at := start.Add(10 * time.Minute)
	var lock *api.OTPAccountLockedError
	if err := repo.ConsumeLoginEmailOTP(ctx, u.ID, purpose, "", "h-good", at); !errors.As(err, &lock) || lock.JustLocked {
		t.Fatalf("right code while locked = %v, want a standing *OTPAccountLockedError", err)
	}
	if until, err := repo.OTPLockedUntil(ctx, u.ID, purpose, "", at); err != nil || until.IsZero() {
		t.Fatalf("OTPLockedUntil during lock = %v, %v", until, err)
	}
	if until, err := repo.OTPLockedUntil(ctx, u.ID, "onboard_email", "", at); err != nil || !until.IsZero() {
		t.Fatalf("onboard door locked too: %v, %v", until, err)
	}
	if until, err := repo.OTPLockedUntil(ctx, u.ID, purpose, "known-browser", at); err != nil || !until.IsZero() {
		t.Fatalf("a known browser is locked with the strangers: %v, %v", until, err)
	}
	mint("h-known", at)
	if _, err := db.ExecContext(ctx, `UPDATE email_otps SET attempts = 5 WHERE user_id = $1`, u.ID); err != nil {
		t.Fatalf("spend the code's attempts: %v", err)
	}
	if err := repo.ConsumeLoginEmailOTP(ctx, u.ID, purpose, "known-browser", "h-known", at); err != nil {
		t.Fatalf("right code from a known browser = %v, want nil", err)
	}

	later := start.Add(25 * time.Hour)
	if until, err := repo.OTPLockedUntil(ctx, u.ID, purpose, "", later); err != nil || !until.IsZero() {
		t.Fatalf("OTPLockedUntil after window = %v, %v", until, err)
	}
	mint("h-good", later)
	if err := repo.ConsumeLoginEmailOTP(ctx, u.ID, purpose, "", "h-wrong", later); !errors.Is(err, api.ErrOTPInvalid) {
		t.Fatalf("first wrong guess of a new window = %v, want ErrOTPInvalid", err)
	}
	var failures int
	if err := db.QueryRowContext(ctx,
		`SELECT failures FROM otp_failure_windows WHERE user_id = $1 AND purpose = $2`, u.ID, purpose).Scan(&failures); err != nil {
		t.Fatalf("read budget row: %v", err)
	}
	if failures != 1 {
		t.Fatalf("failures after window reset = %d, want 1", failures)
	}
	if err := repo.ConsumeLoginEmailOTP(ctx, u.ID, purpose, "", "h-good", later); err != nil {
		t.Fatalf("right code after the window = %v, want nil", err)
	}

	onboard := "onboard_email"
	for i := 0; i < 10; i++ {
		at := start.Add(time.Duration(i) * time.Minute)
		if i%4 == 0 {
			if err := repo.CreateEmailOTP(ctx, "bud-on-"+suffix(t), u.ID, addr, "h-good", onboard, at.Add(5*time.Minute)); err != nil {
				t.Fatalf("CreateEmailOTP onboard: %v", err)
			}
		}
		_, _, err := repo.VerifyEmailOTP(ctx, u.ID, onboard, "h-wrong", at, api.KeptAccess{})
		if i == 9 && !errors.Is(err, api.ErrOTPAccountLocked) {
			t.Fatalf("10th wrong onboarding guess = %v, want ErrOTPAccountLocked", err)
		}
	}
	if _, _, err := repo.VerifyEmailOTP(ctx, u.ID, onboard, "h-good", start.Add(10*time.Minute), api.KeptAccess{}); !errors.Is(err, api.ErrOTPAccountLocked) {
		t.Fatalf("right onboarding code while locked = %v, want ErrOTPAccountLocked", err)
	}
	assertEmailProven(t, u.ID, addr, false)
}

func TestSignInCodeMailedToTheFormerAddressIsRefused(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	u := newUser(t, "user", "otp-moved")
	former, current := "former-"+suffix(t)+"@example.net", "current-"+suffix(t)+"@example.net"
	mustExec(t, `UPDATE users SET email = $2, email_verified = true WHERE id = $1`, u.ID, former)
	if err := repo.AddLoginEmailOTP(ctx, "moved-"+suffix(t), u.ID, former, "h-former", "login_email", now, now.Add(10*time.Minute)); err != nil {
		t.Fatalf("AddLoginEmailOTP: %v", err)
	}
	mustExec(t, `UPDATE users SET email = $2 WHERE id = $1`, u.ID, current)
	if err := repo.ConsumeLoginEmailOTP(ctx, u.ID, "login_email", "", "h-former", now); !errors.Is(err, api.ErrOTPInvalid) {
		t.Fatalf("code of the former address = %v, want ErrOTPInvalid", err)
	}
}

func TestEmailIsNotProvenForAnAccountDeletedMeanwhile(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	u := newUser(t, "user", "otp-gone")
	addr := "gone-" + suffix(t) + "@example.net"
	if err := repo.CreateEmailOTP(ctx, "gone-"+suffix(t), u.ID, addr, "h-gone", "onboard_email", now.Add(5*time.Minute)); err != nil {
		t.Fatalf("CreateEmailOTP: %v", err)
	}

	deletion, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer deletion.Rollback()
	if _, err := deletion.Exec(`UPDATE users SET disabled = true, deleted_at = $2 WHERE id = $1`, u.ID, now); err != nil {
		t.Fatalf("delete the account: %v", err)
	}
	verified := make(chan error, 1)
	go func() {
		_, _, err := repo.VerifyEmailOTP(ctx, u.ID, "onboard_email", "h-gone", now, api.KeptAccess{})
		verified <- err
	}()
	waitForLockWait(t, "SELECT email_verified")
	if err := deletion.Commit(); err != nil {
		t.Fatalf("commit the deletion: %v", err)
	}
	if err := <-verified; !errors.Is(err, api.ErrOTPInvalid) {
		t.Fatalf("verify behind the deletion = %v, want ErrOTPInvalid", err)
	}
	assertEmailProven(t, u.ID, "", false)
}

func TestClaimServerQuotaAtomicGate(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "quota")
	one := 1
	if _, err := repo.SetQuotas(ctx, u.ID, api.QuotaInput{MaxServers: &one}, "pgint"); err != nil {
		t.Fatalf("SetQuotas: %v", err)
	}
	seed := func(name string) {
		t.Helper()
		if _, err := db.ExecContext(ctx,
			`INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb) VALUES ($1, 100, 128, 1)`,
			name); err != nil {
			t.Fatalf("seed server %s: %v", name, err)
		}
	}
	s1, s2 := "qa-"+suffix(t), "qb-"+suffix(t)
	seed(s1)
	seed(s2)

	var wg sync.WaitGroup
	results := make([]error, 2)
	claimed := make([]bool, 2)
	for i, name := range []string{s1, s2} {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			claimed[i], results[i] = repo.ClaimServer(ctx, name, u.ID)
		}(i, name)
	}
	wg.Wait()

	var wins, gated, other int
	for i := range results {
		switch {
		case results[i] == nil && claimed[i]:
			wins++
		case errors.Is(results[i], api.ErrQuotaExceeded):
			gated++
		default:
			other++
			t.Logf("unexpected outcome %d: claimed=%v err=%v", i, claimed[i], results[i])
		}
	}
	if wins != 1 || gated != 1 || other != 0 {
		t.Fatalf("concurrent claims: wins=%d gated=%d other=%d, want 1/1/0", wins, gated, other)
	}
	var owned int
	if err := db.QueryRow(`SELECT count(*) FROM servers WHERE owner_id = $1 AND deleted_at IS NULL`, u.ID).Scan(&owned); err != nil {
		t.Fatalf("count owned: %v", err)
	}
	if owned != 1 {
		t.Fatalf("owned servers = %d, want exactly 1 (no over-provision)", owned)
	}

	s3 := "qc-" + suffix(t)
	seed(s3)
	if _, err := repo.ClaimServer(ctx, s3, u.ID); !errors.Is(err, api.ErrQuotaExceeded) {
		t.Fatalf("third claim = %v, want ErrQuotaExceeded", err)
	}

	otherUser := newUser(t, "user", "quota-free")
	var free1 string
	if err := db.QueryRow(
		`SELECT name FROM servers WHERE name IN ($1, $2) AND owner_id IS NULL ORDER BY name LIMIT 1`,
		s1, s2).Scan(&free1); err != nil {
		t.Fatalf("find the race's unclaimed row: %v", err)
	}
	for _, name := range []string{free1, s3} {
		if ok, err := repo.ClaimServer(ctx, name, otherUser.ID); err != nil || !ok {
			t.Fatalf("quota-free claim %s = (%v, %v), want (true, nil)", name, ok, err)
		}
	}
}

func TestUpdateUnownedServerResourcesIgnoresOwned(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "unownedres")
	name := "unres-" + suffix(t)
	if err := repo.SeedServer(ctx, name, name, 1000, 2048, 10240); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateUnownedServerResources(ctx, name, 2000, 4096, 20480); err != nil {
		t.Fatal(err)
	}
	if got := cachedSize(t, name); got.CPUMilli != 2000 || got.MemoryMB != 4096 || got.StorageMB != 20480 {
		t.Fatalf("unowned update = %+v, want 2000/4096/20480", got)
	}
	if claimed, err := repo.ClaimServer(ctx, name, u.ID); err != nil || !claimed {
		t.Fatalf("ClaimServer = (%v, %v)", claimed, err)
	}
	if err := repo.UpdateUnownedServerResources(ctx, name, 500, 1024, 5120); err != nil {
		t.Fatal(err)
	}
	if got := cachedSize(t, name); got.CPUMilli != 2000 || got.MemoryMB != 4096 || got.StorageMB != 20480 {
		t.Fatalf("owned row overwritten by UpdateUnownedServerResources: %+v", got)
	}
}

func TestSeedServerReusedNameStartsClean(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "seedold")
	name, oldSub, oldSub2, newSub := "sd-"+suffix(t), "sdo-"+suffix(t), "sdp-"+suffix(t), "sdn-"+suffix(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := repo.SeedServer(ctx, name, oldSub, 1000, 2048, 10240); err != nil {
		t.Fatalf("seed the earlier server: %v", err)
	}
	past := time.Now().Add(-90 * 24 * time.Hour)
	exec(`UPDATE servers SET owner_id = $2, claimed_at = $3, last_active_at = $3, warned_3d_at = $3,
		warned_1d_at = $3, cached_phase = 'Running', created_at = $3, deleted_at = $3,
		retire_requested_at = $3, retire_delete = true WHERE name = $1`, name, u.ID, past)
	exec(`INSERT INTO server_aliases (subdomain, server_name) VALUES ($1, $2)`, oldSub2, name)
	exec(`INSERT INTO server_allowlist (server_name, mc_uuid) VALUES ($1, $2)`, name, testUUID(t))

	state := func() string {
		t.Helper()
		var owner, phase sql.NullString
		var claimed, w3, w1, deleted, retireAt sql.NullTime
		var retireDelete bool
		var created, active time.Time
		var cpu, mem, stor, allow int
		var aliases string
		if err := db.QueryRowContext(ctx,
			`SELECT owner_id, claimed_at, warned_3d_at, warned_1d_at, cached_phase, deleted_at, created_at, last_active_at,
			        cached_cpu_milli, cached_memory_mb, cached_storage_mb, retire_requested_at, retire_delete,
			        (SELECT count(*) FROM server_allowlist WHERE server_name = s.name),
			        (SELECT COALESCE(string_agg(subdomain, ',' ORDER BY subdomain), '') FROM server_aliases WHERE server_name = s.name)
			 FROM servers s WHERE name = $1`, name).Scan(
			&owner, &claimed, &w3, &w1, &phase, &deleted, &created, &active, &cpu, &mem, &stor, &retireAt, &retireDelete, &allow, &aliases); err != nil {
			t.Fatalf("read the servers row: %v", err)
		}
		recent := func(at time.Time) bool { return time.Since(at) < time.Hour }
		return fmt.Sprintf("owner=%v claimed=%v warned=%v/%v phase=%v deleted=%v fresh=%v/%v cache=%d/%d/%d retire=%v/%v allow=%d aliases=%s",
			owner.Valid, claimed.Valid, w3.Valid, w1.Valid, phase.Valid, deleted.Valid, recent(created), recent(active),
			cpu, mem, stor, retireAt.Valid, retireDelete, allow, strings.ReplaceAll(strings.ReplaceAll(aliases, oldSub2, "old2"), oldSub, "old"))
	}
	earlier := "owner=true claimed=true warned=true/true phase=true deleted=true fresh=false/false cache=1000/2048/10240 retire=true/true allow=1 aliases=old,old2"
	if got := state(); got != earlier {
		t.Fatalf("setup: %s, want %s", got, earlier)
	}

	other, otherSub := "sdz-"+suffix(t), "sdzs-"+suffix(t)
	if err := repo.SeedServer(ctx, other, otherSub, 100, 128, 1024); err != nil {
		t.Fatalf("seed the other server: %v", err)
	}
	if err := repo.SeedServer(ctx, name, otherSub, 2000, 4096, 20480); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("seed onto a subdomain another server holds = %v, want ErrConflict", err)
	}
	if got := state(); got != earlier {
		t.Fatalf("a refused seed changed the row: %s, want %s", got, earlier)
	}

	clean := "owner=false claimed=false warned=false/false phase=false deleted=false fresh=true/true cache=2000/4096/20480 retire=false/false allow=0 aliases=" + newSub
	if err := repo.SeedServer(ctx, name, newSub, 2000, 4096, 20480); err != nil {
		t.Fatalf("seed the new server: %v", err)
	}
	if got := state(); got != clean {
		t.Fatalf("after seeding the new server: %s, want %s", got, clean)
	}
	if err := repo.SeedServer(ctx, name, newSub, 3000, 4096, 20480); !errors.Is(err, api.ErrServerExists) {
		t.Fatalf("a racing create of the same name = %v, want ErrServerExists", err)
	}
	if got := state(); got != clean {
		t.Fatalf("a racing create changed the live row: %s, want %s", got, clean)
	}
	rec, err := repo.ServerByName(ctx, name)
	if err != nil || rec.OwnerID != "" || rec.Subdomain != newSub {
		t.Fatalf("ServerByName = %+v, %v; want the new server, unowned, at %s", rec, err, newSub)
	}
	for _, sub := range []string{oldSub, oldSub2} {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM server_aliases WHERE subdomain = $1`, sub).Scan(&n); err != nil || n != 0 {
			t.Fatalf("the earlier subdomain %s still resolves (%d rows, %v)", sub, n, err)
		}
	}

	exec(`UPDATE servers SET created_at = now() - interval '1 hour' WHERE name = $1`, name)
	if err := repo.SeedServer(ctx, name, oldSub, 2000, 4096, 20480); err != nil {
		t.Fatalf("seed over an abandoned row at the earlier subdomain: %v", err)
	}
	if got, want := state(), strings.Replace(clean, "aliases="+newSub, "aliases=old", 1); got != want {
		t.Fatalf("after seeding at the earlier subdomain: %s, want %s", got, want)
	}
}

func TestUserAdminEmailEditClearsVerification(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "admin-edit")
	purpose := "onboard_email"
	addr := "edit-" + suffix(t) + "@example.net"
	now := mustNow()

	if err := repo.CreateEmailOTP(ctx, "ae-"+suffix(t), u.ID, addr, "h", purpose, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("CreateEmailOTP: %v", err)
	}
	if _, _, err := repo.VerifyEmailOTP(ctx, u.ID, purpose, "h", now, api.KeptAccess{}); err != nil {
		t.Fatalf("verify: %v", err)
	}
	assertEmailProven(t, u.ID, addr, true)

	same := addr
	if _, err := repo.UpdateUser(ctx, u.ID, api.UpdateUserInput{Email: &same}, "pgint"); err != nil {
		t.Fatalf("UpdateUser (same email): %v", err)
	}
	assertEmailProven(t, u.ID, addr, true)

	next := "edit2-" + suffix(t) + "@example.net"
	if _, err := repo.UpdateUser(ctx, u.ID, api.UpdateUserInput{Email: &next}, "pgint"); err != nil {
		t.Fatalf("UpdateUser (new email): %v", err)
	}
	assertEmailProven(t, u.ID, next, false)
}

func TestAdminSubresourcesRequireLiveUser(t *testing.T) {
	ctx := context.Background()
	ghost := "usr-ghost-" + suffix(t)

	if _, err := repo.GetQuotas(ctx, ghost); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("GetQuotas(ghost) = %v, want ErrNotFound", err)
	}
	three := 3
	if _, err := repo.SetQuotas(ctx, ghost, api.QuotaInput{MaxServers: &three}, "pgint"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("SetQuotas(ghost) = %v, want ErrNotFound", err)
	}
	if err := repo.LinkAccount(ctx, ghost, testUUID(t), "mojang"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("LinkAccount(ghost) = %v, want ErrNotFound", err)
	}

	u := newUser(t, "user", "subres")
	if _, err := repo.SetQuotas(ctx, u.ID, api.QuotaInput{MaxServers: &three}, "pgint"); err != nil {
		t.Fatalf("SetQuotas(live): %v", err)
	}
	got, err := repo.GetQuotas(ctx, u.ID)
	if err != nil || got.MaxServers == nil || *got.MaxServers != 3 {
		t.Fatalf("GetQuotas(live) = %+v, %v; want max_servers=3", got, err)
	}
	if err := repo.LinkAccount(ctx, u.ID, testUUID(t), "mojang"); err != nil {
		t.Fatalf("LinkAccount(live): %v", err)
	}

	if err := repo.DeleteUser(ctx, u.ID, "pgint", func(context.Context, string) error { return nil }); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, err := repo.SetQuotas(ctx, u.ID, api.QuotaInput{MaxServers: &three}, "pgint"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("SetQuotas(deleted) = %v, want ErrNotFound", err)
	}
}

func TestDeadAccountsAreLockedOutInPG(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "dead")
	addr := "dead-" + suffix(t) + "@example.net"
	now := mustNow()

	if err := repo.CreateEmailOTP(ctx, "de-"+suffix(t), u.ID, addr, "h", "onboard_email", now.Add(5*time.Minute)); err != nil {
		t.Fatalf("CreateEmailOTP: %v", err)
	}
	if _, _, err := repo.VerifyEmailOTP(ctx, u.ID, "onboard_email", "h", now, api.KeptAccess{}); err != nil {
		t.Fatalf("VerifyEmailOTP: %v", err)
	}

	if _, err := repo.UserByEmail(ctx, addr); err != nil {
		t.Fatalf("alive UserByEmail: %v", err)
	}
	hash := "h-" + suffix(t)
	if err := repo.CreateSession(ctx, api.NewSession{TokenHash: hash, UserID: u.ID, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := repo.SessionUser(ctx, hash, now); err != nil {
		t.Fatalf("alive SessionUser: %v", err)
	}

	if err := repo.SetUserDisabled(ctx, u.ID, true); err != nil {
		t.Fatalf("SetUserDisabled: %v", err)
	}
	if _, err := repo.UserByEmail(ctx, addr); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("disabled UserByEmail = %v, want ErrNotFound", err)
	}
	if _, err := repo.SessionUser(ctx, hash, now); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("disabled SessionUser = %v, want ErrNotFound", err)
	}
	if err := repo.SetUserDisabled(ctx, u.ID, false); err != nil {
		t.Fatalf("re-enable: %v", err)
	}

	mc := testUUID(t)
	if err := repo.LinkAccount(ctx, u.ID, mc, "mojang"); err != nil {
		t.Fatalf("LinkAccount: %v", err)
	}
	if err := repo.SetUserDisabled(ctx, u.ID, true); err != nil {
		t.Fatalf("disable with link: %v", err)
	}
	if _, err := repo.UserByMCUUID(ctx, mc); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("UserByMCUUID(disabled) = %v, want ErrNotFound", err)
	}
	if err := repo.SetUserDisabled(ctx, u.ID, false); err != nil {
		t.Fatalf("re-enable with link: %v", err)
	}
	if id, err := repo.UserByMCUUID(ctx, mc); err != nil || id != u.ID {
		t.Fatalf("UserByMCUUID(re-enabled) = %q, %v; want %q", id, err, u.ID)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO webauthn_credentials (id, user_id, credential_id, public_key) VALUES ($1,$2,$3,'pk')`,
		"cred-"+suffix(t), u.ID, "cid-"+suffix(t)); err != nil {
		t.Fatalf("seed passkey: %v", err)
	}
	if err := repo.DeleteUser(ctx, u.ID, "pgint", func(context.Context, string) error { return nil }); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, err := repo.UserByEmail(ctx, addr); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("deleted UserByEmail = %v, want ErrNotFound", err)
	}
	hash2 := "h2-" + suffix(t)
	if err := repo.CreateSession(ctx, api.NewSession{TokenHash: hash2, UserID: u.ID, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("CreateSession (deleted) = %v, want ErrNotFound", err)
	}
	for _, q := range []string{
		`SELECT count(*) FROM account_links WHERE user_id = $1`,
		`SELECT count(*) FROM webauthn_credentials WHERE user_id = $1`,
	} {
		var n int
		if err := db.QueryRowContext(ctx, q, u.ID).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		if n != 0 {
			t.Errorf("DeleteUser left %d rows matching %q; the closed account must keep no asset", n, q)
		}
	}
}

func TestReplacingAVerifiedEmailClearsVerification(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "reemail")
	if err := repo.LinkAccount(ctx, u.ID, testUUID(t), "mojang"); err != nil {
		t.Fatalf("LinkAccount: %v", err)
	}
	now := mustNow()
	if err := repo.CreateEmailOTP(ctx, "re-"+suffix(t), u.ID, "old-"+suffix(t)+"@example.net", "h", "onboard_email", now.Add(5*time.Minute)); err != nil {
		t.Fatalf("CreateEmailOTP: %v", err)
	}
	if _, _, err := repo.VerifyEmailOTP(ctx, u.ID, "onboard_email", "h", now, api.KeptAccess{}); err != nil {
		t.Fatalf("VerifyEmailOTP: %v", err)
	}

	addr := "new-" + suffix(t) + "@example.net"
	if _, err := repo.ChangeOwnEmail(ctx, u.ID, addr, api.SignInSupport{}, api.KeptAccess{}); err != nil {
		t.Fatalf("ChangeOwnEmail: %v", err)
	}
	var email string
	var verified bool
	if err := db.QueryRowContext(ctx, `SELECT email, email_verified FROM users WHERE id = $1`, u.ID).Scan(&email, &verified); err != nil {
		t.Fatalf("read user: %v", err)
	}
	if email != addr || verified {
		t.Fatalf("after ChangeOwnEmail: email=%q verified=%v, want %q unverified", email, verified, addr)
	}
}

func TestLastPasskeyGuardInPG(t *testing.T) {
	ctx := context.Background()
	seed := func(t *testing.T, userID string) string {
		t.Helper()
		id := "cred-" + suffix(t)
		if _, err := db.ExecContext(ctx,
			`INSERT INTO webauthn_credentials (id, user_id, credential_id, public_key) VALUES ($1,$2,$3,'pk')`,
			id, userID, "cid-"+suffix(t)); err != nil {
			t.Fatalf("seed passkey: %v", err)
		}
		return id
	}
	count := func(t *testing.T, userID string) int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx,
			`SELECT count(*) FROM webauthn_credentials WHERE user_id = $1`, userID).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}

	for i := 0; i < 5; i++ {
		u := newUser(t, "user", "lastpk")
		a, b := seed(t, u.ID), seed(t, u.ID)
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for j, id := range []string{a, b} {
			wg.Add(1)
			go func(j int, id string) {
				defer wg.Done()
				_, errs[j] = repo.DeletePasskeyCredential(ctx, u.ID, id, api.SignInSupport{}, api.KeptAccess{})
			}(j, id)
		}
		wg.Wait()
		ok, refused := 0, 0
		for _, err := range errs {
			switch {
			case err == nil:
				ok++
			case errors.Is(err, api.ErrLastPasskey):
				refused++
			default:
				t.Fatalf("concurrent delete: %v", err)
			}
		}
		if ok != 1 || refused != 1 || count(t, u.ID) != 1 {
			t.Fatalf("round %d: %d deleted, %d refused, %d left; want 1, 1, 1", i, ok, refused, count(t, u.ID))
		}
	}

	u := newUser(t, "admin", "lastpk")
	last := seed(t, u.ID)
	if _, err := repo.DeletePasskeyCredential(ctx, u.ID, last, api.SignInSupport{}, api.KeptAccess{}); !errors.Is(err, api.ErrLastPasskey) {
		t.Fatalf("last passkey, unverified: %v, want ErrLastPasskey", err)
	}
	elsewhere := seed(t, u.ID)
	mustExec(t, `UPDATE webauthn_credentials SET domain = 'console.old.example' WHERE id = $1`, elsewhere)
	if _, err := repo.DeletePasskeyCredential(ctx, u.ID, last, api.SignInSupport{}, api.KeptAccess{}); !errors.Is(err, api.ErrLastPasskey) {
		t.Fatalf("last passkey of this domain beside one of another: %v, want ErrLastPasskey", err)
	}
	if _, err := repo.DeletePasskeyCredential(ctx, u.ID, elsewhere, api.SignInSupport{}, api.KeptAccess{}); err != nil {
		t.Fatalf("passkey of another domain: %v, want nil", err)
	}
	if _, err := repo.DeletePasskeyCredential(ctx, u.ID, "cred-none-"+suffix(t), api.SignInSupport{}, api.KeptAccess{}); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("unknown id: %v, want ErrNotFound", err)
	}
	other := newUser(t, "user", "lastpk")
	if _, err := repo.DeletePasskeyCredential(ctx, other.ID, last, api.SignInSupport{}, api.KeptAccess{}); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("another user's passkey: %v, want ErrNotFound", err)
	}

	now := mustNow()
	if err := repo.CreateEmailOTP(ctx, "lp-"+suffix(t), u.ID, "lastpk-"+suffix(t)+"@example.net", "h", "onboard_email", now.Add(5*time.Minute)); err != nil {
		t.Fatalf("CreateEmailOTP: %v", err)
	}
	if _, _, err := repo.VerifyEmailOTP(ctx, u.ID, "onboard_email", "h", now, api.KeptAccess{}); err != nil {
		t.Fatalf("VerifyEmailOTP: %v", err)
	}
	if _, err := repo.DeletePasskeyCredential(ctx, u.ID, last, api.SignInSupport{}, api.KeptAccess{}); !errors.Is(err, api.ErrLastPasskey) {
		t.Fatalf("last passkey, verified on a host without mail: %v, want ErrLastPasskey", err)
	}
	if _, err := repo.DeletePasskeyCredential(ctx, u.ID, last, api.SignInSupport{Mail: true}, api.KeptAccess{}); err != nil {
		t.Fatalf("last passkey, verified: %v", err)
	}
	if n := count(t, u.ID); n != 0 {
		t.Fatalf("%d passkeys left after the allowed delete, want 0", n)
	}
}

func TestAssignPasskeyDomainFillsOnlyEmptyRows(t *testing.T) {
	ctx := context.Background()
	r, isolated := setupRepository(t)
	u, err := r.CreateUser(ctx, api.CreateUserInput{Username: "pkdomain", Role: "user"}, "pgint")
	if err != nil {
		t.Fatal(err)
	}
	for id, domain := range map[string]string{"unmarked": "", "elsewhere": "console.old.example"} {
		if _, err := isolated.ExecContext(ctx,
			`INSERT INTO webauthn_credentials (id, user_id, credential_id, public_key, domain) VALUES ($1,$2,$1,'pk',$3)`,
			id, u.ID, domain); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	for _, domain := range []string{"console.first.example", "console.second.example"} {
		if err := r.AssignPasskeyDomain(ctx, domain); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]string{"unmarked": "console.first.example", "elsewhere": "console.old.example"} {
		var got string
		if err := isolated.QueryRowContext(ctx, `SELECT domain FROM webauthn_credentials WHERE id = $1`, id).Scan(&got); err != nil || got != want {
			t.Fatalf("%s belongs to %q (%v), want %q", id, got, err, want)
		}
	}
}

func setupRepository(t *testing.T) (*api.PGRepo, *sql.DB) {
	t.Helper()
	drv, ms := emptySchema(t)
	if _, err := store.Up(context.Background(), drv, ms); err != nil {
		t.Fatal(err)
	}
	return api.NewPGRepo(drv.DB()), drv.DB()
}

func emptySchema(t *testing.T) (*store.PostgresDriver, []store.Migration) {
	t.Helper()
	schema := "setup_" + suffix(t)
	mustExec(t, `CREATE SCHEMA `+schema)
	u, err := url.Parse(os.Getenv("FELIS_TEST_PG_URL"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	drv, err := store.Open(context.Background(), u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { drv.Close(); mustExec(t, `DROP SCHEMA `+schema+` CASCADE`) })
	ms, err := store.LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	return drv, ms
}

func TestCompleteOwnerSetupSerializesFirstOwner(t *testing.T) {
	r, setupDB := setupRepository(t)
	now := mustNow()
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, err := r.CompleteOwnerSetup(context.Background(), fmt.Sprintf("racer-%d", i), now, fmt.Sprintf("token-%d", i), now.Add(time.Hour))
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := setupDB.QueryRow(`SELECT count(*) FROM users WHERE role = 'owner'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("owners = %d %v", count, err)
	}
	if err := setupDB.QueryRow(`SELECT count(*) FROM setup_tokens`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("links = %d %v", count, err)
	}
}

func TestOwnerSetupIsClosedOnceTheOwnerHasAnEmergencyPassword(t *testing.T) {
	r, setupDB := setupRepository(t)
	now := mustNow()
	if _, _, err := r.CompleteOwnerSetup(context.Background(), "first", now, "first-link", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := setupDB.Exec(`UPDATE users SET owner_password_hash = 'hash' WHERE role = 'owner'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.CompleteOwnerSetup(context.Background(), "second", now, "second-link", now.Add(time.Hour)); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("setup beside an Owner with a password = %v, want ErrConflict", err)
	}
	var links int
	if err := setupDB.QueryRow(`SELECT count(*) FROM setup_tokens WHERE token_hash = 'second-link'`).Scan(&links); err != nil || links != 0 {
		t.Fatalf("the refused setup left %d sign-in links (%v), want none", links, err)
	}
}

func TestOwnerResetKeepsTheSignInPageOpenToUsers(t *testing.T) {
	ctx := context.Background()
	r, setupDB := setupRepository(t)
	now := mustNow()
	expect := func(stage string, want bool) {
		t.Helper()
		if got, err := r.SignInConfigured(ctx); err != nil || got != want {
			t.Fatalf("%s: sign-in configured = %t (%v), want %t", stage, got, err, want)
		}
	}
	if _, _, err := r.CompleteOwnerSetup(ctx, "first", now, "first-link", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	expect("the setup link is still unused", false)
	if _, err := setupDB.Exec(`UPDATE users SET owner_password_hash = 'hash' WHERE role = 'owner'`); err != nil {
		t.Fatal(err)
	}
	expect("the Owner set a password", true)
	if _, err := r.CreateUser(ctx, api.CreateUserInput{Username: "player", Role: "user"}, "pgint"); err != nil {
		t.Fatal(err)
	}
	if err := r.UpsertOwner(ctx, "unused", "owner", ""); err != nil {
		t.Fatal(err)
	}
	expect("the Owner was reset beside a regular user", true)
}

func TestCompleteOwnerSetupCreationRollsBack(t *testing.T) {
	r, setupDB := setupRepository(t)
	now := mustNow()
	if _, err := setupDB.Exec(`ALTER TABLE setup_tokens ADD CONSTRAINT reject_setup_token CHECK (token_hash <> 'rejected')`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.CompleteOwnerSetup(context.Background(), "rolled-back", now, "rejected", now.Add(time.Hour)); err == nil {
		t.Fatal("failed token insert accepted")
	}
	var count int
	if err := setupDB.QueryRow(`SELECT count(*) FROM users`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial Owner remained: %d %v", count, err)
	}
	if err := setupDB.QueryRow(`SELECT count(*) FROM platform_settings WHERE key = $1`, api.LocalAuthEnabledKey).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial local-auth setting remained: %d %v", count, err)
	}
}

func TestSubmitPendingCapHoldsUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "subcap")
	s := submit.NewPGStore(db)
	now := mustNow()
	const limit, tries = 3, 12
	sfx := suffix(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	admitted, refused := 0, 0
	for i := 0; i < tries; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("sub-cap-%d-%s", i, sfx)
			_, err := s.CreateSubmission(ctx, &submit.Submission{ID: id, SubmittedBy: u.ID, DisplayName: "cap",
				ContextRef: "s3://bucket/" + id, Status: submit.StatusPendingReview, CreatedAt: now}, limit)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				admitted++
			case errors.Is(err, submit.ErrQuotaExceeded):
				refused++
			default:
				t.Errorf("create %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	if admitted != limit || refused != tries-limit {
		t.Fatalf("admitted %d, refused %d; want %d and %d", admitted, refused, limit, tries-limit)
	}
	var pending int
	if err := db.QueryRow(`SELECT count(*) FROM image_submissions WHERE submitted_by = $1 AND status = 'pending_review'`, u.ID).Scan(&pending); err != nil || pending != limit {
		t.Fatalf("pending = (%d, %v), want %d", pending, err, limit)
	}
}

func assertConsumed(t *testing.T, userID, purpose string, want bool) {
	t.Helper()
	var consumed bool
	if err := db.QueryRow(`SELECT consumed_at IS NOT NULL FROM email_otps WHERE user_id=$1 AND purpose=$2 ORDER BY created_at DESC LIMIT 1`,
		userID, purpose).Scan(&consumed); err != nil {
		t.Fatalf("read consumed: %v", err)
	}
	if consumed != want {
		t.Fatalf("consumed = %v, want %v", consumed, want)
	}
}

func assertEmailProven(t *testing.T, userID, wantEmail string, wantVerified bool) {
	t.Helper()
	var email string
	var verified bool
	if err := db.QueryRow(`SELECT COALESCE(email,''), COALESCE(email_verified,false) FROM users WHERE id=$1`, userID).
		Scan(&email, &verified); err != nil {
		t.Fatalf("read user email: %v", err)
	}
	if email != wantEmail || verified != wantVerified {
		t.Fatalf("user email = (%q, %v), want (%q, %v)", email, verified, wantEmail, wantVerified)
	}
}
