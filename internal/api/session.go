package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"felis.lolicon.best/internal/naming"
)

const (
	// sessionCookieName is host-only to isolate operator and player sessions.
	sessionCookieName = "__Host-felis_session"
	// sessionTTL is measured from the latest activity, so a session in use keeps renewing.
	sessionTTL = 12 * time.Hour
	// sessionTouchEvery bounds how often activity rewrites last_seen_at, expires_at and the cookie.
	sessionTouchEvery   = time.Minute
	maxSessionUserAgent = 256
)

// LocalAuthEnabledKey is read per request; changing the setting requires no pod restart.
const LocalAuthEnabledKey = "local_auth_enabled"

// newSessionToken returns a 256-bit cookie value; only its hash is persisted.
func newSessionToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate session token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func hashCookie(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// signInProof determines whether the signing-in browser is remembered as a known device.
type signInProof bool

const (
	provenSignIn signInProof = true
	// bindCodeSignIn proves only the game identity.
	bindCodeSignIn signInProof = false
)

func (a *API) startSession(w http.ResponseWriter, r *http.Request, userID string, proof signInProof) error {
	token, s, err := a.mintSession(r, userID)
	if err != nil {
		return err
	}
	if err := a.Repo.CreateSession(r.Context(), s); err != nil {
		return err
	}
	setSessionCookie(w, token, s.ExpiresAt)
	if proof == provenSignIn {
		a.setDeviceCookie(w, r, userID)
	}
	return nil
}

// mintSession returns the cookie value and an unpersisted session row.
func (a *API) mintSession(r *http.Request, userID string) (string, NewSession, error) {
	token, err := newSessionToken()
	if err != nil {
		return "", NewSession{}, err
	}
	now := a.now()
	expires := now.Add(sessionTTL)
	ip := ""
	if addr := a.clientIP(r); addr.IsValid() {
		ip = addr.String()
	}
	return token, NewSession{
		TokenHash: hashCookie(token),
		UserID:    userID,
		CreatedAt: now,
		ExpiresAt: expires,
		UserAgent: truncateUTF8(r.UserAgent(), maxSessionUserAgent),
		ClientIP:  ip,
	}, nil
}

func singleSessionCookie(r *http.Request) (string, bool) {
	var val string
	count := 0
	for _, c := range r.Cookies() {
		if c.Name != sessionCookieName {
			continue
		}
		count++
		val = c.Value
	}
	if count != 1 || val == "" {
		return "", false
	}
	return val, true
}

func currentSessionHash(r *http.Request) string {
	val, ok := singleSessionCookie(r)
	if !ok {
		return ""
	}
	return hashCookie(val)
}

func setSessionCookie(w http.ResponseWriter, value string, expires time.Time) {
	replaceSessionCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    value,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

// replaceSessionCookie drops a session cookie written earlier in the response, such as the middleware's renewal.
func replaceSessionCookie(w http.ResponseWriter, c *http.Cookie) {
	h := w.Header()
	var kept []string
	for _, v := range h.Values("Set-Cookie") {
		if !strings.HasPrefix(v, sessionCookieName+"=") {
			kept = append(kept, v)
		}
	}
	h["Set-Cookie"] = append(kept, c.String())
}

// clearSessionCookie must match setSessionCookie's attributes to overwrite the cookie.
func clearSessionCookie(w http.ResponseWriter) {
	replaceSessionCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

// singleOriginIPMode reports whether no root domain or split console hostname is configured yet.
func singleOriginIPMode(rootDomain, panelHostname, adminHostname string) bool {
	return strings.TrimSpace(rootDomain) == "" &&
		strings.TrimSpace(panelHostname) == "" &&
		strings.TrimSpace(adminHostname) == ""
}

func hostIsIPOrLocalhost(r *http.Request) bool {
	host := strings.TrimSpace(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	_, err := netip.ParseAddr(host)
	return err == nil
}

func hostIsDedicatedAdminConsole(r *http.Request, rootDomain, panelHostname, adminHostname string) bool {
	return !singleOriginIPMode(rootDomain, panelHostname, adminHostname) &&
		hostIsAdminConsole(r, rootDomain, panelHostname, adminHostname)
}

// hostIsAdminConsole grants admin-host context only on a matching operator host, or on IP/localhost before any domain or panel host is set.
func hostIsAdminConsole(r *http.Request, rootDomain, panelHostname, adminHostname string) bool {
	if singleOriginIPMode(rootDomain, panelHostname, adminHostname) {
		return hostIsIPOrLocalhost(r)
	}
	want := strings.TrimSpace(adminHostname)
	if want == "" {
		if rootDomain == "" {
			return false
		}
		want = naming.AdminHostPrefix + rootDomain
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		ip = ip.Unmap()
		if named, err := netip.ParseAddr(strings.Trim(want, "[]")); err == nil && named.Unmap() == ip {
			return true
		}
		embedded, ok := rootDomainIP(rootDomain)
		return ok && embedded == ip
	}
	return strings.EqualFold(strings.TrimSuffix(host, "."), strings.TrimSuffix(want, "."))
}

// rootDomainIP extracts the address from a nip.io or sslip.io root domain.
func rootDomainIP(rootDomain string) (netip.Addr, bool) {
	domain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rootDomain), "."))
	for _, suffix := range []string{".nip.io", ".sslip.io"} {
		if base, ok := strings.CutSuffix(domain, suffix); ok {
			if ip, err := netip.ParseAddr(base); err == nil {
				return ip.Unmap(), true
			}
		}
	}
	return netip.Addr{}, false
}

// SessionAuth requires an enabled local_auth_enabled setting and a cookie hash resolving to a live user.
type SessionAuth struct {
	Repo           Repo
	RootDomain     string
	PanelHostname  string
	AdminHostname  string
	AdminEdgeCheck func(*http.Request) bool
	Now            func() time.Time
}

func (s SessionAuth) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s SessionAuth) viaAdminAccess(r *http.Request, role string) bool {
	return staffRole(role) && hostIsAdminConsole(r, s.RootDomain, s.PanelHostname, s.AdminHostname) &&
		(s.AdminEdgeCheck == nil || s.AdminEdgeCheck(r))
}

