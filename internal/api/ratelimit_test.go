package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestBucketSetBurstRefillAndWait(t *testing.T) {
	clock := time.Unix(1_700_000_000, 0)
	s := newBucketSet(RateLimit{Burst: 3, PerMinute: 6}, func() time.Time { return clock })
	for i := 0; i < 3; i++ {
		if ok, _ := s.take("a"); !ok {
			t.Fatalf("take %d refused inside the burst", i+1)
		}
	}
	ok, wait := s.take("a")
	if ok || wait != 10*time.Second {
		t.Fatalf("4th take = %v wait %v, want refused with 10s wait (6/min)", ok, wait)
	}
	if ok, _ := s.take("b"); !ok {
		t.Fatal("another key shares a's bucket")
	}
	if ok, _ := s.peek("a"); ok {
		t.Fatal("peek admitted an empty bucket")
	}
	clock = clock.Add(10 * time.Second)
	if ok, _ := s.peek("a"); !ok {
		t.Fatal("peek refused after one token refilled")
	}
	if ok, _ := s.take("a"); !ok {
		t.Fatal("take refused after one token refilled (peek must not spend it)")
	}
	if ok, _ := s.take("a"); ok {
		t.Fatal("a second token appeared from nowhere")
	}
}

func TestBucketSetDropsIdleKeysAndCapsTheMap(t *testing.T) {
	clock := time.Unix(1_700_000_000, 0)
	s := newBucketSet(RateLimit{Burst: 2, PerMinute: 60}, func() time.Time { return clock })
	s.maxKeys = 100
	for i := 0; i < 100; i++ {
		s.take(fmt.Sprintf("10.0.0.%d", i))
	}
	// At the cap with every bucket still draining: fresh keys share the
	// overflow bucket instead of growing the map.
	s.take("fresh-1")
	s.take("fresh-2")
	if ok, _ := s.take("fresh-3"); ok {
		t.Fatal("overflow bucket admitted past its burst")
	}
	if n := len(s.buckets); n != 101 {
		t.Fatalf("map holds %d buckets, want 100 + overflow", n)
	}
	// Once they refill, the sweep drops them all.
	clock = clock.Add(2 * bucketSweepEvery)
	s.take("later")
	if n := len(s.buckets); n != 1 {
		t.Fatalf("after refill the map holds %d buckets, want only the new one", n)
	}
}

func TestDisabledLimitAdmitsEverything(t *testing.T) {
	var nilSet *bucketSet
	if ok, _ := nilSet.take("x"); !ok {
		t.Fatal("nil set refused")
	}
	s := newBucketSet(RateLimit{}, time.Now)
	for i := 0; i < 1000; i++ {
		if ok, _ := s.take("x"); !ok {
			t.Fatal("zero limit refused")
		}
	}
}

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
		w := do(eh, "POST", "/api/v1/auth/options", `{"email":"x@example.net"}`,
			map[string]string{"Content-Type": "application/json", "X-Forwarded-For": spoof})
		if w.Code != http.StatusOK {
			t.Fatalf("call %d = %d (%s), want 200", i+1, w.Code, w.Body.String())
		}
	}
	w := do(eh, "POST", "/api/v1/auth/options", `{"email":"x@example.net"}`,
		map[string]string{"Content-Type": "application/json", "X-Forwarded-For": "203.0.113.3"})
	if c, _ := errEnvelope(t, w); w.Code != http.StatusTooManyRequests || c != "rate_limited" {
		t.Fatalf("3rd call with rotated XFF from untrusted peer = %d %s, want 429 rate_limited", w.Code, c)
	}
}

func TestSourceKeyGroupsIPv6By64(t *testing.T) {
	a := sourceKey(netip.MustParseAddr("2001:db8:1:2::1"))
	b := sourceKey(netip.MustParseAddr("2001:db8:1:2:ffff::9"))
	c := sourceKey(netip.MustParseAddr("2001:db8:1:3::1"))
	if a != b || a == c {
		t.Fatalf("keys %q %q %q: want one per /64", a, b, c)
	}
	if k := sourceKey(netip.MustParseAddr("203.0.113.9")); k != "203.0.113.9" {
		t.Fatalf("v4 key = %q", k)
	}
}

