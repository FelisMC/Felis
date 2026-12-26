package api

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

func generateTestRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return priv
}

func encodeTestJWK(kid string, pub *rsa.PublicKey) accessJWK {
	eVal := pub.E
	var eBuf []byte
	for v := eVal; v > 0; v >>= 8 {
		eBuf = append([]byte{byte(v & 0xff)}, eBuf...)
	}
	return accessJWK{
		Kty: "RSA",
		Alg: "RS256",
		Use: "sig",
		Kid: kid,
		N:   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(eBuf),
	}
}

func signTestAccessJWT(t *testing.T, priv *rsa.PrivateKey, alg, kid string, claims any) string {
	t.Helper()
	hdrRaw, err := json.Marshal(map[string]string{"alg": alg, "kid": kid, "typ": "JWT"})
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	claimRaw, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrRaw) + "." + base64.RawURLEncoding.EncodeToString(claimRaw)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("SignPKCS1v15: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestCloudflareAccessVerifier(t *testing.T) {
	key1 := generateTestRSAKey(t)
	key2 := generateTestRSAKey(t)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	var fetches atomic.Int32
	var activeKeys atomic.Pointer[accessJWKSet]
	activeKeys.Store(&accessJWKSet{Keys: []accessJWK{encodeTestJWK("kid-1", &key1.PublicKey)}})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(activeKeys.Load())
	}))
	defer srv.Close()

	verifier := NewCloudflareAccessVerifier("myteam.cloudflareaccess.com", "aud-admin")
	verifier.CertsURL = srv.URL
	verifier.Now = func() time.Time { return now }

	validArrayTok := signTestAccessJWT(t, key1, "RS256", "kid-1", map[string]any{
		"iss": "https://myteam.cloudflareaccess.com",
		"aud": []string{"other", "aud-admin"},
		"exp": now.Add(5 * time.Minute).Unix(),
		"nbf": now.Add(-1 * time.Minute).Unix(),
		"iat": now.Unix(),
	})
	if err := verifier.Verify(context.Background(), validArrayTok); err != nil {
		t.Fatalf("valid array aud token failed: %v", err)
	}

	validStringTok := signTestAccessJWT(t, key1, "RS256", "kid-1", map[string]any{
		"iss": "https://myteam.cloudflareaccess.com/",
		"aud": "aud-admin",
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	if err := verifier.Verify(context.Background(), validStringTok); err != nil {
		t.Fatalf("valid string aud token failed (cache hit): %v", err)
	}
	if fetches.Load() != 1 {
		t.Fatalf("JWKS fetches = %d, want 1 (cached)", fetches.Load())
	}

	// Unknown kid during cooldown does not re-fetch until cooldown passes.
	activeKeys.Store(&accessJWKSet{Keys: []accessJWK{encodeTestJWK("kid-2", &key2.PublicKey)}})
	rotatedTok := signTestAccessJWT(t, key2, "RS256", "kid-2", map[string]any{
		"iss": "https://myteam.cloudflareaccess.com",
		"aud": []string{"aud-admin"},
		"exp": now.Add(5 * time.Minute).Unix(),
	})
	if err := verifier.Verify(context.Background(), rotatedTok); err == nil {
		t.Fatal("unknown kid succeeded inside refresh cooldown")
	}
	if fetches.Load() != 1 {
		t.Fatalf("cooldown bypassed: fetches = %d", fetches.Load())
	}

	now = now.Add(accessJWKSRefreshCooldown + time.Second)
	if err := verifier.Verify(context.Background(), rotatedTok); err != nil {
		t.Fatalf("rotated kid after cooldown failed: %v", err)
	}
	if fetches.Load() != 2 {
		t.Fatalf("expected JWKS refresh after cooldown, fetches = %d", fetches.Load())
	}

	cases := []struct {
		name string
		tok  string
	}{
		{"none alg", signTestAccessJWT(t, key2, "none", "kid-2", map[string]any{"iss": "https://myteam.cloudflareaccess.com", "aud": "aud-admin", "exp": now.Add(time.Minute).Unix()})},
		{"HS256 alg", signTestAccessJWT(t, key2, "HS256", "kid-2", map[string]any{"iss": "https://myteam.cloudflareaccess.com", "aud": "aud-admin", "exp": now.Add(time.Minute).Unix()})},
		{"wrong iss", signTestAccessJWT(t, key2, "RS256", "kid-2", map[string]any{"iss": "https://evil.cloudflareaccess.com", "aud": "aud-admin", "exp": now.Add(time.Minute).Unix()})},
		{"wrong aud", signTestAccessJWT(t, key2, "RS256", "kid-2", map[string]any{"iss": "https://myteam.cloudflareaccess.com", "aud": []string{"wrong"}, "exp": now.Add(time.Minute).Unix()})},
		{"expired", signTestAccessJWT(t, key2, "RS256", "kid-2", map[string]any{"iss": "https://myteam.cloudflareaccess.com", "aud": "aud-admin", "exp": now.Add(-time.Minute).Unix()})},
		{"future nbf", signTestAccessJWT(t, key2, "RS256", "kid-2", map[string]any{"iss": "https://myteam.cloudflareaccess.com", "aud": "aud-admin", "exp": now.Add(time.Hour).Unix(), "nbf": now.Add(5 * time.Minute).Unix()})},
		{"tampered payload", rotatedTok[:len(rotatedTok)-4] + "AAAA"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := verifier.Verify(context.Background(), tc.tok); err == nil {
				t.Fatalf("%s unexpectedly verified", tc.name)
			}
		})
	}

	// JWKS unreachable after TTL expires must fail closed, even for a token that has not expired.
	longLivedTok := signTestAccessJWT(t, key2, "RS256", "kid-2", map[string]any{
		"iss": "https://myteam.cloudflareaccess.com",
		"aud": "aud-admin",
		"exp": now.Add(2 * accessJWKSCacheTTL).Unix(),
	})
	srv.Close()
	if err := verifier.Verify(context.Background(), longLivedTok); err != nil {
		t.Fatalf("cached key was refused before TTL expiry: %v", err)
	}
	now = now.Add(accessJWKSCacheTTL + time.Minute)
	if err := verifier.Verify(context.Background(), longLivedTok); err == nil {
		t.Fatal("verifier succeeded when JWKS was unreachable after TTL expiry")
	}
}

