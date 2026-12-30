//go:build pgint

package pgint

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
)

func ownerWithPassword(t *testing.T, prefix, hash string) *api.UserView {
	t.Helper()
	owner := newUser(t, "owner", prefix)
	if _, err := repo.SetOwnerPasswordFallback(context.Background(), owner.ID, hash, api.KeptAccess{}); err != nil {
		t.Fatalf("SetOwnerPasswordFallback: %v", err)
	}
	t.Cleanup(func() {
		if _, err := repo.SetOwnerPasswordFallback(context.Background(), owner.ID, "", api.KeptAccess{}); err != nil {
			t.Errorf("clear the owner password: %v", err)
		}
	})
	return owner
}

func newPasskey(t *testing.T, userID string) api.PasskeyCredential {
	t.Helper()
	cred := api.PasskeyCredential{
		ID: "pk-" + suffix(t), UserID: userID, CredentialID: "cred-" + suffix(t), PublicKey: "pub",
		UserVerified: true, CreatedAt: mustNow(),
	}
	if err := repo.CreatePasskeyCredential(context.Background(), cred); err != nil {
		t.Fatalf("CreatePasskeyCredential: %v", err)
	}
	return cred
}

func replaceTOTP(userID, secret string, keep *api.KeptAccess) error {
	ctx := context.Background()
	if err := repo.StageTOTP(ctx, userID, []byte(secret), mustNow()); err != nil {
		return err
	}
	_, err := repo.ConfirmTOTP(ctx, userID, []byte(secret), 1, mustNow(), keep)
	return err
}

func signIn(t *testing.T, userID string, checked api.SignInCredential) error {
	return repo.CreateSession(context.Background(), api.NewSession{
		TokenHash: "signin-" + suffix(t), UserID: userID, CreatedAt: mustNow(), ExpiresAt: mustNow().Add(time.Hour),
		UserAgent: "agent", ClientIP: "192.0.2.1", Checked: checked,
	})
}

func TestASignInWithAWithdrawnCredentialIsRefused(t *testing.T) {
	ctx := context.Background()
	owner := ownerWithPassword(t, "withdrawn", "hash-old")
	passkey := newPasskey(t, owner.ID)
	if err := replaceTOTP(owner.ID, "secret-old", nil); err != nil {
		t.Fatalf("enable the authenticator: %v", err)
	}
	address := "withdrawn-" + suffix(t) + "@example.net"
	mustExec(t, `UPDATE users SET email = $2, email_verified = true WHERE id = $1`, owner.ID, address)

	for _, c := range []struct {
		name     string
		checked  api.SignInCredential
		withdraw func() error
	}{
		{"authenticator", api.SignInCredential{TOTPSecretEnc: []byte("secret-old")}, func() error {
			return replaceTOTP(owner.ID, "secret-new", &api.KeptAccess{})
		}},
		{"passkey", api.SignInCredential{PasskeyID: passkey.CredentialID}, func() error {
			_, err := repo.DeletePasskeyCredential(ctx, owner.ID, passkey.ID, api.SignInSupport{}, api.KeptAccess{})
			return err
		}},
		{"password", api.SignInCredential{OwnerPasswordHash: "hash-old"}, func() error {
			_, err := repo.SetOwnerPasswordFallback(ctx, owner.ID, "hash-new", api.KeptAccess{})
			return err
		}},
		{"e-mail address", api.SignInCredential{Email: address}, func() error {
			mustExec(t, `UPDATE users SET email = $2 WHERE id = $1`, owner.ID, "new-"+address)
			return repo.RevokeAllUserSessions(ctx, owner.ID)
		}},
	} {
		if err := signIn(t, owner.ID, c.checked); err != nil {
			t.Fatalf("sign-in with the current %s: %v", c.name, err)
		}
		if err := c.withdraw(); err != nil {
			t.Fatalf("withdraw the %s: %v", c.name, err)
		}
		if err := signIn(t, owner.ID, c.checked); !errors.Is(err, api.ErrNotFound) {
			t.Errorf("sign-in with the withdrawn %s = %v, want ErrNotFound", c.name, err)
		}
		if left := listedHashes(t, owner.ID, mustNow()); len(left) != 0 {
			t.Errorf("sessions after the %s was withdrawn = %v, want none", c.name, left)
		}
	}
}

