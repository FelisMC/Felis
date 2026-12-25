package api

import (
	"context"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"felis.lolicon.best/internal/metrics"
)

// Auth limits apply per client network and mail limits install-wide; recipient and account limits alone do not bound spraying.

// RateLimit's zero value disables throttling.
type RateLimit struct {
	Burst     int
	PerMinute float64
}

func (l RateLimit) enabled() bool { return l.Burst > 0 && l.PerMinute > 0 }

// New keys share an overflow bucket at bucketMaxKeys to bound memory during source-address spraying.
const (
	bucketSweepEvery = time.Minute
	bucketMaxKeys    = 50_000
	bucketOverflow   = "\x00overflow"
)

type tokenBucket struct {
	tokens float64
	at     time.Time
	// refusing marks an episode until the next admission, allowing one audit event per episode.
	refusing bool
}

// bucketSet drops fully refilled buckets because they carry no state beyond the default full bucket.
type bucketSet struct {
	mu      sync.Mutex
	now     func() time.Time
	limit   RateLimit
	buckets map[string]*tokenBucket
	swept   time.Time
	maxKeys int
}

func newBucketSet(limit RateLimit, now func() time.Time) *bucketSet {
	return &bucketSet{now: now, limit: limit, buckets: map[string]*tokenBucket{}, maxKeys: bucketMaxKeys}
}

func (s *bucketSet) setLimit(limit RateLimit) {
	s.mu.Lock()
	s.limit = limit
	s.mu.Unlock()
}

// refill requires mu.
func (s *bucketSet) refill(b *tokenBucket, now time.Time) {
	if elapsed := now.Sub(b.at); elapsed > 0 {
		b.tokens = math.Min(float64(s.limit.Burst), b.tokens+elapsed.Minutes()*s.limit.PerMinute)
	}
	b.at = now
}

// sweep requires mu.
func (s *bucketSet) sweep(now time.Time) {
	s.swept = now
	for k, b := range s.buckets {
		s.refill(b, now)
		if b.tokens >= float64(s.limit.Burst) {
			delete(s.buckets, k)
		}
	}
}

// bucket requires mu and creates missing buckets full.
func (s *bucketSet) bucket(key string, now time.Time) *tokenBucket {
	if now.Sub(s.swept) >= bucketSweepEvery {
		s.sweep(now)
	}
	if b, ok := s.buckets[key]; ok {
		s.refill(b, now)
		return b
	}
	if len(s.buckets) >= s.maxKeys {
		s.sweep(now)
		if len(s.buckets) >= s.maxKeys {
			key = bucketOverflow
			if b, ok := s.buckets[key]; ok {
				s.refill(b, now)
				return b
			}
		}
	}
	b := &tokenBucket{tokens: float64(s.limit.Burst), at: now}
	s.buckets[key] = b
	return b
}

// take returns the wait until a token is available; disabled limits always admit.
func (s *bucketSet) take(key string) (bool, time.Duration) {
	ok, wait, _ := s.admit(key)
	return ok, wait
}