func TestCloudflaredPeerIsolationAndAdminEdgeGuard(t *testing.T) {
	a, _, _ := seedLoginEmailAPI(t)
	a.RootDomain = "example.com"
	a.PanelHostname = "console.example.com"
	a.AdminHostname = "op.console.example.com"
	a.ClientIPHeader = "CF-Connecting-IP"
	a.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("::1/128")}
	cfPod := netip.MustParseAddr("10.42.0.9")
	otherPod := netip.MustParseAddr("10.42.0.50")
	a.TrustedPeerCheck = func(addr netip.Addr) bool { return addr == cfPod }
	a.RequireTrustedProxyForAdmin = true

	key := generateTestRSAKey(t)
	now := time.Now().UTC()
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(accessJWKSet{Keys: []accessJWK{encodeTestJWK("k1", &key.PublicKey)}})
	}))
	defer jwks.Close()
	verifier := NewCloudflareAccessVerifier("team.cloudflareaccess.com", "aud-op")
	verifier.CertsURL = jwks.URL
	verifier.Now = func() time.Time { return now }
	a.AdminAccessVerifier = verifier

	// Random pod in 10.42.0.0/16 cannot spoof CF-Connecting-IP.
	spoofReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/options", nil)
	spoofReq.RemoteAddr = otherPod.String() + ":45678"
	spoofReq.Header.Set("CF-Connecting-IP", "203.0.113.77")
	if got := a.clientIP(spoofReq); got != otherPod {
		t.Fatalf("random pod spoofed clientIP = %s, want %s", got, otherPod)
	}

	// Only cloudflared pod IP is trusted for CF-Connecting-IP.
	cfReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/options", nil)
	cfReq.RemoteAddr = cfPod.String() + ":45678"
	cfReq.Header.Set("CF-Connecting-IP", "203.0.113.77")
	if got := a.clientIP(cfReq).String(); got != "203.0.113.77" {
		t.Fatalf("cloudflared clientIP = %s, want 203.0.113.77", got)
	}

	validJWT := signTestAccessJWT(t, key, "RS256", "k1", map[string]any{
		"iss": "https://team.cloudflareaccess.com",
		"aud": []string{"aud-op"},
		"exp": now.Add(10 * time.Minute).Unix(),
	})

	eh := a.WrapAdminEdgeGuard(a.ExternalHandler())
	call := func(host, remote string, headers map[string]string) int {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/options", nil)
		r.Host = host
		r.RemoteAddr = remote
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		eh.ServeHTTP(w, r)
		return w.Code
	}

	if code := call("op.console.example.com", otherPod.String()+":1234", map[string]string{"Cf-Access-Jwt-Assertion": validJWT}); code != http.StatusForbidden {
		t.Fatalf("untrusted pod targeting AdminHostname = %d, want 403", code)
	}
	if code := call("op.console.example.com", cfPod.String()+":1234", nil); code != http.StatusForbidden {
		t.Fatalf("AdminHostname without Access JWT = %d, want 403", code)
	}
	if code := call("op.console.example.com", cfPod.String()+":1234", map[string]string{"Cf-Access-Jwt-Assertion": validJWT}); code == http.StatusForbidden {
		t.Fatalf("AdminHostname with valid cloudflared + JWT rejected with 403")
	}
	// Player hostname allows request through cloudflared without Access JWT.
	if code := call("console.example.com", cfPod.String()+":1234", nil); code == http.StatusForbidden {
		t.Fatalf("PanelHostname through cloudflared unexpectedly rejected with 403")
	}

	// SessionAuth.AdminEdgeCheck suppresses ViaAdminAccess when edge checks fail.
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	repo.staff["admin"] = &StaffUser{ID: "a1", Username: "admin", Email: "admin@example.net", Role: "admin", EmailVerified: true}
	_ = repo.CreateSession(context.Background(), NewSession{
		TokenHash: hashCookie("tok-1"), UserID: "a1", CreatedAt: now, ExpiresAt: now.Add(time.Hour),
	})
	sa := SessionAuth{Repo: repo, RootDomain: "example.com", AdminHostname: "op.console.example.com", AdminEdgeCheck: a.AdminEdgeAllowed, Now: func() time.Time { return now }}
	authReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	authReq.Host = "op.console.example.com"
	authReq.RemoteAddr = otherPod.String() + ":1234"
	authReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "tok-1"})
	p, err := sa.Authenticate(authReq)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if p.ViaAdminAccess {
		t.Fatal("expected ViaAdminAccess=false when AdminEdgeCheck failed")
	}
	authReq.RemoteAddr = cfPod.String() + ":1234"
	authReq.Header.Set("Cf-Access-Jwt-Assertion", validJWT)
	p, err = sa.Authenticate(authReq)
	if err != nil {
		t.Fatalf("Authenticate via cloudflared: %v", err)
	}
	if !p.ViaAdminAccess {
		t.Fatal("expected ViaAdminAccess=true when AdminEdgeCheck passed")
	}
}
