package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

var testTrustedProxies = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}

func TestClientIPTrustsOnlyTheNamedHeader(t *testing.T) {
	req := func(remote string, h map[string]string) *http.Request {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = remote
		for k, v := range h {
			r.Header.Set(k, v)
		}
		return r
	}
	multiXFF := func(remote string, lines ...string) *http.Request {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = remote
		for _, line := range lines {
			r.Header.Add("X-Forwarded-For", line)
		}
		return r
	}
	for _, tc := range []struct {
		name    string
		header  string
		trusted []netip.Prefix
		r       *http.Request
		want    string
	}{
		{"no header configured ignores CF-Connecting-IP", "", nil, req("127.0.0.1:5000", map[string]string{"CF-Connecting-IP": "203.0.113.9"}), "127.0.0.1"},
		{"cloudflare header from loopback", "CF-Connecting-IP", nil, req("127.0.0.1:5000", map[string]string{"CF-Connecting-IP": "203.0.113.9"}), "203.0.113.9"},
		{"cloudflare header absent falls back to peer", "CF-Connecting-IP", nil, req("127.0.0.1:5000", nil), "127.0.0.1"},
		{"garbage header falls back to peer", "CF-Connecting-IP", nil, req("127.0.0.1:5000", map[string]string{"CF-Connecting-IP": "not-an-ip"}), "127.0.0.1"},
		{"X-Forwarded-For takes the proxy-appended rightmost hop", "X-Forwarded-For", nil, req("127.0.0.1:5000", map[string]string{"X-Forwarded-For": "1.1.1.1, 198.51.100.7"}), "198.51.100.7"},
		{"multiple X-Forwarded-For header lines take the last line", "X-Forwarded-For", nil, multiXFF("127.0.0.1:5000", "1.1.1.1", "198.51.100.7, 203.0.113.44"), "203.0.113.44"},
		{"untrusted public peer cannot spoof X-Forwarded-For", "X-Forwarded-For", nil, req("198.51.100.10:5000", map[string]string{"X-Forwarded-For": "203.0.113.9"}), "198.51.100.10"},
		{"untrusted private peer cannot spoof X-Forwarded-For when trusted_proxies is unset", "X-Forwarded-For", nil, req("10.42.0.1:5000", map[string]string{"X-Forwarded-For": "203.0.113.9"}), "10.42.0.1"},
		{"explicit trusted proxy list rejects unlisted private peer", "X-Forwarded-For", []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}, req("10.42.0.1:5000", map[string]string{"X-Forwarded-For": "203.0.113.9"}), "10.42.0.1"},
		{"explicit trusted proxy list admits listed peer", "X-Forwarded-For", []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}, req("127.0.0.1:5000", map[string]string{"X-Forwarded-For": "203.0.113.9"}), "203.0.113.9"},
		{"X-Forwarded-For skips a trusted CDN hop", "X-Forwarded-For", []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("192.0.2.0/24")}, req("127.0.0.1:5000", map[string]string{"X-Forwarded-For": "1.1.1.1, 198.51.100.7, 192.0.2.40"}), "198.51.100.7"},
		{"v4-mapped v6 is unmapped", "CF-Connecting-IP", nil, req("127.0.0.1:5000", map[string]string{"CF-Connecting-IP": "::ffff:203.0.113.9"}), "203.0.113.9"},
		{"zoned header address falls back to peer", "CF-Connecting-IP", nil, req("127.0.0.1:5000", map[string]string{"CF-Connecting-IP": "2001:db8::1%a"}), "127.0.0.1"},
		{"zoned X-Forwarded-For hop falls back to peer", "X-Forwarded-For", nil, req("127.0.0.1:5000", map[string]string{"X-Forwarded-For": "2001:db8::1%a"}), "127.0.0.1"},
		{"zoned peer address drops its zone", "", nil, req("[fe80::1%eth0]:5000", nil), "fe80::1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &API{ClientIPHeader: tc.header, TrustedProxies: tc.trusted}
			if got := a.clientIP(tc.r).String(); got != tc.want {
				t.Fatalf("clientIP = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestUntrustedPeerCannotBypassAuthRateLimitWithXFF(t *testing.T) {
	api, _, _ := seedLoginEmailAPI(t)
	api.AuthDoorLimit = RateLimit{Burst: 2, PerMinute: 2}
	api.ClientIPHeader = "X-Forwarded-For"
	eh := api.ExternalHandler()

	for i, spoof := range []string{"203.0.113.1", "203.0.113.2"} {
		w := do(eh, "POST", "/api/v1/auth/email/verify", `{"email":"x@example.net","code":"000000"}`,
			map[string]string{"Content-Type": "application/json", "X-Forwarded-For": spoof})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("call %d = %d (%s), want 400", i+1, w.Code, w.Body.String())
		}
	}
	w := do(eh, "POST", "/api/v1/auth/email/verify", `{"email":"x@example.net","code":"000000"}`,
		map[string]string{"Content-Type": "application/json", "X-Forwarded-For": "203.0.113.3"})
	if c := decodeErr(t, w); w.Code != http.StatusTooManyRequests || c != "rate_limited" {
		t.Fatalf("3rd call with rotated XFF from untrusted peer = %d %s, want 429 rate_limited", w.Code, c)
	}
}

func TestAuthDoorsThrottlePerClientAddress(t *testing.T) {
	api, _, _ := seedLoginEmailAPI(t)
	api.AuthDoorLimit = RateLimit{Burst: 3, PerMinute: 3}
	api.ClientIPHeader = "CF-Connecting-IP"
	api.TrustedProxies = testTrustedProxies
	eh := api.ExternalHandler()
	from := func(ip string) map[string]string {
		return map[string]string{"Content-Type": "application/json", "CF-Connecting-IP": ip}
	}
	for i := 0; i < 3; i++ {
		if w := do(eh, "POST", "/api/v1/auth/email/verify", `{"email":"x@example.net","code":"000000"}`, from("203.0.113.9")); w.Code != http.StatusBadRequest {
			t.Fatalf("call %d = %d (%s)", i+1, w.Code, w.Body.String())
		}
	}
	w := do(eh, "POST", "/api/v1/auth/email/verify", `{"email":"x@example.net","code":"000000"}`, from("203.0.113.9"))
	if c := decodeErr(t, w); w.Code != http.StatusTooManyRequests || c != "rate_limited" {
		t.Fatalf("4th call = %d %s, want 429 rate_limited", w.Code, c)
	}
	if ra := w.Header().Get("Retry-After"); ra != "20" {
		t.Fatalf("Retry-After = %q, want 20 (3/min)", ra)
	}
	if w := do(eh, "POST", "/api/v1/auth/email/verify", `{"email":"x@example.net","code":"000000"}`, from("198.51.100.7")); w.Code != http.StatusBadRequest {
		t.Fatalf("another address was throttled: %d", w.Code)
	}
	for i := 0; i < 5; i++ {
		if w := do(eh, "GET", "/api/v1/auth/op-login/status/abc", "", from("203.0.113.9")); w.Code == http.StatusTooManyRequests {
			t.Fatal("op-login status poll was throttled")
		}
	}
}

func TestAuthDoorsIgnoreVisitorHeaderUnlessConfigured(t *testing.T) {
	api, _, _ := seedLoginEmailAPI(t)
	api.AuthDoorLimit = RateLimit{Burst: 2, PerMinute: 2}
	eh := api.ExternalHandler()
	for i := 0; i < 2; i++ {
		do(eh, "POST", "/api/v1/auth/email/verify", `{"email":"x@example.net","code":"000000"}`,
			map[string]string{"Content-Type": "application/json", "CF-Connecting-IP": fmt.Sprintf("203.0.113.%d", i)})
	}
	w := do(eh, "POST", "/api/v1/auth/email/verify", `{"email":"x@example.net","code":"000000"}`,
		map[string]string{"Content-Type": "application/json", "CF-Connecting-IP": "203.0.113.200"})
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("forged visitor header escaped the limit: %d", w.Code)
	}
}

