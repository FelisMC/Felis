package api

import (
	"crypto/subtle"
	"errors"
	"net/http"

	"felis.lolicon.best/internal/metrics"
)

func (a *API) handleListMySessions(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	sessions, err := a.Repo.ListUserSessions(r.Context(), p.UserID, a.now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if sessions == nil {
		sessions = []SessionView{}
	}
	if cur := callerSessionHash(r, p); cur != "" {
		for i := range sessions {
			sessions[i].Current = subtle.ConstantTimeCompare([]byte(sessions[i].TokenHash), []byte(cur)) == 1
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions})
}

// handleRevokeMySession returns 404 for all non-owned sessions and clears the cookie when revoking the current one.
func (a *API) handleRevokeMySession(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	hash := r.PathValue("hash")
	if err := a.Repo.RevokeUserSession(r.Context(), p.UserID, hash); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "session_not_found",
				"that session has already ended or is not one of yours"))
			return
		}
		writeError(w, r, err)
		return
	}
	cur := callerSessionHash(r, p)
	current := cur != "" && subtle.ConstantTimeCompare([]byte(hash), []byte(cur)) == 1
	if current {
		clearSessionCookie(w)
	}
	metrics.SessionsRevokedTotal.WithLabelValues("self").Inc()
	a.audit(r, "account.session.revoked", "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "signed_out": current})
}

func (a *API) handleRevokeMyOtherSessions(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	n, err := a.Repo.RevokeOtherUserSessions(r.Context(), p.UserID, a.keptAccess(r, p))
	if err != nil {
		writeError(w, r, err)
		return
	}
	metrics.SessionsRevokedTotal.WithLabelValues("self").Add(float64(n))
	a.audit(r, "account.session.revoked_others", "")
	writeJSON(w, http.StatusOK, map[string]any{"revoked": n})
}

func countSecurityRevocations(n int) {
	metrics.SessionsRevokedTotal.WithLabelValues("security").Add(float64(n))
}

// keptAccess names the browser that asks for a change, which stays signed in when all other access ends.
func (a *API) keptAccess(r *http.Request, p *Principal) KeptAccess {
	deviceID, _ := a.knownDeviceID(r, p.UserID)
	return KeptAccess{SessionHash: callerSessionHash(r, p), DeviceID: deviceID}
}

func callerSessionHash(r *http.Request, p *Principal) string {
	if p == nil || !p.ViaSession {
		return ""
	}
	return currentSessionHash(r)
}
