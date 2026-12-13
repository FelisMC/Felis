package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// uvCases covers missing enrollment verification, missing assertion verification and credentials not held by the account.
var uvCases = []struct {
	name       string
	storedUV   bool
	assertUV   bool
	assertCred string
}{
	{"credential bound without UV", false, true, ""},
	{"assertion without UV", true, false, ""},
	{"credential not bound to the account", true, true, "cred-elsewhere"},
}

func TestPasskeyLoginRefusesUnverifiedUser(t *testing.T) {
	for _, tc := range uvCases {
		t.Run(tc.name, func(t *testing.T) {
			api, repo, v := seedLoginPasskeyAPI(t)
			row := repo.passkeyCreds["row1"]
			row.UserVerified = tc.storedUV
			repo.passkeyCreds["row1"] = row
			v.assertion = VerifiedAssertion{CredentialID: "cred-1", UserVerified: tc.assertUV, SignCount: 3}
			if tc.assertCred != "" {
				v.assertion.CredentialID = tc.assertCred
			}
			plantLoginChallenge(repo, "live", frozenNow.Add(passkeyChallengeTTL))

			w := do(api.ExternalHandler(), "POST", "/api/v1/auth/passkey/login/finish", finishBody("player@example.net", "YXNzZXJ0"), jsonHeader)
			assertUVRefused(t, w, repo, "player")
		})
	}
}

func TestPasskeyDiscoverableLoginRefusesUnverifiedUser(t *testing.T) {
	for _, tc := range uvCases {
		t.Run(tc.name, func(t *testing.T) {
			api, repo, v := seedDiscoverableLoginAPI(t)
			row := repo.passkeyCreds["row1"]
			row.UserVerified = tc.storedUV
			repo.passkeyCreds["row1"] = row
			v.assertion = VerifiedAssertion{CredentialID: "cred-1", UserVerified: tc.assertUV, SignCount: 3}
			if tc.assertCred != "" {
				v.assertion.CredentialID = tc.assertCred
			}
			eh := api.ExternalHandler()

			loginID := beginDiscoverableLogin(t, eh)
			w := do(eh, "POST", "/api/v1/auth/passkey/login/discoverable/finish",
				`{"login_id":"`+loginID+`","assertion":{"id":"cred-1","type":"public-key"}}`, jsonHeader)
			assertUVRefused(t, w, repo, "player")
		})
	}
}

func assertUVRefused(t *testing.T, rec *httptest.ResponseRecorder, repo *fakeRepo, actor string) {
	t.Helper()
	if rec.Code != http.StatusBadRequest || decodeErr(t, rec) != "passkey_login_invalid" {
		t.Fatalf("finish = %d (%s), want 400 passkey_login_invalid", rec.Code, rec.Body.String())
	}
	if len(repo.sessions) != 0 || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("refusal minted a session: sessions=%d cookies=%v", len(repo.sessions), rec.Result().Cookies())
	}
	if got := repo.passkeyCreds["row1"]; got.SignCount != 0 || got.LastUsedAt != nil {
		t.Errorf("refusal advanced the credential: SignCount=%d LastUsedAt=%v", got.SignCount, got.LastUsedAt)
	}
	if n := len(repo.audits); n != 1 || repo.audits[0].Action != "auth.passkey_uv_rejected" || repo.audits[0].Actor != actor {
		t.Fatalf("want exactly 1 auth.passkey_uv_rejected audit by %s, got %+v", actor, repo.audits)
	}
}
