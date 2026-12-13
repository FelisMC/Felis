package api

import (
	"net/http"
	"strings"
	"testing"
)

func callerTokensForTest() CallerTokens {
	return CallerTokens{
		CallerVelocity: "tok-velocity",
		CallerLimbo:    "tok-limbo",
		CallerBuild:    "tok-build",
		CallerOps:      "tok-ops",
	}
}

func bearer(tok string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "application/json"}
}

func TestNewCallerTokensRefusesAmbiguousSets(t *testing.T) {
	if _, err := NewCallerTokens(map[Caller]string{CallerVelocity: "a", CallerLimbo: "b", CallerBuild: "", CallerOps: "c"}); err != nil {
		t.Fatalf("distinct tokens refused: %v", err)
	}
	_, err := NewCallerTokens(map[Caller]string{CallerVelocity: "same", CallerBuild: "same"})
	if err == nil || !strings.Contains(err.Error(), "same value") {
		t.Fatalf("shared value: err = %v, want a same-value refusal", err)
	}
}

func TestInternalRoutesServeOnlyTheirCallers(t *testing.T) {
	a := newTestAPI(newFakeRepo(), newFakeCluster())
	a.Internal = callerTokensForTest()
	h := a.InternalHandler()

	cases := []struct {
		method, path string
		allowed      []Caller
	}{
		{"GET", "/api/v1/servers", []Caller{CallerVelocity}},
		{"GET", "/api/v1/internal/submissions/sub-1/context", []Caller{CallerBuild}},
		{"POST", "/api/v1/internal/account/link/code", []Caller{CallerVelocity, CallerLimbo}},
		{"GET", "/api/v1/internal/account/link/status/00000000-0000-0000-0000-000000000001", []Caller{CallerVelocity, CallerLimbo}},
		{"GET", "/api/v1/internal/player/blacklist/00000000-0000-0000-0000-000000000001", []Caller{CallerVelocity, CallerLimbo}},
		{"POST", "/api/v1/internal/op-login/req-1/approve", []Caller{CallerVelocity}},
		{"GET", "/api/v1/internal/op-login/pending", []Caller{CallerVelocity}},
		{"GET", "/api/v1/internal/op-login/req-1", []Caller{CallerVelocity}},
		{"POST", "/api/v1/internal/account/migrate/start", []Caller{CallerVelocity}},
		{"POST", "/api/v1/internal/player/reclaim", []Caller{CallerVelocity}},
		{"POST", "/api/v1/internal/servers/survival/wake", []Caller{CallerVelocity}},
		{"POST", "/api/v1/internal/servers/survival/claim", []Caller{CallerVelocity}},
		{"POST", "/api/v1/internal/servers/survival/backup", []Caller{CallerOps}},
		{"POST", "/api/v1/internal/servers/survival/restore", []Caller{CallerOps}},
		{"GET", "/api/v1/internal/host-tasks", []Caller{CallerOps}},
		{"POST", "/api/v1/internal/host-tasks", []Caller{CallerOps}},
	}
	tokens := map[Caller]string{CallerVelocity: "tok-velocity", CallerLimbo: "tok-limbo", CallerBuild: "tok-build", CallerOps: "tok-ops"}
	for _, tc := range cases {
		for caller, tok := range tokens {
			allowed := false
			for _, c := range tc.allowed {
				allowed = allowed || c == caller
			}
			w := do(h, tc.method, tc.path, "{}", bearer(tok))
			refused := w.Code == http.StatusForbidden && decodeErr(t, w) == "wrong_caller"
			if allowed && (refused || w.Code == http.StatusUnauthorized) {
				t.Errorf("%s %s as %s: refused (%d %s), want it served", tc.method, tc.path, caller, w.Code, w.Body.String())
			}
			if !allowed && !refused {
				t.Errorf("%s %s as %s: got %d %s, want 403 wrong_caller", tc.method, tc.path, caller, w.Code, w.Body.String())
			}
		}
	}
}

func TestBuildFaceRequiresCallersOnInternalRoutes(t *testing.T) {
	a := newTestAPI(newFakeRepo(), newFakeCluster())
	noop := func(w http.ResponseWriter, r *http.Request) {}
	pass := func(h http.Handler) http.Handler { return h }
	mustPanic := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s: built without complaint", name)
			}
		}()
		fn()
	}
	mustPanic("internal route without callers", func() {
		a.buildFace("internal", []apiRoute{{Method: "GET", Pattern: "/api/v1/internal/x", h: noop}}, pass)
	})
	mustPanic("external route with callers", func() {
		a.buildFace("external", []apiRoute{{Method: "GET", Pattern: "/api/v1/x", Callers: []Caller{CallerOps}, h: noop}}, pass)
	})
	a.buildFace("internal", []apiRoute{{Method: "GET", Pattern: "/readyz", Public: true, h: noop}}, pass)
}