func TestASignInUnderWayDoesNotOutliveAPasswordChange(t *testing.T) {
	ctx := context.Background()
	owner := ownerWithPassword(t, "underway", "hash-old")
	other := newSession(t, owner.ID, "underway", mustNow().Add(time.Hour))

	// Holding the other session stops the password change after it has locked the account.
	hold, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = hold.Rollback() }()
	if _, err := hold.Exec(`SELECT 1 FROM sessions WHERE token_hash = $1 FOR UPDATE`, other); err != nil {
		t.Fatalf("hold the other session: %v", err)
	}
	changed := make(chan error, 1)
	go func() {
		_, err := repo.SetOwnerPasswordFallback(ctx, owner.ID, "hash-new", api.KeptAccess{})
		changed <- err
	}()
	waitForLockWait(t, "UPDATE sessions")
	signedIn := make(chan error, 1)
	go func() { signedIn <- signIn(t, owner.ID, api.SignInCredential{OwnerPasswordHash: "hash-old"}) }()
	waitForLockWait(t, "%FROM users")
	if err := hold.Commit(); err != nil {
		t.Fatalf("release the other session: %v", err)
	}

	if err := <-changed; err != nil {
		t.Fatalf("change the password: %v", err)
	}
	if err := <-signedIn; !errors.Is(err, api.ErrNotFound) {
		t.Errorf("sign-in with the former password = %v, want ErrNotFound", err)
	}
	if left := listedHashes(t, owner.ID, mustNow()); len(left) != 0 {
		t.Errorf("sessions after the password change = %v, want none", left)
	}
}

func TestTheBrowserOfARevokedSessionIsNotRemembered(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	u := newUser(t, "user", "forgotten")
	session := newSession(t, u.ID, "forgotten", now.Add(time.Hour))
	if err := repo.RevokeAllUserSessions(ctx, u.ID); err != nil {
		t.Fatalf("RevokeAllUserSessions: %v", err)
	}

	device := "dev-forgotten-" + suffix(t)
	if err := repo.UpsertTrustedDevice(ctx, u.ID, device, session, now, now.Add(time.Hour), 10); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("UpsertTrustedDevice after the revocation = %v, want ErrNotFound", err)
	}
	if ok, err := repo.IsTrustedDeviceActive(ctx, u.ID, device, now); err != nil || ok {
		t.Errorf("device of the revoked session = %v, %v; want it unknown", ok, err)
	}
}

