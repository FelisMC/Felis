package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/authfactor"
)

func newFactorTestAPI(t *testing.T) (*API, *fakeRepo, *time.Time, string) {
	t.Helper()
	now := time.Date(2026, 12, 1, 12, 0, 15, 0, time.UTC)
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	repo.staff["owner"] = &StaffUser{
		ID:       "u-owner",
		Username: "owner",
		Role:     "owner",
	}
	repo.staff["alice"] = &StaffUser{
		ID:       "u-alice",
		Username: "alice",
		Role:     "admin",
		Email:    "alice@example.com",
	}
	tok := "owner-session-token"
	a := newTestAPI(repo, newFakeCluster())
	a.External = staticExternal{p: &Principal{UserID: "u-owner", Username: "owner", Role: "owner", ViaSession: true, ViaAdminAccess: true, ReauthAt: now}}
	a.FactorSecretKey = authfactor.DeriveKey([]byte("test-factor-key"))
	a.Now = func() time.Time { return now }
	return a, repo, &now, tok
}

func doWithCookie(h http.Handler, method, path, body, sessionTok string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if sessionTok != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionTok})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestTOTPEnrollLoginReplayAndLockout(t *testing.T) {
	a, _, now, ownerTok := newFactorTestAPI(t)
	h := a.ExternalHandler()

	// 1. Begin enrollment as Owner in setup state (no prior factors).
	w := doWithCookie(h, http.MethodPost, "/api/v1/account/totp/enroll/begin", "{}", ownerTok)
	if w.Code != http.StatusOK {
		t.Fatalf("enroll/begin = %d %s", w.Code, w.Body.String())
	}
	var beginResp struct {
		Secret     string `json:"secret"`
		OtpauthURI string `json:"otpauth_uri"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &beginResp); err != nil || beginResp.Secret == "" || !strings.HasPrefix(beginResp.OtpauthURI, "otpauth://totp/") {
		t.Fatalf("unexpected begin resp: %s", w.Body.String())
	}

	// 2. Finish enrollment with valid 6-digit code.
	code, err := authfactor.TOTPCode(beginResp.Secret, *now)
	if err != nil {
		t.Fatalf("TOTPCode: %v", err)
	}
	w = doWithCookie(h, http.MethodPost, "/api/v1/account/totp/enroll/finish", `{"code":"`+code+`"}`, ownerTok)
	if w.Code != http.StatusOK {
		t.Fatalf("enroll/finish = %d %s", w.Code, w.Body.String())
	}

	// 3. Replaying the exact same step on login must fail.
	w = doWithCookie(h, http.MethodPost, "/api/v1/auth/totp/login", `{"email":"owner","code":"`+code+`"}`, "")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("replayed totp login = %d, want 401", w.Code)
	}

	// 4. Advancing 30s allows login and mints a session cookie.
	*now = now.Add(30 * time.Second)
	nextCode, _ := authfactor.TOTPCode(beginResp.Secret, *now)
	w = doWithCookie(h, http.MethodPost, "/api/v1/auth/totp/login", `{"email":"owner","code":"`+nextCode+`"}`, "")
	if w.Code != http.StatusOK {
		t.Fatalf("totp login = %d %s", w.Code, w.Body.String())
	}
	if len(w.Result().Cookies()) == 0 {
		t.Fatal("totp login did not set session cookie")
	}

	// 5. Removing the last auth factor must be refused (409 last_auth_factor).
	w = doWithCookie(h, http.MethodDelete, "/api/v1/account/totp", "", ownerTok)
	if w.Code != http.StatusConflict {
		t.Fatalf("delete last totp = %d %s, want 409", w.Code, w.Body.String())
	}

	// 6. Five failed login attempts trigger 429 lockout.
	for i := 0; i < factorMaxFailures; i++ {
		w = doWithCookie(h, http.MethodPost, "/api/v1/auth/totp/login", `{"email":"owner","code":"999999"}`, "")
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i+1, w.Code)
		}
	}
	w = doWithCookie(h, http.MethodPost, "/api/v1/auth/totp/login", `{"email":"owner","code":"999999"}`, "")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt = %d, want 429", w.Code)
	}
}

func TestOwnerPasswordFallbackDefaultClosedAndWipe(t *testing.T) {
	a, repo, now, ownerTok := newFactorTestAPI(t)
	h := a.ExternalHandler()

	// 1. Default-closed: password login returns 403 password_login_disabled.
	w := doWithCookie(h, http.MethodPost, "/api/v1/auth/password/login", `{"email":"owner","password":"Tr0ub4dor&Horse#2026"}`, "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("default-closed password login = %d %s, want 403", w.Code, w.Body.String())
	}

	// 2. Enabling without acknowledge_risk or with weak password is rejected.
	w = doWithCookie(h, http.MethodPost, "/api/v1/account/password", `{"password":"Tr0ub4dor&Horse#2026","acknowledge_risk":false}`, ownerTok)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing acknowledge_risk = %d, want 400", w.Code)
	}
	w = doWithCookie(h, http.MethodPost, "/api/v1/account/password", `{"password":"short","acknowledge_risk":true}`, ownerTok)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("weak password = %d, want 400", w.Code)
	}

	// 3. Enabling with strong password succeeds and allows Owner login.
	w = doWithCookie(h, http.MethodPost, "/api/v1/account/password", `{"password":"Tr0ub4dor&Horse#2026","acknowledge_risk":true}`, ownerTok)
	if w.Code != http.StatusOK {
		t.Fatalf("enable password = %d %s", w.Code, w.Body.String())
	}
	w = doWithCookie(h, http.MethodPost, "/api/v1/auth/password/login", `{"email":"owner","password":"Tr0ub4dor&Horse#2026"}`, "")
	if w.Code != http.StatusOK {
		t.Fatalf("owner password login = %d %s", w.Code, w.Body.String())
	}

	// 4. Non-owner account can never sign in via password fallback.
	w = doWithCookie(h, http.MethodPost, "/api/v1/auth/password/login", `{"email":"alice","password":"Tr0ub4dor&Horse#2026"}`, "")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("non-owner password login = %d, want 401", w.Code)
	}

	// 5. Cannot disable password while it is the Owner's only factor.
	w = doWithCookie(h, http.MethodDelete, "/api/v1/account/password", "", ownerTok)
	if w.Code != http.StatusConflict {
		t.Fatalf("disable last factor = %d, want 409", w.Code)
	}

	// 6. After verifying email, disabling password wipes the hash and re-locks login to 403.
	repo.staff["owner"].EmailVerified = true
	a.External = staticExternal{p: &Principal{UserID: "u-owner", Username: "owner", Role: "owner", EmailVerified: true, ViaSession: true, ViaAdminAccess: true, ReauthAt: *now}}
	w = doWithCookie(h, http.MethodDelete, "/api/v1/account/password", "", ownerTok)
	if w.Code != http.StatusOK {
		t.Fatalf("disable password = %d %s", w.Code, w.Body.String())
	}
	if repo.ownerPasswords["u-owner"] != "" {
		t.Fatal("expected owner password hash to be wiped")
	}
	w = doWithCookie(h, http.MethodPost, "/api/v1/auth/password/login", `{"email":"owner","password":"Tr0ub4dor&Horse#2026"}`, "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("re-locked password login = %d, want 403", w.Code)
	}
}

func TestTOTPKnownDeviceIsolatesAnonymousLockout(t *testing.T) {
	a, _, now, ownerTok := newFactorTestAPI(t)
	h := a.ExternalHandler()

	// Enroll TOTP.
	w := doWithCookie(h, http.MethodPost, "/api/v1/account/totp/enroll/begin", "{}", ownerTok)
	if w.Code != http.StatusOK {
		t.Fatalf("enroll/begin = %d %s", w.Code, w.Body.String())
	}
	var beginResp struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &beginResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	code, _ := authfactor.TOTPCode(beginResp.Secret, *now)
	w = doWithCookie(h, http.MethodPost, "/api/v1/account/totp/enroll/finish", `{"code":"`+code+`"}`, ownerTok)
	if w.Code != http.StatusOK {
		t.Fatalf("enroll/finish = %d %s", w.Code, w.Body.String())
	}

	// Owner logs in and obtains __Host-felis_device cookie.
	*now = now.Add(30 * time.Second)
	loginCode, _ := authfactor.TOTPCode(beginResp.Secret, *now)
	w = doWithCookie(h, http.MethodPost, "/api/v1/auth/totp/login", `{"email":"owner","code":"`+loginCode+`"}`, "")
	if w.Code != http.StatusOK {
		t.Fatalf("initial totp login = %d %s", w.Code, w.Body.String())
	}
	var devCookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == deviceCookieName {
			devCookie = c
		}
	}
	if devCookie == nil {
		t.Fatal("expected __Host-felis_device cookie on successful login")
	}

	// Anonymous attacker exhausts the 5-attempt / 24h account-level anonymous quota.
	for i := 0; i < factorAnonMaxAttempts; i++ {
		w = doWithCookie(h, http.MethodPost, "/api/v1/auth/totp/login", `{"email":"owner","code":"999999"}`, "")
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("anon attempt %d = %d, want 401", i+1, w.Code)
		}
	}
	w = doWithCookie(h, http.MethodPost, "/api/v1/auth/totp/login", `{"email":"owner","code":"999999"}`, "")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("6th anon attempt = %d, want 429", w.Code)
	}

	// Owner on known device is unaffected by anonymous lockout and logs in cleanly.
	*now = now.Add(30 * time.Second)
	ownerCode2, _ := authfactor.TOTPCode(beginResp.Secret, *now)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/totp/login", strings.NewReader(`{"email":"owner","code":"`+ownerCode2+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(devCookie)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("known-device login during anon lockout = %d %s, want 200", w.Code, w.Body.String())
	}

	// Owner's known-device login must NOT clear the anonymous lockout bucket.
	w = doWithCookie(h, http.MethodPost, "/api/v1/auth/totp/login", `{"email":"owner","code":"999999"}`, "")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("anon attempt after known-device login = %d, want 429", w.Code)
	}
}

