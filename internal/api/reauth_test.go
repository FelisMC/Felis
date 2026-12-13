package api

import (
	"net/http"
	"testing"
	"time"
)

const opTok = "tok-op"

// reauthFixture starts player and staff sessions without recent proof so each case explicitly establishes its factor.
func reauthFixture(t *testing.T) *sessionsFixture {
	t.Helper()
	f := newSessionsFixture(t)
	f.api.Passkey = &fakePasskeyVerifier{}
	f.repo.staff["pam"] = &StaffUser{ID: "u3", Username: "pam", Email: "pam@example.net", Role: "admin", EmailVerified: true}
	now := f.api.now()
	f.repo.sessions[hashCookie(opTok)] = &fakeSession{userID: "u3", lastSeen: now, expiresAt: now.Add(time.Hour)}
	for _, s := range f.repo.sessions {
		s.reauthAt = time.Time{}
	}
	f.eh = f.api.ExternalHandler()
	return f
}

func (f *sessionsFixture) reauthAt(tok string) time.Time {
	return f.repo.sessions[hashCookie(tok)].reauthAt
}

func (f *sessionsFixture) setReauth(tok string, at time.Time) {
	f.repo.sessions[hashCookie(tok)].reauthAt = at
}

func jsonCookie(tok string) map[string]string {
	h := asCookie(tok)
	h["Content-Type"] = "application/json"
	return h
}

func TestSigningInByBindCodeIsNoReauth(t *testing.T) {
	api, repo := seedBindAPI(t)
	mintBindCode(t, api, repo, "ABCD2345", bindTestUUID, authSourceMojang)
	w := do(api.ExternalHandler(), "POST", "/api/v1/auth/bind", `{"code":"ABCD2345"}`, jsonHeader)
	if w.Code != http.StatusOK {
		t.Fatalf("bind = %d (%s)", w.Code, w.Body.String())
	}
	if s := repo.sessions[hashCookie(sessionCookieValue(t, w))]; !s.reauthAt.IsZero() {
		t.Fatalf("reauth_at = %v, want none after a bind-code sign-in", s.reauthAt)
	}
}

type guardedChange struct {
	name, method, path, body string
	ok                       int
	untouched                func(f *sessionsFixture) bool
}

var guardedChanges = []guardedChange{
	{"add a passkey", "POST", "/api/v1/account/passkey/register/begin", "", http.StatusOK,
		func(f *sessionsFixture) bool { return len(f.repo.passkeyChallenges) == 0 }},
	{"remove a passkey", "DELETE", "/api/v1/account/passkey/credentials/a", "", http.StatusNoContent,
		func(f *sessionsFixture) bool { _, ok := f.repo.passkeyCreds["a"]; return ok }},
	{"change the email", "POST", "/api/v1/account/email/start", `{"email":"steve@new.example"}`, http.StatusAccepted,
		func(f *sessionsFixture) bool { return len(f.repo.otps) == 0 }},
	{"record an unverified email", "POST", "/api/v1/account/email", `{"email":"steve@new.example"}`, http.StatusOK,
		func(f *sessionsFixture) bool { return f.repo.staff["steve"].EmailVerified }},
}

func TestGuardedChangesNeedARecentReauth(t *testing.T) {
	for _, tc := range []struct {
		name   string
		proof  time.Duration // proof age; -1 means no proof
		wantOK bool
	}{
		{"never proved", -1, false},
		{"proved 6 minutes ago", 6 * time.Minute, false},
		{"proved exactly 5 minutes ago", 5 * time.Minute, false},
		{"proved 4m59s ago", 5*time.Minute - time.Second, true},
		{"proved just now", 0, true},
	} {
		for _, g := range guardedChanges {
			t.Run(tc.name+"/"+g.name, func(t *testing.T) {
				f := reauthFixture(t)
				f.api.Mailer = &captureMailer{}
				f.repo.passkeyCreds["a"] = PasskeyCredential{ID: "a", UserID: "u1", CredentialID: "c-a", UserVerified: true, CreatedAt: frozenNow}
				if tc.proof >= 0 {
					f.setReauth(laptopTok, f.api.now().Add(-tc.proof))
				}
				w := do(f.eh, g.method, g.path, g.body, jsonCookie(laptopTok))
				if tc.wantOK {
					if w.Code != g.ok {
						t.Fatalf("%s = %d (%s), want %d", g.name, w.Code, w.Body.String(), g.ok)
					}
					return
				}
				if w.Code != http.StatusForbidden || decodeErr(t, w) != "reauth_required" {
					t.Fatalf("%s = %d (%s), want 403 reauth_required", g.name, w.Code, w.Body.String())
				}
				if !g.untouched(f) {
					t.Fatalf("%s went through despite the refusal", g.name)
				}
			})
		}
	}
}

