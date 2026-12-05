//go:build pgint

package pgint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
)

func TestOwnerPasswordFallbackPGAndPasskeyDelete(t *testing.T) {
	ctx := context.Background()
	o1 := newUser(t, "owner", "pw-o1")
	o2 := newUser(t, "owner", "pw-o2")
	pkID := "pk-" + suffix(t)
	if err := repo.CreatePasskeyCredential(ctx, api.PasskeyCredential{
		ID: pkID, UserID: o1.ID, CredentialID: "cred-" + suffix(t), PublicKey: "pk-pub",
		UserVerified: true, CreatedAt: mustNow(),
	}); err != nil {
		t.Fatalf("CreatePasskeyCredential: %v", err)
	}

	if err := repo.SetOwnerPasswordFallback(ctx, o1.ID, "hash-1", true); err != nil {
		t.Fatalf("SetOwnerPasswordFallback(o1, enable): %v", err)
	}
	raw, err := repo.GetSetting(ctx, "owner_password_fallback")
	if err != nil {
		t.Fatalf("GetSetting(owner_password_fallback): %v", err)
	}
	if !json.Valid(raw) {
		t.Fatalf("owner_password_fallback is not valid JSON: %q", string(raw))
	}
	var flag string
	if err := json.Unmarshal(raw, &flag); err != nil || flag != "enabled" {
		t.Fatalf("owner_password_fallback = %q (%v), want \"enabled\"", string(raw), err)
	}

	// Passkey deletion must query platform_settings (not settings) and allow delete while fallback password is enabled.
	if err := repo.DeletePasskeyCredential(ctx, o1.ID, pkID); err != nil {
		t.Fatalf("DeletePasskeyCredential with owner fallback enabled = %v, want nil", err)
	}

	// Second owner also enables fallback password; disabling o1 leaves global flag enabled and wipes o1 hash.
	if err := repo.SetOwnerPasswordFallback(ctx, o2.ID, "hash-2", true); err != nil {
		t.Fatalf("SetOwnerPasswordFallback(o2, enable): %v", err)
	}
	if err := repo.SetOwnerPasswordFallback(ctx, o1.ID, "", false); err != nil {
		t.Fatalf("SetOwnerPasswordFallback(o1, disable): %v", err)
	}
	h1, err := repo.GetOwnerPasswordHash(ctx, o1.ID)
	if err != nil || h1 != "" {
		t.Fatalf("o1 hash after disable = %q (%v), want empty", h1, err)
	}
	raw, err = repo.GetSetting(ctx, "owner_password_fallback")
	if err != nil {
		t.Fatalf("GetSetting after o1 disable: %v", err)
	}
	_ = json.Unmarshal(raw, &flag)
	if flag != "enabled" {
		t.Fatalf("flag with active o2 hash = %q, want enabled", flag)
	}

	// Disabling the last owner with a password clears the global setting cleanly.
	if err := repo.SetOwnerPasswordFallback(ctx, o2.ID, "", false); err != nil {
		t.Fatalf("SetOwnerPasswordFallback(o2, disable): %v", err)
	}
	raw, err = repo.GetSetting(ctx, "owner_password_fallback")
	if err != nil {
		t.Fatalf("GetSetting after o2 disable: %v", err)
	}
	_ = json.Unmarshal(raw, &flag)
	if flag != "disabled" {
		t.Fatalf("flag after all owners disabled = %q, want disabled", flag)
	}

	// Re-adding and deleting last passkey on unverified o1 with password disabled must return ErrLastPasskey.
	pkID2 := "pk2-" + suffix(t)
	if err := repo.CreatePasskeyCredential(ctx, api.PasskeyCredential{
		ID: pkID2, UserID: o1.ID, CredentialID: "cred2-" + suffix(t), PublicKey: "pk-pub-2",
		UserVerified: true, CreatedAt: mustNow(),
	}); err != nil {
		t.Fatalf("CreatePasskeyCredential 2: %v", err)
	}
	if err := repo.DeletePasskeyCredential(ctx, o1.ID, pkID2); !errors.Is(err, api.ErrLastPasskey) {
		t.Fatalf("DeletePasskeyCredential without fallback = %v, want ErrLastPasskey", err)
	}
}