func TestSignInQuotaAnswersAlikeWhetherOrNotTheAccountExists(t *testing.T) {
	a, _, now, ownerTok := newFactorTestAPI(t)
	h := a.ExternalHandler()
	w := doWithCookie(h, http.MethodPost, "/api/v1/account/password", `{"password":"Tr0ub4dor&Horse#2026","acknowledge_risk":true}`, ownerTok)
	if w.Code != http.StatusOK {
		t.Fatalf("enable password = %d %s", w.Code, w.Body.String())
	}
	w = doWithCookie(h, http.MethodPost, "/api/v1/account/totp/enroll/begin", "{}", ownerTok)
	var begin struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &begin); err != nil || begin.Secret == "" {
		t.Fatalf("enroll/begin = %d %s", w.Code, w.Body.String())
	}
	code, _ := authfactor.TOTPCode(begin.Secret, *now)
	if w = doWithCookie(h, http.MethodPost, "/api/v1/account/totp/enroll/finish", `{"code":"`+code+`"}`, ownerTok); w.Code != http.StatusOK {
		t.Fatalf("enroll/finish = %d %s", w.Code, w.Body.String())
	}

	cases := []struct{ name, path, body string }{
		{"owner with an authenticator", "/api/v1/auth/totp/login", `{"email":"owner","code":"999999"}`},
		{"account without an authenticator", "/api/v1/auth/totp/login", `{"email":"alice","code":"999999"}`},
		{"unknown account by code", "/api/v1/auth/totp/login", `{"email":"ghost","code":"999999"}`},
		{"owner with a password", "/api/v1/auth/password/login", `{"email":"owner","password":"wrong-password-1"}`},
		{"account that is not the owner", "/api/v1/auth/password/login", `{"email":"alice","password":"wrong-password-1"}`},
		{"unknown account by password", "/api/v1/auth/password/login", `{"email":"ghost","password":"wrong-password-1"}`},
	}
	for ci, tc := range cases {
		var got []int
		for i := 0; i <= factorAnonMaxAttempts; i++ {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = fmt.Sprintf("198.51.%d.%d:4321", ci, i+1)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			got = append(got, rec.Code)
		}
		want := []int{401, 401, 401, 401, 401, 429}
		if !slices.Equal(got, want) {
			t.Errorf("%s: statuses from fresh sources = %v, want %v", tc.name, got, want)
		}
	}
}