func TestUnverifiedEmailIsNoFactor(t *testing.T) {
	f := reauthFixture(t)
	f.repo.staff["alex"].Email = "alex@example.net"
	if w := do(f.eh, "POST", "/api/v1/account/passkey/register/begin", "", asCookie(alexTok)); w.Code != http.StatusOK {
		t.Fatalf("register begin = %d (%s)", w.Code, w.Body.String())
	}
}

func TestPasskeyAloneNeedsReauth(t *testing.T) {
	f := reauthFixture(t)
	f.repo.passkeyCreds["x"] = PasskeyCredential{ID: "x", UserID: "u2", CredentialID: "c-x", CreatedAt: frozenNow}
	w := do(f.eh, "POST", "/api/v1/account/passkey/register/begin", "", asCookie(alexTok))
	if w.Code != http.StatusForbidden || decodeErr(t, w) != "reauth_required" {
		t.Fatalf("register begin = %d (%s), want 403 reauth_required", w.Code, w.Body.String())
	}
}

func TestReauthCodeIsItsOwnPurpose(t *testing.T) {
	f := reauthFixture(t)
	mailer := &captureMailer{}
	f.api.Mailer = mailer
	f.setReauth(laptopTok, f.api.now())
	if w := do(f.eh, "POST", "/api/v1/account/email/start", `{"email":"steve@new.example"}`, jsonCookie(laptopTok)); w.Code != http.StatusAccepted {
		t.Fatalf("email start = %d (%s)", w.Code, w.Body.String())
	}
	w := do(f.eh, "POST", "/api/v1/account/reauth/email/verify", `{"code":"`+mailer.code+`"}`, jsonCookie(phoneTok))
	if w.Code != http.StatusBadRequest || decodeErr(t, w) != "invalid_code" {
		t.Fatalf("onboarding code on the reauth door = %d (%s), want 400 invalid_code", w.Code, w.Body.String())
	}
}

func TestOperatorsCannotReauthByEmail(t *testing.T) {
	f := reauthFixture(t)
	mailer := &captureMailer{}
	f.api.Mailer = mailer
	for _, path := range []string{"/api/v1/account/reauth/email/start", "/api/v1/account/reauth/email/verify"} {
		w := do(f.eh, "POST", path, `{"code":"123456"}`, jsonCookie(opTok))
		if w.Code != http.StatusForbidden || decodeErr(t, w) != "staff_reauth" {
			t.Fatalf("%s = %d (%s), want 403 staff_reauth", path, w.Code, w.Body.String())
		}
	}
	if mailer.calls != 0 {
		t.Fatal("a code was mailed to an operator")
	}
}

func TestReauthByEmailNeedsAVerifiedAddress(t *testing.T) {
	f := reauthFixture(t)
	f.api.Mailer = &captureMailer{}
	f.repo.staff["alex"].Email = "alex@example.net"
	w := do(f.eh, "POST", "/api/v1/account/reauth/email/start", "", asCookie(alexTok))
	if w.Code != http.StatusConflict || decodeErr(t, w) != "no_step_up_factor" {
		t.Fatalf("start = %d (%s), want 409 no_step_up_factor", w.Code, w.Body.String())
	}
}

func TestReauthPasskeyChallengeIsItsOwnPurpose(t *testing.T) {
	f := reauthFixture(t)
	pv := f.api.Passkey.(*fakePasskeyVerifier)
	pv.assertion = VerifiedAssertion{CredentialID: "c-a", SignCount: 5, UserVerified: true}
	f.repo.passkeyCreds["a"] = PasskeyCredential{ID: "a", UserID: "u1", CredentialID: "c-a", UserVerified: true, CreatedAt: frozenNow}
	if err := f.repo.CreatePasskeyChallenge(t.Context(), "m1", "u1", passkeyPurposeMigrate, []byte("s"), f.api.now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	w := do(f.eh, "POST", "/api/v1/account/reauth/passkey/finish", `{"assertion":{"id":"c-a"}}`, jsonCookie(laptopTok))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("finish on a migration challenge = %d (%s), want 400", w.Code, w.Body.String())
	}
}