func TestAFactorChangeEndsEveryOtherSignIn(t *testing.T) {
	ctx := context.Background()
	on := api.SignInSupport{Mail: true}
	owner := ownerWithPassword(t, "change", "hash-old")
	mustExec(t, `UPDATE users SET email = $2, email_verified = true WHERE id = $1`,
		owner.ID, "change-"+suffix(t)+"@example.net")
	passkey := newPasskey(t, owner.ID)
	if err := replaceTOTP(owner.ID, "secret-old", nil); err != nil {
		t.Fatalf("enable the authenticator: %v", err)
	}

	for _, c := range []struct {
		name   string
		change func(api.KeptAccess) error
	}{
		{"a new password", func(keep api.KeptAccess) error {
			_, err := repo.SetOwnerPasswordFallback(ctx, owner.ID, "hash-new", keep)
			return err
		}},
		{"a new proven address", func(keep api.KeptAccess) error {
			address := "proven-" + suffix(t) + "@example.net"
			if err := repo.CreateEmailOTP(ctx, "proven-"+suffix(t), owner.ID, address, "h-proven", "onboard_email", mustNow().Add(time.Minute)); err != nil {
				return err
			}
			_, _, err := repo.VerifyEmailOTP(ctx, owner.ID, "onboard_email", "h-proven", mustNow(), keep)
			return err
		}},
		{"a new unproven address", func(keep api.KeptAccess) error {
			_, err := repo.ChangeOwnEmail(ctx, owner.ID, "unproven-"+suffix(t)+"@example.net", on, keep)
			mustExec(t, `UPDATE users SET email_verified = true WHERE id = $1`, owner.ID)
			return err
		}},
		{"an unlinked game account", func(keep api.KeptAccess) error {
			mcUUID := testUUID(t)
			if err := repo.LinkAccount(ctx, owner.ID, mcUUID, "mojang"); err != nil {
				return err
			}
			_, err := repo.UnlinkOwnAccount(ctx, owner.ID, mcUUID, on, keep)
			return err
		}},
		{"a new authenticator", func(keep api.KeptAccess) error {
			return replaceTOTP(owner.ID, "secret-new", &keep)
		}},
		{"a removed authenticator", func(keep api.KeptAccess) error {
			_, err := repo.RemoveOwnTOTP(ctx, owner.ID, on, keep)
			return err
		}},
		{"a removed passkey", func(keep api.KeptAccess) error {
			_, err := repo.DeletePasskeyCredential(ctx, owner.ID, passkey.ID, on, keep)
			return err
		}},
		{"a removed password", func(keep api.KeptAccess) error {
			_, err := repo.DisableOwnerPassword(ctx, owner.ID, on, keep)
			return err
		}},
	} {
		now := mustNow()
		soon := now.Add(time.Hour)
		own := api.KeptAccess{SessionHash: newSession(t, owner.ID, "own", soon), DeviceID: "dev-own-" + suffix(t)}
		newSession(t, owner.ID, "other", soon)
		otherDevice := "dev-other-" + suffix(t)
		for _, id := range []string{own.DeviceID, otherDevice} {
			if err := repo.UpsertTrustedDevice(ctx, owner.ID, id, own.SessionHash, now, soon, 10); err != nil {
				t.Fatalf("UpsertTrustedDevice: %v", err)
			}
		}
		_, key := newKey(t, owner.ID, "other", &soon)
		link := "link-" + suffix(t)
		if err := repo.CreateSetupToken(ctx, link, owner.ID, soon); err != nil {
			t.Fatalf("CreateSetupToken: %v", err)
		}

		if err := c.change(own); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		if left := listedHashes(t, owner.ID, mustNow()); !slices.Equal(left, []string{own.SessionHash}) {
			t.Errorf("sessions after %s = %v, want only the one that made the change", c.name, left)
		}
		if _, _, err := repo.APITokenUser(ctx, key, mustNow()); !errors.Is(err, api.ErrNotFound) {
			t.Errorf("API key after %s = %v, want ErrNotFound", c.name, err)
		}
		if _, err := repo.SetupTokenUser(ctx, link, mustNow()); !errors.Is(err, api.ErrNotFound) {
			t.Errorf("sign-in link after %s = %v, want ErrNotFound", c.name, err)
		}
		if ok, err := repo.IsTrustedDeviceActive(ctx, owner.ID, own.DeviceID, mustNow()); err != nil || !ok {
			t.Errorf("own device after %s = %v, %v; want it remembered", c.name, ok, err)
		}
		if ok, err := repo.IsTrustedDeviceActive(ctx, owner.ID, otherDevice, mustNow()); err != nil || ok {
			t.Errorf("other device after %s = %v, %v; want it forgotten", c.name, ok, err)
		}
	}
}

func TestOnlyALiveSessionOfTheAccountCreatesAnAPIKey(t *testing.T) {
	ctx := context.Background()
	u, stranger := newUser(t, "user", "key-ended"), newUser(t, "user", "key-stranger")
	ended := newSession(t, u.ID, "ended", mustNow().Add(time.Hour))
	if err := repo.RevokeUserSession(ctx, u.ID, ended); err != nil {
		t.Fatalf("RevokeUserSession: %v", err)
	}
	for name, session := range map[string]string{
		"an ended session":          ended,
		"another account's session": newSession(t, stranger.ID, "stranger", mustNow().Add(time.Hour)),
	} {
		tok := &api.APIToken{ID: "ended-" + suffix(t), UserID: u.ID, Name: "late", Prefix: "felis_pat_late", Scope: api.KeyFull}
		if err := repo.CreateAPIToken(ctx, tok, "hash-"+tok.ID, session, 10, mustNow()); !errors.Is(err, api.ErrNotFound) {
			t.Errorf("API key from %s = %v, want ErrNotFound", name, err)
		}
	}
	if keys, err := repo.ListAPITokens(ctx, u.ID, mustNow()); err != nil || len(keys) != 0 {
		t.Errorf("ListAPITokens = %v, %v; want no key", keys, err)
	}
}

func TestASessionLastUsedFarInTheFutureIsRefused(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	u := newUser(t, "user", "clock")
	hash := newSession(t, u.ID, "clock", now.Add(31*24*time.Hour))

	setLastSeen(t, hash, now.Add(30*24*time.Hour))
	if _, err := repo.SessionUser(ctx, hash, now); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("session last used 30 days ahead = %v, want ErrNotFound", err)
	}
	setLastSeen(t, hash, now.Add(10*time.Minute))
	if _, err := repo.SessionUser(ctx, hash, now); err != nil {
		t.Errorf("session last used on a host 10 minutes ahead = %v, want it accepted", err)
	}
}
