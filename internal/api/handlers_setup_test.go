package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// errCode returns the error.code of a JSON error body, or "" if body is not one (a
// non-failing decodeErr for cases where the response may be a success).
func errCode(body []byte) string {
	var raw map[string]map[string]string
	if json.Unmarshal(body, &raw) != nil {
		return ""
	}
	return raw["error"]["code"]
}

func TestTeamModeSignInLinkOnlyForAccountsItAdmits(t *testing.T) {
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	repo.staff["plain"] = &StaffUser{ID: "u-plain", Username: "plain", Role: "user"}
	repo.staff["helper"] = &StaffUser{ID: "u-helper", Username: "helper", Role: "user"}
	repo.byName["survival"] = &ServerRecord{Name: "survival", Subdomain: "survival"}
	repo.collaborators["survival"] = map[string]string{"u-helper": "operator"}
	a := newTestAPI(repo, newFakeCluster())
	a.DefaultMode = ModeTeam
	a.External = staticExternal{p: &Principal{UserID: "own", Role: "owner", ViaAdminAccess: true, ViaSession: true, EmailVerified: true}}
	h := a.ExternalHandler()

	w := do(h, "POST", "/api/v1/users/u-plain/setup-link", "", nil)
	if w.Code != http.StatusConflict || decodeErr(t, w) != "team_mode_not_admitted" {
		t.Fatalf("link for a non-collaborator = %d (%s), want 409 team_mode_not_admitted", w.Code, w.Body.String())
	}
	if len(repo.setupTokens) != 0 {
		t.Fatalf("a refused link was still stored: %v", repo.setupTokens)
	}

	mint := func() string {
		t.Helper()
		w := do(h, "POST", "/api/v1/users/u-helper/setup-link", "", nil)
		var out struct{ Token string }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Token == "" {
			t.Fatalf("link for a collaborator = %d (%s), want 200 with a token", w.Code, w.Body.String())
		}
		return out.Token
	}
	redeem := func(token string) int {
		t.Helper()
		w := do(h, "POST", "/api/v1/auth/setup/redeem", `{"token":"`+token+`"}`, jsonHeader)
		if w.Code == http.StatusOK {
			sessionCookieValue(t, w)
			return w.Code
		}
		for _, c := range w.Result().Cookies() {
			if c.Name == sessionCookieName && c.Value != "" {
				t.Fatalf("refused redeem still set a session cookie (%s)", w.Body.String())
			}
		}
		if code := decodeErr(t, w); code != "team_mode_staff_only" {
			t.Fatalf("refused redeem code = %q (%s), want team_mode_staff_only", code, w.Body.String())
		}
		return w.Code
	}

	if got := redeem(mint()); got != http.StatusOK {
		t.Fatalf("collaborator redeem = %d, want 200", got)
	}

	token := mint()
	delete(repo.collaborators["survival"], "u-helper")
	if got := redeem(token); got != http.StatusForbidden {
		t.Fatalf("redeem after losing every collaboration = %d, want 403", got)
	}
	live := 0
	for _, s := range repo.sessions {
		if s.userID == "u-helper" && !s.revoked {
			live++
		}
	}
	if live != 1 {
		t.Fatalf("u-helper has %d live sessions, want only the one from the admitted redeem", live)
	}
}