func TestChallengeSource(t *testing.T) {
	cases := []struct{ in, want string }{
		{"203.0.113.9", "203.0.113.9"},
		{"2001:db8:7:1::1", "2001:db8:7::/48"},
		{"2001:db8:7:ffff:1:2:3:4", "2001:db8:7::/48"},
		{"2001:db8:8::1", "2001:db8:8::/48"},
	}
	for _, c := range cases {
		if got := challengeSource(netip.MustParseAddr(c.in)); got != c.want {
			t.Errorf("challengeSource(%s) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := challengeSource(netip.Addr{}); got != "unknown" {
		t.Errorf("challengeSource(invalid) = %q, want unknown", got)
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
		if w := do(eh, "POST", "/api/v1/auth/options", `{"email":"x@example.net"}`, from("203.0.113.9")); w.Code != http.StatusOK {
			t.Fatalf("call %d = %d (%s)", i+1, w.Code, w.Body.String())
		}
	}
	w := do(eh, "POST", "/api/v1/auth/email/verify", `{"email":"x@example.net","code":"000000"}`, from("203.0.113.9"))
	if c, _ := errEnvelope(t, w); w.Code != http.StatusTooManyRequests || c != "rate_limited" {
		t.Fatalf("4th call = %d %s, want 429 rate_limited", w.Code, c)
	}
	if ra := w.Header().Get("Retry-After"); ra != "20" {
		t.Fatalf("Retry-After = %q, want 20 (3/min)", ra)
	}
	if w := do(eh, "POST", "/api/v1/auth/options", `{"email":"x@example.net"}`, from("198.51.100.7")); w.Code != http.StatusOK {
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
		do(eh, "POST", "/api/v1/auth/options", `{"email":"x@example.net"}`,
			map[string]string{"Content-Type": "application/json", "CF-Connecting-IP": fmt.Sprintf("203.0.113.%d", i)})
	}
	w := do(eh, "POST", "/api/v1/auth/options", `{"email":"x@example.net"}`,
		map[string]string{"Content-Type": "application/json", "CF-Connecting-IP": "203.0.113.200"})
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("forged visitor header escaped the limit: %d", w.Code)
	}
}

func TestMailBudgetRefusesEveryAddressAlike(t *testing.T) {
	api, repo, mailer := seedLoginEmailAPI(t)
	repo.staff["second"] = &StaffUser{ID: "u2", Username: "second", Email: "second@example.net", Role: "user", EmailVerified: true}
	api.MailLimit = RateLimit{Burst: 1, PerMinute: 1}
	clock := time.Unix(1_700_000_000, 0)
	api.Now = func() time.Time { return clock }
	eh := api.ExternalHandler()
	start := func(email string) *httptest.ResponseRecorder {
		return do(eh, "POST", "/api/v1/auth/email/start", `{"email":"`+email+`"}`, jsonHeader)
	}

	w := start("player@example.net")
	api.WaitAsyncMail()
	if w.Code != http.StatusAccepted || mailer.calls != 1 {
		t.Fatalf("first send = %d, %d mails", w.Code, mailer.calls)
	}
	// Budget spent: a real account and an unknown address get the same 429,
	// and nothing reaches the relay.
	for _, email := range []string{"second@example.net", "nobody@example.net"} {
		w := start(email)
		if c, _ := errEnvelope(t, w); w.Code != http.StatusTooManyRequests || c != "mail_rate_limited" || w.Header().Get("Retry-After") == "" {
			t.Fatalf("%s while the budget is spent = %d %s (Retry-After %q)", email, w.Code, c, w.Header().Get("Retry-After"))
		}
	}
	if mailer.calls != 1 {
		t.Fatalf("a spent budget still mailed: %d sends", mailer.calls)
	}
	clock = clock.Add(time.Minute)
	w = start("second@example.net")
	api.WaitAsyncMail()
	if w.Code != http.StatusAccepted || mailer.calls != 2 {
		t.Fatalf("after refill = %d, %d mails", w.Code, mailer.calls)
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

func TestSignInCodesAreSharedOutPerNetwork(t *testing.T) {
	startFrom := func(eh http.Handler, path, email, remote string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(`{"email":"`+email+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = remote
		w := httptest.NewRecorder()
		eh.ServeHTTP(w, req)
		return w
	}
	for _, door := range []struct {
		path, known string
		seed        func(*testing.T) (*API, *fakeRepo, *captureMailer)
	}{
		{"/api/v1/auth/email/start", "player@example.net", seedLoginEmailAPI},
		{"/api/v1/auth/op-login/start", "op@example.net", seedOpLoginAPI},
	} {
		api, _, mailer := door.seed(t)
		api.UnauthMailLimit = UnauthMailRateLimit(0)
		eh := api.ExternalHandler()
		for i := 0; i < 3; i++ {
			if w := startFrom(eh, door.path, fmt.Sprintf("ghost%d@example.net", i), "198.51.100.7:1000"); w.Code != http.StatusAccepted {
				t.Fatalf("%s unknown address %d = %d (%s)", door.path, i, w.Code, w.Body.String())
			}
		}
		w := startFrom(eh, door.path, door.known, "198.51.100.7:1000")
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("%s known address after the network spent its share = %d, want 429", door.path, w.Code)
		}
		if c, _ := errEnvelope(t, w); c != "mail_rate_limited" {
			t.Fatalf("%s refusal code = %s, want mail_rate_limited", door.path, c)
		}
		if w := startFrom(eh, door.path, door.known, "203.0.113.9:1000"); w.Code != http.StatusAccepted {
			t.Fatalf("%s known address from another network = %d (%s)", door.path, w.Code, w.Body.String())
		}
		api.WaitAsyncMail()
		if mailer.calls != 1 {
			t.Fatalf("%s mails = %d, want 1", door.path, mailer.calls)
		}
	}
}

func TestSignedInDoorMailBudget(t *testing.T) {
	repo := newFakeRepo()
	repo.staff["player"] = &StaffUser{ID: "u1", Username: "player"}
	api := newTestAPI(repo, newFakeCluster())
	api.External = staticExternal{p: &Principal{UserID: "u1", Email: "u1@example.net", Role: "user"}}
	mailer := &captureMailer{}
	api.Mailer = mailer
	// One mail per two minutes, so stepping past the per-principal resend
	// cooldown leaves the mail budget still empty.
	api.MailLimit = RateLimit{Burst: 1, PerMinute: 0.5}
	clock := time.Unix(1_700_000_000, 0)
	api.Now = func() time.Time { return clock }
	eh := api.ExternalHandler()
	if w := do(eh, "POST", "/api/v1/account/email/start", `{"email":"a@example.net"}`, nil); w.Code != http.StatusAccepted {
		t.Fatalf("first = %d (%s)", w.Code, w.Body.String())
	}
	clock = clock.Add(otpResendCooldown + time.Second)
	w := do(eh, "POST", "/api/v1/account/email/start", `{"email":"b@example.net"}`, nil)
	if c, _ := errEnvelope(t, w); w.Code != http.StatusTooManyRequests || c != "mail_rate_limited" {
		t.Fatalf("second = %d %s, want 429 mail_rate_limited", w.Code, c)
	}
	if mailer.calls != 1 {
		t.Fatalf("mails = %d", mailer.calls)
	}
}

func TestCooldownLimiterForgetsExpiredKeys(t *testing.T) {
	clock := time.Unix(1_700_000_000, 0)
	c := &cooldownLimiter{now: func() time.Time { return clock }, last: map[string]time.Time{}}
	for i := 0; i < 500; i++ {
		if _, ok := c.reserve(fmt.Sprintf("login:email:user%d@example.net", i), time.Minute); !ok {
			t.Fatalf("reserve %d refused", i)
		}
	}
	if _, ok := c.reserve("login:email:user7@example.net", time.Minute); ok {
		t.Fatal("a live reservation was forgotten")
	}
	clock = clock.Add(time.Minute + bucketSweepEvery)
	c.reserve("login:email:fresh@example.net", time.Minute)
	if n := len(c.last); n != 1 {
		t.Fatalf("after every window ended the map holds %d keys, want 1", n)
	}
}

func TestMailLimitCountsNotices(t *testing.T) {
	api, _, _ := seedLoginEmailAPI(t)
	mailer := &noticeMailer{}
	api.Mailer = mailer
	api.MailLimit = RateLimit{Burst: 1, PerMinute: 1}
	api.mailGate().take(mailGateKey)
	r := httptest.NewRequest("POST", "/", strings.NewReader(""))
	api.noteOTPLock(r, &OTPAccountLockedError{Until: api.now().Add(time.Hour), JustLocked: true}, "u1", otpPurposeLogin)
	if len(mailer.notices) != 0 {
		t.Fatalf("notice sent past a spent budget: %q", mailer.notices)
	}
}

func TestPasskeyNoticesThrottledPerAccountAndIsolatedFromOTPBucket(t *testing.T) {
	f, mailer := noticeFixture(t)
	clock := f.api.now()
	f.api.Now = func() time.Time { return clock }
	f.api.MailLimit = RateLimit{Burst: 2, PerMinute: 1}
	f.repo.staff["other"] = &StaffUser{ID: "u9", Username: "other", Email: "other@example.net", Role: "user", EmailVerified: true}
	f.repo.staff["third"] = &StaffUser{ID: "u10", Username: "third", Email: "third@example.net", Role: "user", EmailVerified: true}

	v := f.api.Passkey.(*fakePasskeyVerifier)
	v.credential = VerifiedCredential{CredentialID: "c-1", PublicKey: "pk-1"}
	if w := do(f.eh, "POST", "/api/v1/account/passkey/register/begin", "", asCookie(laptopTok)); w.Code != http.StatusOK {
		t.Fatalf("begin 1 = %d (%s)", w.Code, w.Body.String())
	}
	w := do(f.eh, "POST", "/api/v1/account/passkey/register/finish", `{"attestation":{"id":"1"}}`, fromIP(jsonCookie(laptopTok)))
	if w.Code != http.StatusCreated {
		t.Fatalf("finish 1 = %d (%s)", w.Code, w.Body.String())
	}
	id, _ := acctBody(t, w)["id"].(string)
	if id == "" {
		t.Fatalf("missing credential id: %s", w.Body.String())
	}
	if len(mailer.notices) != 1 {
		t.Fatalf("notices after register = %d, want 1", len(mailer.notices))
	}

	if w := do(f.eh, "DELETE", "/api/v1/account/passkey/credentials/"+id, "", fromIP(asCookie(laptopTok))); w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d (%s)", w.Code, w.Body.String())
	}
	if len(mailer.notices) != 1 {
		t.Fatalf("notices after immediate delete = %d, want 1", len(mailer.notices))
	}

	req := httptest.NewRequest("POST", "/", nil)
	f.api.notifyStaffEmailSignIn(req, "other@example.net")
	f.api.notifyStaffEmailSignIn(req, "third@example.net")
	if len(mailer.notices) != 2 {
		t.Fatalf("notices after notice bucket drained = %d, want 2", len(mailer.notices))
	}

	for _, email := range []string{"other@example.net", "third@example.net"} {
		if w := do(f.eh, "POST", "/api/v1/auth/email/start", `{"email":"`+email+`"}`, jsonHeader); w.Code != http.StatusAccepted {
			t.Fatalf("otp start for %s after notice bucket drained = %d (%s), want 202", email, w.Code, w.Body.String())
		}
	}
	f.api.WaitAsyncMail()
	if mailer.calls != 2 {
		t.Fatalf("otp mailer calls = %d, want 2", mailer.calls)
	}

	clock = clock.Add(passkeyNoticeCooldown)
	f.setReauth(laptopTok, clock)
	v.credential = VerifiedCredential{CredentialID: "c-2", PublicKey: "pk-2"}
	if w := do(f.eh, "POST", "/api/v1/account/passkey/register/begin", "", asCookie(laptopTok)); w.Code != http.StatusOK {
		t.Fatalf("begin 2 = %d (%s)", w.Code, w.Body.String())
	}
	if w := do(f.eh, "POST", "/api/v1/account/passkey/register/finish", `{"attestation":{"id":"2"}}`, fromIP(jsonCookie(laptopTok))); w.Code != http.StatusCreated {
		t.Fatalf("finish 2 = %d (%s)", w.Code, w.Body.String())
	}
	if len(mailer.notices) != 3 {
		t.Fatalf("notices after cooldown elapsed = %d, want 3", len(mailer.notices))
	}
}