func TestTOTPLegacyKeyMigrationAndEnrollRefusal(t *testing.T) {
	a, repo, now, ownerTok := newFactorTestAPI(t)
	legacyKey := authfactor.DeriveKey([]byte("legacy-ops-token-material-0123456789"))
	primaryKey := authfactor.DeriveKey([]byte("dedicated-factor-key-0123456789abcdef"))

	// 1. Without dedicated FactorSecretKey, TOTP enrollment must be refused (503).
	a.FactorSecretKey = nil
	a.LegacyFactorKeys = [][]byte{legacyKey}
	h := a.ExternalHandler()
	w := doWithCookie(h, http.MethodPost, "/api/v1/account/totp/enroll/begin", "{}", ownerTok)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("enroll without dedicated key = %d %s, want 503", w.Code, w.Body.String())
	}

	// 2. Seed an existing TOTP record encrypted under the legacy ops key.
	secret, err := authfactor.GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret: %v", err)
	}
	legacyEnc, err := authfactor.EncryptSecret(legacyKey, "u-owner", secret)
	if err != nil {
		t.Fatalf("EncryptSecret: %v", err)
	}
	confirmed := *now
	if repo.totps == nil {
		repo.totps = make(map[string]TOTPRecord)
	}
	repo.totps["u-owner"] = TOTPRecord{
		UserID:       "u-owner",
		SecretEnc:    legacyEnc,
		Pending:      false,
		LastUsedStep: -1,
		CreatedAt:    *now,
		ConfirmedAt:  &confirmed,
	}

	// 3. Provision dedicated key and run one-shot startup migration.
	a.FactorSecretKey = primaryKey
	migrated, err := a.MigrateLegacyTOTPSecrets(t.Context())
	if err != nil {
		t.Fatalf("MigrateLegacyTOTPSecrets: %v", err)
	}
	if migrated != 1 {
		t.Fatalf("migrated = %d, want 1", migrated)
	}

	// 4. After dropping legacy keys (simulating ops token rotation), TOTP login still succeeds.
	a.LegacyFactorKeys = nil
	code, _ := authfactor.TOTPCode(secret, *now)
	w = doWithCookie(h, http.MethodPost, "/api/v1/auth/totp/login", `{"email":"owner","code":"`+code+`"}`, "")
	if w.Code != http.StatusOK {
		t.Fatalf("totp login after migration and legacy key removal = %d %s, want 200", w.Code, w.Body.String())
	}
}

