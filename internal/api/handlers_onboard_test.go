package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

const bindTestUUID = "11111111-1111-1111-1111-111111111111"

// seedBindAPI uses real SessionAuth so minted cookies can authenticate subsequent requests.
func seedBindAPI(t *testing.T) (*API, *fakeRepo) {
	t.Helper()
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	api := newTestAPI(repo, newFakeCluster())
	api.External = SessionAuth{Repo: repo, RootDomain: testRoot, Now: api.now}
	return api, repo
}

// mintBindCode mirrors the internal mint (handleCreateLinkCode).
func mintBindCode(t *testing.T, api *API, repo *fakeRepo, code, uuid, authSource string) {
	t.Helper()
	if err := repo.CreateLinkCode(t.Context(), code, uuid, authSource, api.now().Add(LinkCodeTTL)); err != nil {
		t.Fatalf("mint bind code: %v", err)
	}
}

func TestTeamModeBindCodeLinksWithoutOpeningThePanel(t *testing.T) {
	for _, tc := range []struct {
		name         string
		linkRequired bool
		wantStatus   int
	}{
		{"players must link", true, http.StatusOK},
		{"players join without linking", false, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, repo := seedBindAPI(t)
			api.DefaultMode = ModeTeam
			policy := defaultEntryPolicy(false, false, true)
			policy.RequireAccountLink = tc.linkRequired
			raw, err := json.Marshal(policy)
			if err != nil {
				t.Fatal(err)
			}
			repo.settings[entryPolicyKey] = raw
			mintBindCode(t, api, repo, "DEMO2345", bindTestUUID, authSourceMojang)

			w := do(api.ExternalHandler(), "POST", "/api/v1/auth/bind", `{"code":"DEMO2345"}`, jsonHeader)
			if w.Code != tc.wantStatus {
				t.Fatalf("bind = %d (%s), want %d", w.Code, w.Body.String(), tc.wantStatus)
			}
			if _, linked := repo.links[bindTestUUID]; linked != tc.linkRequired {
				t.Fatalf("player linked = %v, want %v", linked, tc.linkRequired)
			}
			for _, c := range w.Result().Cookies() {
				if c.Name == sessionCookieName && c.Value != "" {
					t.Fatal("a player without server access was signed in to the panel in team mode")
				}
			}
		})
	}
}

func TestLinkModCodeOpensNoExistingAccount(t *testing.T) {
	api, repo := seedBindAPI(t)
	api.Internal = callerTokensForTest()
	repo.seedUser(UserView{ID: "u-player", Username: "player", Role: "user"})
	if err := repo.LinkAccount(t.Context(), "u-player", bindTestUUID, authSourceMojang); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		token      string
		wantStatus int
	}{
		{"tok-mod", http.StatusForbidden},
		{"tok-velocity", http.StatusOK},
	} {
		minted := do(api.InternalHandler(), "POST", "/api/v1/internal/account/link/code", `{"mc_uuid":"`+bindTestUUID+`"}`, bearer(tc.token))
		if minted.Code != http.StatusCreated {
			t.Fatalf("code for %s = %d %s, want 201", tc.token, minted.Code, minted.Body)
		}
		code, _ := acctBody(t, minted)["code"].(string)
		if w := do(api.ExternalHandler(), "POST", "/api/v1/auth/bind", `{"code":"`+code+`"}`, jsonHeader); w.Code != tc.wantStatus {
			t.Fatalf("sign-in with the code of %s = %d %s, want %d", tc.token, w.Code, w.Body, tc.wantStatus)
		}
	}
}

func sessionCookieValue(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookieName && c.Value != "" {
			return c.Value
		}
	}
	t.Fatalf("no %s cookie set (%s)", sessionCookieName, w.Body.String())
	return ""
}
