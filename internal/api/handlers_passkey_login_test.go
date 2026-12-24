package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// seedLoginPasskeyAPI uses a mixed-case verified address and canned passkey proof for pre-session login.
func seedLoginPasskeyAPI(t *testing.T) (*API, *fakeRepo, *fakePasskeyVerifier) {
	t.Helper()
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	repo.staff["player"] = &StaffUser{
		ID: "u1", Username: "player", Email: "Player@Example.NET",
		Role: "user", EmailVerified: true,
	}
	repo.passkeyCreds["row1"] = PasskeyCredential{
		ID: "row1", UserID: "u1", CredentialID: "cred-1", Domain: testPasskeyDomain, PublicKey: "k", UserVerified: true, CreatedAt: frozenNow,
	}
	v := &fakePasskeyVerifier{
		options:   json.RawMessage(`{"publicKey":{"challenge":"YXNzZXJ0"}}`),
		assertion: VerifiedAssertion{CredentialID: "cred-1", UserVerified: true},
	}
	api := newTestAPI(repo, newFakeCluster())
	api.Passkey = v
	return api, repo, v
}

// plantLoginChallenge matches loginAssertion("cred-1", "YXNzZXJ0") under the frozen fixture clock.
func plantLoginChallenge(repo *fakeRepo, id string, expiresAt time.Time) {
	repo.passkeyChallenges[id] = &fakePasskeyChallenge{
		id: id, userID: "u1", purpose: passkeyPurposeLogin, challenge: "YXNzZXJ0", source: "192.0.2.1",
		sessionData: []byte("login-session:u1"), expiresAt: expiresAt, createdAt: expiresAt,
	}
}

func TestPasskeyBeginDoesNotTellWhichAddressesHaveOne(t *testing.T) {
	api, repo, v := seedLoginPasskeyAPI(t)
	repo.staff["bare"] = &StaffUser{ID: "u2", Username: "bare", Email: "bare@example.net", Role: "user", EmailVerified: true}
	eh := api.ExternalHandler()
	standIn := func(email string) string {
		t.Helper()
		w := do(eh, "POST", "/api/v1/auth/passkey/login/begin", `{"email":"`+email+`"}`, jsonHeader)
		if w.Code != http.StatusOK {
			t.Fatalf("begin for %s = %d (%s), want 200 as for an address with a passkey", email, w.Code, w.Body.String())
		}
		if v.lastUser.ID != "" || len(v.lastUser.Credentials) != 1 {
			t.Fatalf("begin for %s offered %+v, want one credential of no account", email, v.lastUser)
		}
		return v.lastUser.Credentials[0].CredentialID
	}

	if w := do(eh, "POST", "/api/v1/auth/passkey/login/begin", `{"email":"player@example.net"}`, jsonHeader); w.Code != http.StatusOK || v.lastUser.ID != "u1" {
		t.Fatalf("begin for an enrolled account = %d for %q (%s)", w.Code, v.lastUser.ID, w.Body.String())
	}
	bare, unknown := standIn("bare@example.net"), standIn("nobody@example.net")
	if bare == unknown {
		t.Fatal("two addresses share one stand-in credential")
	}
	if again := standIn("Bare@Example.net"); again != bare {
		t.Fatalf("the stand-in of one address changed between calls: %q, then %q", bare, again)
	}
}

func TestSignInRefusesOverlongNames(t *testing.T) {
	api, repo, _ := seedLoginPasskeyAPI(t)
	repo.settings[ownerPasswordFallbackSettingKey] = encodeOwnerPasswordFallbackSetting(true)
	name := strings.Repeat("a", 300)
	for path, body := range map[string]string{
		"/api/v1/auth/totp/login":     `{"email":"` + name + `","code":"123456"}`,
		"/api/v1/auth/password/login": `{"email":"` + name + `","password":"correct horse battery"}`,
	} {
		if w := do(api.ExternalHandler(), "POST", path, body, jsonHeader); w.Code != http.StatusUnauthorized {
			t.Errorf("%s with a 300-byte name = %d (%s), want 401", path, w.Code, w.Body.String())
		}
	}
	if len(repo.factorAttempts) != 0 {
		t.Fatalf("overlong names were stored: %d attempt rows", len(repo.factorAttempts))
	}
}

func loginAssertion(credID, challenge string) string {
	clientData := base64.RawURLEncoding.EncodeToString(
		[]byte(`{"type":"webauthn.get","challenge":"` + challenge + `","origin":"https://console.example.net"}`))
	return `{"id":"` + credID + `","type":"public-key","response":{"clientDataJSON":"` + clientData + `"}}`
}

func finishBody(email, challenge string) string {
	return `{"email":"` + email + `","assertion":` + loginAssertion("cred-1", challenge) + `}`
}