func TestOwnerPasswordFallbackJSONAndPanelReauth(t *testing.T) {
	a, repo, now, ownerTok := newFactorTestAPI(t)
	h := a.ExternalHandler()

	// Enable password fallback as Owner on op host.
	w := doWithCookie(h, http.MethodPost, "/api/v1/account/password",
		`{"password":"Tr0ub4dor&Horse#2026","acknowledge_risk":true}`, ownerTok)
	if w.Code != http.StatusOK {
		t.Fatalf("enable password = %d %s", w.Code, w.Body.String())
	}
	raw := repo.settings[ownerPasswordFallbackSettingKey]
	if !json.Valid(raw) || !parseOwnerPasswordFallbackSetting(raw) {
		t.Fatalf("owner_password_fallback setting = %q, want valid JSON enabled", string(raw))
	}

	// Simulate password-only Owner on the panel domain (ViaAdminAccess=false) with an expired reauth window.
	a.External = staticExternal{p: &Principal{
		UserID: "u-owner", Username: "owner", Role: "owner",
		ViaSession: true, ViaAdminAccess: false, ReauthAt: now.Add(-time.Hour),
	}}
	w = doWithCookie(h, http.MethodGet, "/api/v1/account/reauth", "", ownerTok)
	if w.Code != http.StatusOK {
		t.Fatalf("reauth status = %d %s", w.Code, w.Body.String())
	}
	var st reauthState
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatalf("unmarshal reauth state: %v", err)
	}
	if !st.Needed || len(st.Factors) != 1 || st.Factors[0] != reauthFactorPassword {
		t.Fatalf("panel password-only owner reauth = %+v, want Needed:true Factors:[password]", st)
	}

	// Enrolling TOTP without reauth must be rejected on the panel domain.
	w = doWithCookie(h, http.MethodPost, "/api/v1/account/totp/enroll/begin", "{}", ownerTok)
	if w.Code != http.StatusForbidden || decodeErr(t, w) != "reauth_required" {
		t.Fatalf("totp enroll without reauth = %d %s, want 403 reauth_required", w.Code, w.Body.String())
	}

	// Non-owner remains forbidden on /account/reauth/password.
	a.External = staticExternal{p: &Principal{UserID: "u-alice", Username: "alice", Role: "admin", ViaSession: true, ViaAdminAccess: true}}
	w = doWithCookie(h, http.MethodPost, "/api/v1/account/reauth/password", `{"password":"Tr0ub4dor&Horse#2026"}`, ownerTok)
	if w.Code != http.StatusForbidden || decodeErr(t, w) != "forbidden" {
		t.Fatalf("non-owner reauth/password = %d %s, want 403 forbidden", w.Code, w.Body.String())
	}

	// Password-only Owner CAN confirm reauth via password on the panel domain.
	a.External = staticExternal{p: &Principal{
		UserID: "u-owner", Username: "owner", Role: "owner",
		ViaSession: true, ViaAdminAccess: false, ReauthAt: now.Add(-time.Hour),
	}}
	w = doWithCookie(h, http.MethodPost, "/api/v1/account/reauth/password", `{"password":"Tr0ub4dor&Horse#2026"}`, ownerTok)
	if w.Code != http.StatusOK {
		t.Fatalf("panel owner reauth/password = %d %s, want 200", w.Code, w.Body.String())
	}
}

