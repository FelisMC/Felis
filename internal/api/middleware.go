package api

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/randid"
)

// withRequestID validates inbound IDs before echoing them or persisting them in audit logs.
func withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if !validRequestID(id) {
			id = randid.Hex(8)
		}
		w.Header().Set("X-Request-Id", id)
		ctx := context.WithValue(r.Context(), ctxKeyRequestID, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

const maxRequestIDLen = 64

func validRequestID(id string) bool {
	if id == "" || len(id) > maxRequestIDLen {
		return false
	}
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}

// withRecover logs panic details under the request ID and returns an opaque 500.
func withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if rec == http.ErrAbortHandler {
				// Let net/http abort an already-committed response instead of replacing it with a JSON error.
				panic(rec)
			}
			log.Printf("api: %s %s: panic (request_id=%s): %v\n%s",
				r.Method, loggedPath(r), requestIDFromContext(r.Context()), rec, debug.Stack())
			writeError(w, r, newError(http.StatusInternalServerError, "panic", "internal error"))
		}()
		next.ServeHTTP(w, r)
	})
}

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		if viaTLSEdge(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// viaTLSEdge uses X-Forwarded-Proto; origin TLS does not identify the browser-to-edge scheme.
func viaTLSEdge(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// cookieFreePaths never act on a session cookie, so an application's web page may post to them.
var cookieFreePaths = []string{mcpPath, oauthRegisterPath, oauthTokenPath}

// rejectCrossSiteWrites also rejects sibling-subdomain writes, which SameSite=Lax cookies allow.
func rejectCrossSiteWrites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if !keyOnlyRequest(r) && !sameOriginRequest(r) && !slices.Contains(cookieFreePaths, r.URL.Path) {
			writeError(w, r, newError(http.StatusForbidden, "cross_site",
				"requests from another site may not change anything here"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sameOriginRequest(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "":
	default:
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host)
}

// Body deadlines grow with received bytes at bodyMinRate so slow uploads are bounded without capping streaming response time.
var (
	bodyGrace   = 30 * time.Second
	bodyMinRate = float64(16 << 10) // bytes per second
)

func withBodyDeadline(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody {
			next.ServeHTTP(w, r)
			return
		}
		rc := http.NewResponseController(w)
		start := time.Now()
		if err := rc.SetReadDeadline(start.Add(bodyGrace)); err != nil {
			next.ServeHTTP(w, r)
			return
		}
		r.Body = &deadlineBody{ReadCloser: r.Body, rc: rc, start: start}
		next.ServeHTTP(w, r)
	})
}

// deadlineBody clears its deadline at EOF so body timeouts cannot cancel later handler work.
type deadlineBody struct {
	io.ReadCloser
	rc    *http.ResponseController
	start time.Time
	read  int64
	done  bool
}

func (b *deadlineBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.read += int64(n)
	switch {
	case b.done:
	case err != nil:
		b.done = true
		_ = b.rc.SetReadDeadline(time.Time{})
	case n > 0:
		allowed := bodyGrace + time.Duration(float64(b.read)/bodyMinRate*float64(time.Second))
		_ = b.rc.SetReadDeadline(b.start.Add(allowed))
	}
	return n, err
}

// takeBodyDeadline transfers deadline ownership to handlers whose body consumption follows the browser's pace.
func takeBodyDeadline(w http.ResponseWriter, r *http.Request) *http.ResponseController {
	if b, ok := r.Body.(*deadlineBody); ok {
		r.Body = b.ReadCloser
		_ = b.rc.SetReadDeadline(time.Time{})
		return b.rc
	}
	return http.NewResponseController(w)
}

// requireInternal records the authenticated service caller for route-specific caller checks.
func (a *API) requireInternal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, err := a.Internal.Authenticate(r)
		if err != nil {
			writeError(w, r, errUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKeyCaller, caller)))
	})
}

func callersOnly(callers []Caller, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		caller := callerFromContext(r.Context())
		if slices.Contains(callers, caller) {
			next(w, r)
			return
		}
		writeError(w, r, errWrongCaller)
	}
}

func (a *API) requireExternal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := a.External.Authenticate(r)
		if errors.Is(err, errAuthBackend) {
			writeError(w, r, errAuthUnavailable)
			return
		}
		if err != nil || p == nil || (r.URL.Path == mcpPath && p.APIKey == "") {
			if r.URL.Path == mcpPath {
				challengeForToken(w, r)
			}
			writeError(w, r, errUnauthorized)
			return
		}
		if !p.SessionRenewedUntil.IsZero() {
			if val, ok := singleSessionCookie(r); ok {
				setSessionCookie(w, val, p.SessionRenewedUntil)
			}
		}
		// Reject non-staff on the dedicated operator host even when their player session is valid.
		if hostIsDedicatedAdminConsole(r, a.RootDomain, a.PanelHostname, a.AdminHostname) && !p.IsAdmin() {
			writeError(w, r, errForbidden)
			return
		}
		allowed, err := a.panelPortalAllowed(r.Context(), p.UserID, p.Role)
		if err != nil {
			writeError(w, r, errAuthUnavailable)
			return
		}
		if !allowed {
			writeError(w, r, errTeamModeOnly)
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyPrincipal, p)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if p := principalFromContext(r.Context()); !p.IsAdmin() {
			writeError(w, r, errForbidden)
			return
		}
		next(w, r)
	}
}

func ownerOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if p := principalFromContext(r.Context()); !p.IsOwner() {
			writeError(w, r, errForbidden)
			return
		}
		next(w, r)
	}
}