func TestUnauthenticatedMailSpamDoesNotExhaustAuthenticatedDoor(t *testing.T) {
	api, _, mailer := seedLoginEmailAPI(t)
	api.External = staticExternal{p: &Principal{UserID: "u1", Email: "u1@example.net", Role: "user"}}
	api.MailLimit = RateLimit{Burst: 1, PerMinute: 0.5}
	api.UnauthMailLimit = RateLimit{Burst: 1, PerMinute: 0.5}
	eh := api.ExternalHandler()

	// Drain unauthenticated login email budget completely.
	w := do(eh, "POST", "/api/v1/auth/email/start", `{"email":"player@example.net"}`, jsonHeader)
	if w.Code != http.StatusAccepted {
		t.Fatalf("first unauth start = %d (%s)", w.Code, w.Body.String())
	}
	api.WaitAsyncMail()
	if w := do(eh, "POST", "/api/v1/auth/email/start", `{"email":"second@example.net"}`, jsonHeader); w.Code != http.StatusTooManyRequests {
		t.Fatalf("second unauth start = %d, want 429", w.Code)
	}

	// Authenticated onboarding OTP must remain unaffected by unauth mail saturation.
	if w := do(eh, "POST", "/api/v1/account/email/start", `{"email":"new@example.net"}`, nil); w.Code != http.StatusAccepted {
		t.Fatalf("authenticated email start during unauth exhaustion = %d (%s), want 202", w.Code, w.Body.String())
	}
	if mailer.calls != 2 {
		t.Fatalf("mailer calls = %d, want 2", mailer.calls)
	}
}

func TestOneSignInAnHourReturnsItsMailToTheNetwork(t *testing.T) {
	api, _, mailer := seedLoginEmailAPI(t)
	clock := time.Unix(1_700_000_000, 0)
	api.Now = func() time.Time { return clock }
	api.UnauthMailLimit = RateLimit{Burst: 4, PerMinute: 0.6}
	eh := api.ExternalHandler()
	start := func(email string) *httptest.ResponseRecorder {
		return do(eh, "POST", "/api/v1/auth/email/start", `{"email":"`+email+`"}`, jsonHeader)
	}

	for range 2 {
		if w := start("player@example.net"); w.Code != http.StatusAccepted {
			t.Fatalf("start = %d (%s), want 202", w.Code, w.Body.String())
		}
		api.WaitAsyncMail()
		if w := do(eh, "POST", "/api/v1/auth/email/verify", `{"email":"player@example.net","code":"`+mailer.code+`"}`, jsonHeader); w.Code != http.StatusOK {
			t.Fatalf("verify = %d (%s), want 200", w.Code, w.Body.String())
		}
		clock = clock.Add(otpResendCooldown)
	}
	if w := start("second@example.net"); w.Code != http.StatusAccepted {
		t.Fatalf("start after two sign-ins = %d (%s), want 202", w.Code, w.Body.String())
	}
	if w := start("third@example.net"); w.Code != http.StatusTooManyRequests || decodeErr(t, w) != "mail_rate_limited" {
		t.Fatalf("start past the network's share = %d (%s), want 429 mail_rate_limited", w.Code, w.Body.String())
	}
}