func TestPasswordReauthDailyCap(t *testing.T) {
	a, _, now, ownerTok := newFactorTestAPI(t)
	h := a.ExternalHandler()
	if w := doWithCookie(h, http.MethodPost, "/api/v1/account/password",
		`{"password":"Tr0ub4dor&Horse#2026","acknowledge_risk":true}`, ownerTok); w.Code != http.StatusOK {
		t.Fatalf("enable password = %d %s", w.Code, w.Body.String())
	}
	a.External = staticExternal{p: &Principal{
		UserID: "u-owner", Username: "owner", Role: "owner",
		ViaSession: true, ViaAdminAccess: false, ReauthAt: now.Add(-time.Hour),
	}}
	reauth := func(password string) int {
		return doWithCookie(h, http.MethodPost, "/api/v1/account/reauth/password", `{"password":"`+password+`"}`, ownerTok).Code
	}

	for round := 0; round < 3; round++ {
		for i := 0; i < factorReauthMaxAttempts; i++ {
			if code := reauth("wrong-guess"); code != http.StatusUnauthorized {
				t.Fatalf("round %d guess %d = %d, want 401", round, i+1, code)
			}
		}
		*now = now.Add(factorReauthWindow + time.Minute)
	}
	if code := reauth("Tr0ub4dor&Horse#2026"); code != http.StatusTooManyRequests {
		t.Fatalf("16th reauth in a day = %d, want 429", code)
	}
	*now = now.Add(24 * time.Hour)
	if code := reauth("Tr0ub4dor&Horse#2026"); code != http.StatusOK {
		t.Fatalf("reauth the next day = %d, want 200", code)
	}
}

