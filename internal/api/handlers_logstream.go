package api

import (
	"context"
	"errors"
	"net/http"
)

// handleServerConsole does not require RCON readiness so boot logs remain available before the server is ready.
func (a *API) handleServerConsole(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	rec, _, ok := a.authorizeServer(w, r, ActionOperate)
	if !ok {
		return
	}
	name := rec.Name

	if a.Logs == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "console_unavailable",
			"console subsystem is not configured"))
		return
	}

	// Reserve the stream slot before opening the upstream connection and retain it for the relay's lifetime.
	release, ok := a.streamGate().acquire(streamKey(p))
	if !ok {
		writeError(w, r, newError(http.StatusTooManyRequests, "too_many_streams",
			"too many open console streams; close one and retry"))
		return
	}
	defer release()

	// Resolve errors before relayLogStream commits the SSE headers.
	since := logSinceFromRequest(r, a.now())
	src, err := a.Logs.StreamLogs(withLogSince(r.Context(), since), name)
	switch {
	case errors.Is(err, ErrConsoleUnavailable):
		writeError(w, r, newError(http.StatusServiceUnavailable, "console_unavailable",
			"server console is currently unreachable; wake the server and retry"))
		return
	case errors.Is(err, ErrNotFound):
		writeError(w, r, newError(http.StatusConflict, "not_running",
			"server is not running; wake it before attaching to the console"))
		return
	case err != nil:
		writeError(w, r, newError(http.StatusInternalServerError, "internal",
			"could not open server console"))
		return
	}

	a.audit(r, "console.attach", name)
	relayLogStream(w, r, src, since, a.streamRecheck(r, a.accessRecheck(name, ActionOperate)), a.streamsClosing())
}

// accessRecheck repeats the access check of one server; store outages do not revoke access.
func (a *API) accessRecheck(server string, action ServerAction) func(ctx context.Context, p *Principal) error {
	return func(ctx context.Context, p *Principal) error {
		rec, err := a.managedServerRecord(ctx, server)
		switch {
		case errors.Is(err, ErrNotFound):
			return errForbidden
		case err != nil:
			return nil
		}
		allowed, _, err := a.checkServerAccess(ctx, p, server, rec, action)
		if err != nil || allowed {
			return nil
		}
		return errForbidden
	}
}

// streamRecheck repeats authentication, operator-host checks and route authorization; store outages do not revoke access.
func (a *API) streamRecheck(r *http.Request, allow func(ctx context.Context, p *Principal) error) streamGuard {
	return func(ctx context.Context) error {
		p, err := a.External.Authenticate(r)
		switch {
		case errors.Is(err, errAuthBackend):
			return nil
		case err != nil || p == nil:
			return errUnauthorized
		case hostIsDedicatedAdminConsole(r, a.RootDomain, a.PanelHostname, a.AdminHostname) && !p.IsAdmin():
			return errForbidden
		}
		return allow(ctx, p)
	}
}