func (s SessionAuth) Authenticate(r *http.Request) (*Principal, error) {
	if key, ok := bearerAPIToken(r); ok {
		return s.authenticateAPIToken(r, key)
	}
	val, ok := singleSessionCookie(r)
	if !ok {
		return nil, fmt.Errorf("no session")
	}

	ctx := r.Context()
	enabled, err := localAuthEnabledStatus(ctx, s.Repo)
	if err != nil {
		// Store outages return 503 so they do not appear as invalid credentials.
		return nil, fmt.Errorf("%w: %w", errAuthBackend, err)
	}
	if !enabled {
		return nil, fmt.Errorf("local auth disabled")
	}

	hash, now := hashCookie(val), s.now()
	u, err := s.Repo.SessionUser(ctx, hash, now)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, fmt.Errorf("invalid session: %w", err)
	case err != nil:
		return nil, fmt.Errorf("%w: %w", errAuthBackend, err)
	}
	var renewedUntil time.Time
	if now.Sub(u.LastSeenAt) >= sessionTouchEvery {
		renewedUntil = now.Add(sessionTTL)
		// A failed touch leaves the previous expiry in place and does not reject this request.
		if err := s.Repo.TouchSession(ctx, hash, now, renewedUntil); err != nil {
			log.Printf("api: record session activity (request_id=%s): %v", requestIDFromContext(ctx), err)
			renewedUntil = time.Time{}
		}
	}
	return &Principal{
		UserID:              u.ID,
		Username:            u.Username,
		Email:               u.Email,
		Role:                u.Role,
		ViaAdminAccess:      s.viaAdminAccess(r, u.Role),
		EmailVerified:       u.EmailVerified,
		ViaSession:          true,
		SessionRenewedUntil: renewedUntil,
	}, nil
}

// errAuthBackend maps store failures to 503 instead of 401.
var errAuthBackend = errors.New("auth backend unavailable")

// localAuthEnabled fails closed on missing, invalid or unreadable settings.
func localAuthEnabled(ctx context.Context, repo Repo) bool {
	enabled, _ := localAuthEnabledStatus(ctx, repo)
	return enabled
}

// localAuthEnabledStatus distinguishes a missing or invalid setting from a store outage.
func localAuthEnabledStatus(ctx context.Context, repo Repo) (bool, error) {
	raw, err := repo.GetSetting(ctx, LocalAuthEnabledKey)
	switch {
	case errors.Is(err, ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	var enabled bool
	if err := json.Unmarshal(raw, &enabled); err != nil {
		return false, nil
	}
	return enabled, nil
}

var _ ExternalAuth = SessionAuth{}