func TestTrustedDeviceRevocationAndAccountWideTOTPCap(t *testing.T) {
	a, repo, now, ownerTok := newFactorTestAPI(t)
	mailer := &noticeMailer{}
	a.Mailer = mailer
	repo.staff["owner"].Email = "owner@example.net"
	repo.staff["owner"].EmailVerified = true
	repo.sessions[hashCookie(ownerTok)] = &fakeSession{userID: "u-owner", lastSeen: *now, expiresAt: now.Add(time.Hour), reauthAt: *now}
	h := a.ExternalHandler()

	// Enroll TOTP.
	w := doWithCookie(h, http.MethodPost, "/api/v1/account/totp/enroll/begin", "{}", ownerTok)
	if w.Code != http.StatusOK {
		t.Fatalf("enroll/begin = %d %s", w.Code, w.Body.String())
	}
	var beginResp struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &beginResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	code, _ := authfactor.TOTPCode(beginResp.Secret, *now)
	if w := doWithCookie(h, http.MethodPost, "/api/v1/account/totp/enroll/finish", `{"code":"`+code+`"}`, ownerTok); w.Code != http.StatusOK {
		t.Fatalf("enroll/finish = %d %s", w.Code, w.Body.String())
	}

	// Mint 4 valid trusted device cookies via separate logins.
	var devCookies []*http.Cookie
	for i := 0; i < 4; i++ {
		*now = now.Add(30 * time.Second)
		c, _ := authfactor.TOTPCode(beginResp.Secret, *now)
		w = doWithCookie(h, http.MethodPost, "/api/v1/auth/totp/login", `{"email":"owner","code":"`+c+`"}`, "")
		if w.Code != http.StatusOK {
			t.Fatalf("login %d = %d %s", i, w.Code, w.Body.String())
		}
		var dev *http.Cookie
		for _, ck := range w.Result().Cookies() {
			if ck.Name == deviceCookieName {
				dev = ck
			}
		}
		if dev == nil {
			t.Fatalf("login %d missing device cookie", i)
		}
		devCookies = append(devCookies, dev)
	}

	// Across 3 devices, 5 wrong guesses each (= 15 total) succeed up to the account cap; 4th device hits 429 on 16th attempt!
	sendTOTPWithDev := func(dev *http.Cookie, c string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/totp/login", strings.NewReader(`{"email":"owner","code":"`+c+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(dev)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for d := 0; d < 3; d++ {
		for aIdx := 0; aIdx < factorDeviceMaxAttempts; aIdx++ {
			if w := sendTOTPWithDev(devCookies[d], "999999"); w.Code != http.StatusUnauthorized {
				t.Fatalf("dev %d attempt %d = %d, want 401", d, aIdx+1, w.Code)
			}
		}
	}
	if w := sendTOTPWithDev(devCookies[3], "999999"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("16th cross-device attempt = %d, want 429", w.Code)
	}
	a.WaitAsyncMail()
	if mailer.noticeCount() != 1 {
		t.Fatalf("lockout notice count = %d, want 1", mailer.noticeCount())
	}
	// Repeating lockout inside cooldown must NOT spam notices.
	_ = sendTOTPWithDev(devCookies[3], "999999")
	a.WaitAsyncMail()
	if mailer.noticeCount() != 1 {
		t.Fatalf("lockout notice count after repeat = %d, want 1", mailer.noticeCount())
	}

	// Revoking sessions also revokes all trusted devices for that user.
	if err := repo.RevokeAllUserSessions(t.Context(), "u-owner"); err != nil {
		t.Fatalf("RevokeAllUserSessions: %v", err)
	}
	active, err := repo.IsTrustedDeviceActive(t.Context(), "u-owner", strings.Split(devCookies[0].Value, ".")[2], *now)
	if err != nil || active {
		t.Fatalf("device remained active after RevokeAllUserSessions: active=%v err=%v", active, err)
	}
}