// admit reports the first refusal since the last admission to bound refusal audit volume.
func (s *bucketSet) admit(key string) (ok bool, wait time.Duration, first bool) {
	if s == nil || !s.limit.enabled() {
		return true, 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	b := s.bucket(key, now)
	if b.tokens >= 1 {
		b.tokens--
		b.refusing = false
		return true, 0, false
	}
	first = !b.refusing
	b.refusing = true
	return false, s.wait(b), first
}

func (s *bucketSet) peek(key string) (bool, time.Duration) {
	if s == nil || !s.limit.enabled() {
		return true, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	b, ok := s.buckets[key]
	if !ok {
		return true, 0
	}
	s.refill(b, now)
	if b.tokens >= 1 {
		return true, 0
	}
	return false, s.wait(b)
}

// refund returns one token to a key that has spent some.
func (s *bucketSet) refund(key string) {
	if s == nil || !s.limit.enabled() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.buckets[key]
	if !ok {
		return
	}
	s.refill(b, s.now())
	b.tokens = math.Min(float64(s.limit.Burst), b.tokens+1)
}

// wait requires mu.
func (s *bucketSet) wait(b *tokenBucket) time.Duration {
	missing := 1 - b.tokens
	return time.Duration(math.Ceil(missing / s.limit.PerMinute * float64(time.Minute)))
}

func (a *API) authDoorGate() *bucketSet {
	a.authDoorOnce.Do(func() { a.authDoorBuckets = newBucketSet(a.AuthDoorLimit, a.now) })
	return a.authDoorBuckets
}

func (a *API) mailGate() *bucketSet {
	a.mailOnce.Do(func() { a.mailBuckets = newBucketSet(a.MailLimit, a.now) })
	return a.mailBuckets
}

func (a *API) unauthMailLimit() RateLimit {
	if a.UnauthMailLimit.enabled() {
		return a.UnauthMailLimit
	}
	return a.MailLimit
}

func (a *API) unauthMailGate() *bucketSet {
	a.unauthMailOnce.Do(func() { a.unauthMailBuckets = newBucketSet(a.unauthMailLimit(), a.now) })
	return a.unauthMailBuckets
}

// unauthSourceMailLimit is each client network's share of the unauthenticated mail budget.
func unauthSourceMailLimit(unauth RateLimit) RateLimit {
	return RateLimit{Burst: max(unauth.Burst/2, 2), PerMinute: unauth.PerMinute / 6}
}

// unauthSourceMailGate must be spent alike for known and unknown addresses.
func (a *API) unauthSourceMailGate() *bucketSet {
	a.unauthSourceMailOnce.Do(func() {
		a.unauthSourceMailBuckets = newBucketSet(unauthSourceMailLimit(a.unauthMailLimit()), a.now)
	})
	return a.unauthSourceMailBuckets
}

// takeUnauthSourceMail charges the caller's network before address lookup.
func (a *API) takeUnauthSourceMail(r *http.Request) error {
	if ok, wait := a.unauthSourceMailGate().take(sourceKey(a.clientIP(r))); !ok {
		metrics.MailTotal.WithLabelValues("otp", "throttled").Inc()
		return newError(http.StatusTooManyRequests, "mail_rate_limited",
			"too many sign-in codes were requested from this network; try again shortly").retryAfter(wait)
	}
	return nil
}

const signInMailRefundWindow = time.Hour

// refundSignInMail gives the caller's network back the code a completed sign-in used, once per account and signInMailRefundWindow.
func (a *API) refundSignInMail(r *http.Request, userID string) {
	if _, ok := a.otpLimiter().reserve("login:refund:"+userID, signInMailRefundWindow); !ok {
		return
	}
	a.unauthSourceMailGate().refund(sourceKey(a.clientIP(r)))
}

const (
	mailGateKey          = "mail"
	unauthMailGateKey    = "mail:unauth"
	accountNoticeGateKey = "notice:account"
	serverNoticeGateKey  = "notice:server"
)

var (
	defaultServerNoticeLimit = RateLimit{Burst: 4, PerMinute: 0.1}
	defaultLinkVerifyLimit   = RateLimit{Burst: 10, PerMinute: 0.5}
)

func (a *API) linkVerifyGate() *bucketSet {
	a.linkVerifyOnce.Do(func() {
		a.linkVerifyBuckets = newBucketSet(defaultLinkVerifyLimit, a.now)
	})
	return a.linkVerifyBuckets
}

func (a *API) serverNoticeGate() *bucketSet {
	a.serverNoticeOnce.Do(func() {
		lim := a.ServerNoticeLimit
		if !lim.enabled() {
			lim = defaultServerNoticeLimit
		}
		a.serverNoticeBuckets = newBucketSet(lim, a.now)
	})
	return a.serverNoticeBuckets
}

func (a *API) throttleAuthDoor(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := sourceKey(a.clientIP(r))
		ok, wait, first := a.authDoorGate().admit(key)
		if !ok {
			metrics.RateLimitedTotal.WithLabelValues("auth_door").Inc()
			if first {
				a.auditEntry(r, AuditEntry{Actor: anonymousActor, Action: "auth.rate_limited",
					Payload: auditPayload(map[string]any{"source": key, "door": r.URL.Path})})
			}
			writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited",
				"too many sign-in requests from this network; try again shortly").retryAfter(wait))
			return
		}
		h(w, r)
	}
}

func errMailRateLimited(wait time.Duration) *apiError {
	return newError(http.StatusTooManyRequests, "mail_rate_limited",
		"this server is sending too much mail right now; try again shortly").retryAfter(wait)
}

func errMailUnavailable() *apiError {
	return newError(http.StatusServiceUnavailable, "mail_unavailable",
		"this server has no mail relay configured, so it cannot send codes; sign in with a passkey or ask the server operator to set up email")
}

// checkMailBudget runs before address lookup so missing relay and exhausted budget responses reveal no account existence.
func (a *API) checkMailBudget(ctx context.Context) error {
	if a.mailer(ctx) == nil {
		return errMailUnavailable()
	}
	if ok, wait := a.mailGate().peek(mailGateKey); !ok {
		metrics.MailTotal.WithLabelValues("otp", "throttled").Inc()
		return errMailRateLimited(wait)
	}
	return nil
}