func TestTrustedDevicesCapRevocationAndRefund(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "dev")
	base := mustNow().Truncate(time.Second)

	for i := 0; i < 12; i++ {
		at := base.Add(time.Duration(i) * time.Minute)
		id := fmt.Sprintf("dev-%s-%02d", suffix(t)[:4], i)
		if i == 0 {
			id = "dev-oldest-" + u.ID
		}
		if i == 11 {
			id = "dev-newest-" + u.ID
		}
		if err := repo.UpsertTrustedDevice(ctx, u.ID, id, at, at.Add(24*time.Hour), 10); err != nil {
			t.Fatalf("UpsertTrustedDevice %d: %v", i, err)
		}
	}
	oldestOK, err := repo.IsTrustedDeviceActive(ctx, u.ID, "dev-oldest-"+u.ID, base.Add(15*time.Minute))
	if err != nil || oldestOK {
		t.Fatalf("oldest device should be evicted past maxActive=10: ok=%v err=%v", oldestOK, err)
	}
	newestOK, err := repo.IsTrustedDeviceActive(ctx, u.ID, "dev-newest-"+u.ID, base.Add(15*time.Minute))
	if err != nil || !newestOK {
		t.Fatalf("newest device should stay active: ok=%v err=%v", newestOK, err)
	}

	if err := repo.RevokeTrustedDevices(ctx, u.ID, "", base.Add(16*time.Minute)); err != nil {
		t.Fatalf("RevokeTrustedDevices: %v", err)
	}
	newestOK, err = repo.IsTrustedDeviceActive(ctx, u.ID, "dev-newest-"+u.ID, base.Add(17*time.Minute))
	if err != nil || newestOK {
		t.Fatalf("newest device remained active after revoke all: ok=%v err=%v", newestOK, err)
	}

	bKey := "totp-login:dev-acct:" + u.ID
	for i := 0; i < 3; i++ {
		admitted, _, err := repo.ReserveFactorAttempt(ctx, bKey, base, time.Hour, 5)
		if err != nil || !admitted {
			t.Fatalf("ReserveFactorAttempt %d = (%v, %v)", i, admitted, err)
		}
	}
	if err := repo.RefundFactorAttempt(ctx, bKey); err != nil {
		t.Fatalf("RefundFactorAttempt: %v", err)
	}
	var attempts int
	if err := db.QueryRow(`SELECT attempts FROM auth_factor_attempts WHERE bucket_key = $1`, bKey).Scan(&attempts); err != nil {
		t.Fatalf("scan attempts: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts after refund = %d, want 2", attempts)
	}
}

func TestFactorAttemptsForgetBucketsPastTheLongestWindow(t *testing.T) {
	ctx := context.Background()
	base := mustNow().Truncate(time.Second)
	stale := "pw-login:anon:stale-" + suffix(t)
	fresh := "pw-login:anon:fresh-" + suffix(t)
	if _, _, err := repo.ReserveFactorAttempt(ctx, stale, base, time.Hour, 5); err != nil {
		t.Fatalf("ReserveFactorAttempt stale: %v", err)
	}
	if _, _, err := repo.ReserveFactorAttempt(ctx, fresh, base.Add(23*time.Hour), time.Hour, 5); err != nil {
		t.Fatalf("ReserveFactorAttempt fresh: %v", err)
	}
	if _, _, err := repo.ReserveFactorAttempt(ctx, "pw-login:anon:later-"+suffix(t), base.Add(25*time.Hour), time.Hour, 5); err != nil {
		t.Fatalf("ReserveFactorAttempt later: %v", err)
	}
	var left []string
	rows, err := db.Query(`SELECT bucket_key FROM auth_factor_attempts WHERE bucket_key IN ($1, $2) ORDER BY bucket_key`, stale, fresh)
	if err != nil {
		t.Fatalf("query buckets: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatalf("scan bucket: %v", err)
		}
		left = append(left, k)
	}
	if len(left) != 1 || left[0] != fresh {
		t.Fatalf("buckets left = %v, want only %s", left, fresh)
	}
}

func TestUpdateUserRoleChangeRevokesSessionsKeysAndDevices(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "role-rev")
	now := mustNow().Truncate(time.Second)

	sessHash := newSession(t, u.ID, "role-sess", now.Add(time.Hour))
	if err := repo.CreateAPIToken(ctx, &api.APIToken{
		ID: "tok-plain-" + suffix(t), UserID: u.ID, Name: "plain", Prefix: "felis_pat_11111111",
	}, "hash-plain-"+suffix(t), 10, now); err != nil {
		t.Fatalf("CreateAPIToken plain: %v", err)
	}
	devID := "dev-role-" + u.ID
	if err := repo.UpsertTrustedDevice(ctx, u.ID, devID, now, now.Add(time.Hour), 10); err != nil {
		t.Fatalf("UpsertTrustedDevice: %v", err)
	}

	// Username-only update must leave sessions, API keys, and trusted devices intact.
	newName := u.Username + "-renamed"
	if _, err := repo.UpdateUser(ctx, u.ID, api.UpdateUserInput{Username: &newName}, "owner"); err != nil {
		t.Fatalf("UpdateUser username: %v", err)
	}
	if _, err := repo.SessionUser(ctx, sessHash, now); err != nil {
		t.Fatalf("session revoked on username edit: %v", err)
	}
	if toks, err := repo.ListAPITokens(ctx, u.ID, now); err != nil || len(toks) != 1 {
		t.Fatalf("api tokens after username edit = (%d, %v), want 1", len(toks), err)
	}
	if ok, err := repo.IsTrustedDeviceActive(ctx, u.ID, devID, now); err != nil || !ok {
		t.Fatalf("device after username edit = (%v, %v), want true", ok, err)
	}

	// Role change (promotion OR demotion) must revoke all sessions, API keys, and trusted devices atomically.
	adminRole := "admin"
	if _, err := repo.UpdateUser(ctx, u.ID, api.UpdateUserInput{Role: &adminRole}, "owner"); err != nil {
		t.Fatalf("UpdateUser role: %v", err)
	}
	if _, err := repo.SessionUser(ctx, sessHash, now); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("session remained valid after promotion: %v", err)
	}
	if toks, err := repo.ListAPITokens(ctx, u.ID, now); err != nil || len(toks) != 0 {
		t.Fatalf("api tokens remained active after promotion: (%d, %v)", len(toks), err)
	}
	if ok, err := repo.IsTrustedDeviceActive(ctx, u.ID, devID, now); err != nil || ok {
		t.Fatalf("device remained active after promotion: (%v, %v)", ok, err)
	}
}
