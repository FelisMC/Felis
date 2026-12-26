package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"felis.lolicon.best/internal/updates"
)

// The installer asks felis update --window-check, which refuses only while a set window has not opened yet.

const updateWindowKey = "update_window"

// updateWindow is an absolute [start,end) interval; null endpoints mean unset.
type updateWindow struct {
	Start *time.Time `json:"start"`
	End   *time.Time `json:"end"`
}

type updateWindowView struct {
	updateWindow
	Revision string `json:"revision"`
}

func (w updateWindow) view() updateWindowView {
	return updateWindowView{updateWindow: w, Revision: revisionOf(w)}
}

// readUpdateWindow treats only missing keys as unset; store errors remain failures.
func (a *API) readUpdateWindow(ctx context.Context) (updateWindowView, []byte, error) {
	raw, err := a.Repo.GetSetting(ctx, updateWindowKey)
	switch {
	case errors.Is(err, ErrNotFound):
		return updateWindow{}.view(), nil, nil
	case err != nil:
		return updateWindowView{}, nil, err
	}
	var win updateWindow
	if err := json.Unmarshal(raw, &win); err != nil {
		return updateWindowView{}, nil, err
	}
	return win.view(), raw, nil
}

func (a *API) handleGetUpdateWindow(w http.ResponseWriter, r *http.Request) {
	view, _, err := a.readUpdateWindow(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// setUpdateWindowRequest tells an absent endpoint from an explicit null.
type setUpdateWindowRequest struct {
	Start    json.RawMessage `json:"start"`
	End      json.RawMessage `json:"end"`
	Revision string          `json:"revision"`
}

func (b setUpdateWindowRequest) window() (updateWindow, error) {
	var win updateWindow
	if len(b.Start) == 0 || len(b.End) == 0 {
		return win, newError(http.StatusBadRequest, "bad_request", "start and end are required; null clears the window")
	}
	if err := errors.Join(json.Unmarshal(b.Start, &win.Start), json.Unmarshal(b.End, &win.End)); err != nil {
		return win, newError(http.StatusBadRequest, "bad_request", "invalid request body: %v", err)
	}
	switch {
	case win.Start == nil && win.End == nil:
		return win, nil
	case win.Start == nil || win.End == nil:
		return win, newError(http.StatusBadRequest, "bad_request", "start and end must both be set or both be null")
	case !win.End.After(*win.Start):
		return win, newError(http.StatusBadRequest, "bad_request", "end must be after start")
	}
	return win, nil
}

// handleSetUpdateWindow requires both valid endpoints or both null; past windows are allowed but never reopen.
func (a *API) handleSetUpdateWindow(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var body setUpdateWindowRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	next, err := body.window()
	if err != nil {
		writeError(w, r, err)
		return
	}

	current, expected, err := a.readUpdateWindow(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if body.Revision != "" && body.Revision != current.Revision {
		writeError(w, r, newError(http.StatusConflict, "conflict", "the maintenance window changed; reload before saving"))
		return
	}
	value, err := json.Marshal(next)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.Repo.CompareAndSetSetting(r.Context(), updateWindowKey, expected, value); err != nil {
		writeError(w, r, err)
		return
	}
	a.auditDetail(r, "updates.window_set", "", map[string]any{"start": next.Start, "end": next.End})
	writeJSON(w, http.StatusOK, next.view())
}

type updateReportView struct {
	Report        *updates.StatusReport `json:"report"`
	Stale         bool                  `json:"stale"`
	MaxAgeSeconds int64                 `json:"max_age_seconds"`
}

// handleGetUpdateReport treats only missing keys as never checked; store errors remain failures.
func (a *API) handleGetUpdateReport(w http.ResponseWriter, r *http.Request) {
	view := updateReportView{Stale: true, MaxAgeSeconds: int64(updates.StatusStaleAfter.Seconds())}
	raw, err := a.Repo.GetSetting(r.Context(), updates.StatusKey)
	switch {
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusOK, view)
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	var rep updates.StatusReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		writeError(w, r, err)
		return
	}
	if rep.Components == nil {
		rep.Components = []updates.ComponentStatus{}
	}
	view.Report = &rep
	view.Stale = a.now().Sub(rep.CheckedAt) > updates.StatusStaleAfter
	writeJSON(w, http.StatusOK, view)
}