// checkUnauthMailBudget isolates unauthenticated login OTP traffic from authenticated mail flows.
func (a *API) checkUnauthMailBudget(ctx context.Context) error {
	if a.mailer(ctx) == nil {
		return errMailUnavailable()
	}
	if ok, wait := a.unauthMailGate().peek(unauthMailGateKey); !ok {
		metrics.MailTotal.WithLabelValues("otp", "throttled").Inc()
		return errMailRateLimited(wait)
	}
	return nil
}

func requestPeerIP(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = strings.Trim(r.RemoteAddr, "[]")
	}
	peer, _ := netip.ParseAddr(host)
	return peer.Unmap().WithZone("")
}

// parseForwardedAddr rejects zoned addresses, which audit rows cannot store as inet.
func parseForwardedAddr(s string) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(s)
	if err != nil || ip.Zone() != "" {
		return netip.Addr{}, false
	}
	return ip.Unmap(), true
}

func (a *API) isTrustedProxy(peer netip.Addr) bool {
	if !peer.IsValid() {
		return false
	}
	if a.TrustedPeerCheck != nil && a.TrustedPeerCheck(peer) {
		return true
	}
	if len(a.TrustedProxies) > 0 {
		for _, pfx := range a.TrustedProxies {
			if pfx.Contains(peer) {
				return true
			}
		}
		return false
	}
	// With trusted_proxies unset only loopback is trusted, so LAN peers cannot spoof client IP headers.
	return peer.IsLoopback()
}

// AdminEdgeAllowed verifies that operator-console requests arrive via a trusted edge proxy and carry a valid Access assertion when configured.
func (a *API) AdminEdgeAllowed(r *http.Request) bool {
	if !hostIsAdminConsole(r, a.RootDomain, a.PanelHostname, a.AdminHostname) {
		return true
	}
	if a.RequireTrustedProxyForAdmin && !a.isTrustedProxy(requestPeerIP(r)) {
		return false
	}
	if a.AdminAccessVerifier != nil {
		tok := strings.TrimSpace(r.Header.Get("Cf-Access-Jwt-Assertion"))
		if tok == "" || a.AdminAccessVerifier.Verify(r.Context(), tok) != nil {
			return false
		}
	}
	return true
}

// WrapAdminEdgeGuard enforces AdminEdgeAllowed in front of panel handlers serving static assets alongside the API.
func (a *API) WrapAdminEdgeGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" && !a.AdminEdgeAllowed(r) {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Referrer-Policy", "no-referrer")
			writeError(w, r, newError(http.StatusForbidden, "access_denied",
				"operator console requests require the configured edge access path"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *API) clientIP(r *http.Request) netip.Addr {
	peer := requestPeerIP(r)

	name := a.ClientIPHeader
	if name == "" || !a.isTrustedProxy(peer) {
		return peer
	}
	if strings.EqualFold(name, "X-Forwarded-For") {
		return a.forwardedClientIP(r.Header.Values(name), peer)
	}
	vals := r.Header.Values(name)
	for i := len(vals) - 1; i >= 0; i-- {
		v := strings.TrimSpace(vals[i])
		if v == "" {
			continue
		}
		if ip, ok := parseForwardedAddr(v); ok {
			return ip
		}
		break
	}
	return peer
}

// forwardedClientIP walks X-Forwarded-For from the right past trusted proxies and returns the first other hop.
func (a *API) forwardedClientIP(vals []string, peer netip.Addr) netip.Addr {
	var hops []string
	for _, v := range vals {
		hops = append(hops, strings.Split(v, ",")...)
	}
	client := peer
	for i := len(hops) - 1; i >= 0; i-- {
		hop := strings.TrimSpace(hops[i])
		if hop == "" {
			continue
		}
		ip, ok := parseForwardedAddr(hop)
		if !ok {
			return client
		}
		client = ip
		if !a.isTrustedProxy(client) {
			return client
		}
	}
	return client
}

// sourceKey groups IPv4 by host and IPv6 by /64; malformed addresses share a key.
func sourceKey(ip netip.Addr) string {
	switch {
	case !ip.IsValid():
		return "unknown"
	case ip.Is4():
		return ip.String()
	default:
		p, _ := ip.Prefix(64)
		return p.String()
	}
}

// challengeSource groups IPv6 by /48 so one site cannot spread challenge creation across its /64 auth-limit buckets.
func challengeSource(ip netip.Addr) string {
	switch {
	case !ip.IsValid():
		return "unknown"
	case ip.Is4():
		return ip.String()
	default:
		p, _ := ip.Prefix(48)
		return p.String()
	}
}
