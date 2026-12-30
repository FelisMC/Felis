package api

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
)

// handleServerConsole does not require RCON readiness so boot logs remain available before the server is ready.
func (a *API) handleServerConsole(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	rec, _, ok := a.authorizeServer(w, r, ActionOperate)
	if !ok {
		return
	}
	name := rec.Name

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
	src, err := a.openConsole(withLogSince(r.Context(), since), name)
	if err != nil {
		writeError(w, r, err)
		return
	}

	a.audit(r, "console.attach", name)
	relayLogStream(w, r, src, since, a.streamRecheck(r, a.accessRecheck(name, ActionOperate)), a.streamsClosing())
}

func (a *API) openConsole(ctx context.Context, server string) (io.ReadCloser, error) {
	if a.Logs == nil {
		return nil, newError(http.StatusServiceUnavailable, "console_unavailable", "console subsystem is not configured")
	}
	src, err := a.Logs.StreamLogs(ctx, server)
	switch {
	case platformUnavailable(err):
		return nil, err
	case errors.Is(err, ErrConsoleUnavailable):
		return nil, newError(http.StatusServiceUnavailable, "console_unavailable",
			"server console is currently unreachable; wake the server and retry")
	case errors.Is(err, ErrNotFound):
		return nil, newError(http.StatusConflict, "not_running",
			"server is not running; wake it before attaching to the console")
	}
	return src, err
}

const (
	recentLinesDefault = 200
	recentLinesMax     = 2000
	maxRecentBytes     = 1 << 20
)

// handleRecentConsole answers with the newest console lines, for callers that cannot follow a stream.
func (a *API) handleRecentConsole(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rec, _, ok := a.authorizeServer(w, r, ActionOperate)
	if !ok {
		return
	}
	count := recentLinesDefault
	if given := r.URL.Query().Get("lines"); given != "" {
		n, err := strconv.Atoi(given)
		if err != nil || n < 1 || n > recentLinesMax {
			writeError(w, r, newError(http.StatusBadRequest, "bad_request", "lines must be a number from 1 to %d", recentLinesMax))
			return
		}
		count = n
	}
	src, err := a.openConsole(withLogTail(r.Context(), int64(count)), rec.Name)
	if err != nil {
		writeError(w, r, err)
		return
	}
	defer src.Close()
	writeJSON(w, http.StatusOK, map[string]any{"lines": recentLogLines(src, count)})
}

// recentLogLines keeps the last count lines of src within maxRecentBytes.
func recentLogLines(src io.Reader, count int) []string {
	lines, size := []string{}, 0
	r := bufio.NewReader(src)
	for {
		raw, err := readLogLine(r)
		if err == nil || raw != "" {
			_, text := stampedLogLine(raw, time.Time{})
			lines, size = append(lines, text), size+len(text)
		}
		for len(lines) > count || len(lines) > 0 && size > maxRecentBytes {
			lines, size = lines[1:], size-len(lines[0])
		}
		if err != nil {
			return lines
		}
	}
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
