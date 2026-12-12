package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// seedDiscoverableLoginAPI supplies a resident-credential userHandle resolving to the seeded account.
func seedDiscoverableLoginAPI(t *testing.T) (*API, *fakeRepo, *fakePasskeyVerifier) {
	t.Helper()
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	repo.staff["player"] = &StaffUser{
		ID: "u1", Username: "player", Email: "Player@Example.NET",
		Role: "user", EmailVerified: true,
	}
	repo.passkeyCreds["row1"] = PasskeyCredential{
		ID: "row1", UserID: "u1", CredentialID: "cred-1", PublicKey: "k", UserVerified: true, CreatedAt: frozenNow,
	}
	v := &fakePasskeyVerifier{
		options:                json.RawMessage(`{"publicKey":{"challenge":"ZGlzYw"}}`),
		assertion:              VerifiedAssertion{CredentialID: "cred-1", UserVerified: true},
		discoverableUserHandle: []byte("u1"),
	}
	api := newTestAPI(repo, newFakeCluster())
	api.Passkey = v
	return api, repo, v
}

// beginDiscoverableLogin runs the from-zero begin and returns the stashed login_id, so the
// counter/clone tests below need not re-inline the begin ceremony each time.
func beginDiscoverableLogin(t *testing.T, eh http.Handler) string {
	t.Helper()
	w := do(eh, "POST", "/api/v1/auth/passkey/login/discoverable/begin", `{}`, jsonHeader)
	if w.Code != http.StatusOK {
		t.Fatalf("begin: code = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	loginID, _ := acctBody(t, w)["login_id"].(string)
	if loginID == "" {
		t.Fatalf("begin returned empty login_id: %s", w.Body.String())
	}
	return loginID
}
