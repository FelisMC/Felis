package api

import (
	"log"
	"net/http"
	"strings"
)

// Auth options returns platform-enabled login methods without branching on account existence or role.

type authOptionsRequest struct {
	Email string `json:"email"`
}

func (a *API) handleAuthOptions(w http.ResponseWriter, r *http.Request) {
	if !a.requireLocalAuth(w, r) {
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

	passwordEnabled, err := ownerPasswordFallbackEnabled(r.Context(), a.Repo)
	if err != nil {
		log.Printf("api: read whether password sign-in is enabled (request_id=%s): %v", requestIDFromContext(r.Context()), err)
		writeError(w, r, errAuthUnavailable)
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
	if passwordEnabled {
		methods = append(methods, "password")
	}

	writeJSON(w, http.StatusOK, map[string]any{"methods": methods})
}
