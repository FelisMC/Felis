package api

import (
	"net/http"
	"strings"
)

// Auth options returns platform-enabled login methods without branching on account existence or role.

type authOptionsRequest struct {
	Email string `json:"email"`
}

func (a *API) handleAuthOptions(w http.ResponseWriter, r *http.Request) {
	if !localAuthEnabled(r.Context(), a.Repo) {
		writeError(w, r, newError(http.StatusForbidden, "local_auth_disabled",
			"session login is disabled"))
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req authOptionsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	email := strings.TrimSpace(req.Email)
	if !looksLikeEmail(email) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "a valid email is required"))
		return
	}

	methods := []string{}
	if a.Passkey != nil {
		methods = append(methods, "passkey")
	}
	if _, ok := a.factorKey(); ok {
		methods = append(methods, "totp")
	}
	if a.mailer(r.Context()) != nil {
		methods = append(methods, "email_otp")
	}
	if ownerPasswordFallbackEnabled(r.Context(), a.Repo) {
		methods = append(methods, "password")
	}

	writeJSON(w, http.StatusOK, map[string]any{"methods": methods})
}
