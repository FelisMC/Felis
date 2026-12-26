package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"felis.lolicon.best/internal/authfactor"
)

func TestSignInLinkLiftsTheLockoutOfRememberedBrowsers(t *testing.T) {
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	repo.staff["helper"] = &StaffUser{ID: "u-helper", Username: "helper", Role: "user"}
	a := newTestAPI(repo, newFakeCluster())
	now := frozenNow
	a.Now = func() time.Time { return now }
	secret := authfactor.GenerateTOTPSecret()
	enc, err := authfactor.EncryptSecret(a.FactorSecretKey, "u-helper", secret)
	if err != nil {
		t.Fatal(err)
	}
	repo.totps = map[string]TOTPRecord{"u-helper": {UserID: "u-helper", SecretEnc: enc, LastUsedStep: -1}}
	session := NewSession{TokenHash: "helper-session", UserID: "u-helper", CreatedAt: now, ExpiresAt: now.Add(sessionTTL)}
	if err := repo.CreateSession(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	remembered := httptest.NewRecorder()
	a.setDeviceCookie(remembered, httptest.NewRequest("GET", "/", nil), "u-helper", session.TokenHash)
	cookies := remembered.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("remembering the browser set %d cookies, want 1", len(cookies))
	}
	headers := map[string]string{"Content-Type": "application/json", "Cookie": cookies[0].Name + "=" + cookies[0].Value}

	h := a.ExternalHandler()
	login := func(right bool) *httptest.ResponseRecorder {
		t.Helper()
		code, err := authfactor.TOTPCode(secret, now)
		if err != nil {
			t.Fatal(err)
		}
		if !right {
			code = string('0'+(code[0]-'0'+1)%10) + code[1:]
		}
		return do(h, "POST", "/api/v1/auth/totp/login", `{"email":"helper","code":"`+code+`"}`, headers)
	}
	for range factorDeviceAccountMaxAttempts / factorDeviceMaxAttempts {
		now = now.Add(factorDeviceWindow + time.Second)
		for range factorDeviceMaxAttempts {
			login(false)
		}
	}
	if w := login(true); w.Code != http.StatusTooManyRequests {
		t.Fatalf("login after %d wrong codes = %d (%s), want 429", factorDeviceAccountMaxAttempts, w.Code, w.Body.String())
	}

	const token = "link-for-helper"
	sum := sha256.Sum256([]byte(token))
	if err := repo.CreateSetupToken(t.Context(), hex.EncodeToString(sum[:]), "u-helper", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "POST", "/api/v1/auth/setup/redeem", `{"token":"`+token+`"}`, jsonHeader); w.Code != http.StatusOK {
		t.Fatalf("redeem in another browser = %d (%s), want 200", w.Code, w.Body.String())
	}
	if w := login(true); w.Code != http.StatusOK {
		t.Fatalf("login in the remembered browser after the link = %d (%s), want 200", w.Code, w.Body.String())
	}
}
