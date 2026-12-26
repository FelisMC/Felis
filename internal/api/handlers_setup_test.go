package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"felis.lolicon.best/internal/authfactor"
)

// errCode returns the error.code of a JSON error body, or "" for any other body.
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

	repo.collaborators["survival"]["u-helper"] = "operator"
	if got := redeem(token); got != http.StatusOK {
		t.Fatalf("redeem of the refused link after being admitted again = %d, want 200", got)
	}
	w = do(h, "POST", "/api/v1/auth/setup/redeem", `{"token":"`+token+`"}`, jsonHeader)
	if w.Code != http.StatusBadRequest || decodeErr(t, w) != "setup_token_invalid" {
		t.Fatalf("second redeem of a used link = %d (%s), want 400 setup_token_invalid", w.Code, w.Body.String())
	}
}

func TestSignInLinkLiftsTheLockoutOnTheNetworkThatRedeemsIt(t *testing.T) {
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	repo.staff["helper"] = &StaffUser{ID: "u-helper", Username: "helper", Role: "user"}
	a := newTestAPI(repo, newFakeCluster())
	secret := authfactor.GenerateTOTPSecret()
	enc, err := authfactor.EncryptSecret(a.FactorSecretKey, "u-helper", secret)
	if err != nil {
		t.Fatal(err)
	}
	repo.totps = map[string]TOTPRecord{"u-helper": {UserID: "u-helper", SecretEnc: enc, LastUsedStep: -1}}
	good, err := authfactor.TOTPCode(secret, a.now())
	if err != nil {
		t.Fatal(err)
	}
	wrong := []byte(good)
	wrong[0] = '0' + (wrong[0]-'0'+1)%10
	h := a.ExternalHandler()
	login := func(code string) *httptest.ResponseRecorder {
		return do(h, "POST", "/api/v1/auth/totp/login", `{"email":"helper","code":"`+code+`"}`, jsonHeader)
	}

	for range factorMaxFailures {
		login(string(wrong))
	}
	if w := login(good); w.Code != http.StatusTooManyRequests {
		t.Fatalf("login after %d wrong codes = %d (%s), want 429", factorMaxFailures, w.Code, w.Body.String())
	}

	const token = "link-for-helper"
	sum := sha256.Sum256([]byte(token))
	if err := repo.CreateSetupToken(t.Context(), hex.EncodeToString(sum[:]), "u-helper", a.now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "POST", "/api/v1/auth/setup/redeem", `{"token":"`+token+`"}`, jsonHeader); w.Code != http.StatusOK {
		t.Fatalf("redeem = %d (%s), want 200", w.Code, w.Body.String())
	}
	if w := login(good); w.Code != http.StatusOK {
		t.Fatalf("login in a new browser on the same network after the link = %d (%s), want 200", w.Code, w.Body.String())
	}
}

func TestOwnerLinkOpenedByHostNameWithoutADomainIsRefusedAndStaysUsable(t *testing.T) {
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	repo.staff["root"] = &StaffUser{ID: "u-root", Username: "root", Role: "owner"}
	a := newTestAPI(repo, newFakeCluster())
	a.RootDomain = ""
	h := a.ExternalHandler()
	const token = "link-for-owner"
	sum := sha256.Sum256([]byte(token))
	if err := repo.CreateSetupToken(t.Context(), hex.EncodeToString(sum[:]), "u-root", a.now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	redeemAt := func(host string) *httptest.ResponseRecorder {
		return do(h, "POST", "https://"+host+"/api/v1/auth/setup/redeem", `{"token":"`+token+`"}`, jsonHeader)
	}

	w := redeemAt("felis.lan:30443")
	if w.Code != http.StatusForbidden || decodeErr(t, w) != "setup_needs_ip_address" {
		t.Fatalf("redeem by host name = %d (%s), want 403 setup_needs_ip_address", w.Code, w.Body.String())
	}
	if len(repo.sessions) != 0 {
		t.Fatalf("a refused link opened %d sessions", len(repo.sessions))
	}
	if w := redeemAt("192.0.2.10:30443"); w.Code != http.StatusOK {
		t.Fatalf("redeem of the same link by IP address = %d (%s), want 200", w.Code, w.Body.String())
	}
}
