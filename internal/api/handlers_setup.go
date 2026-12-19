package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
)

// Setup-token sessions remain restricted by onboarding middleware until the account meets setup requirements.

type setupRedeemRequest struct {
	Token string `json:"token"`
}

func (a *API) handleSetupRedeem(w http.ResponseWriter, r *http.Request) {
	if !localAuthEnabled(r.Context(), a.Repo) {
		writeError(w, r, newError(http.StatusForbidden, "local_auth_disabled",
			"session login is disabled"))
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req setupRedeemRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	token := strings.TrimSpace(req.Token)
	if token == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "token is required"))
		return
	}

	sum := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(sum[:])

	// Consume the setup token and persist the session atomically so a storage failure does not invalidate the setup link.
	sessionToken, session, err := a.mintSession(r, "")
	if err != nil {
		writeError(w, r, err)
		return
	}
	userID, err := a.Repo.RedeemSetupToken(r.Context(), tokenHash, a.now(), session)
	switch {
	case errors.Is(err, ErrNotFound):
		// Return the same 400 for unknown, consumed and expired tokens.
		a.authFailure(r, "setup_redeem", "bad_token", nil)
		writeError(w, r, newError(http.StatusBadRequest, "setup_token_invalid",
			"this setup link is invalid or has already been used"))
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	u, err := a.Repo.UserByID(r.Context(), userID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	allowed, err := a.panelPortalAllowed(r.Context(), u.ID, u.Role)
	if err != nil {
		writeError(w, r, errAuthUnavailable)
		return
	}
	if !allowed {
		if err := a.Repo.RevokeSession(r.Context(), session.TokenHash); err != nil {
			writeError(w, r, err)
			return
		}
		a.authFailure(r, "setup_redeem", "team_mode_staff_only", u)
		writeError(w, r, errTeamModeOnly)
		return
	}
	a.clearAnonLoginAttempts(r.Context(), u)

	view, err := a.buildSetupStatusView(r, u)
	if err != nil {
		writeError(w, r, err)
		return
	}
	setSessionCookie(w, sessionToken, session.ExpiresAt)
	a.setDeviceCookie(w, r, u.ID)
	a.auditAccount(r, u, "auth.setup_redeem", "")
	writeJSON(w, http.StatusOK, view)
}

func (a *API) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	u, err := a.Repo.UserByID(r.Context(), p.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "not_found", "user not found"))
			return
		}
		writeError(w, r, err)
		return
	}
	view, err := a.buildSetupStatusView(r, u)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *API) buildSetupStatusView(r *http.Request, u *StaffUser) (map[string]any, error) {
	creds, err := a.Repo.PasskeyCredentialsForUser(r.Context(), u.ID)
	if err != nil {
		return nil, err
	}
	hasPasskey := hasVerifiedPasskey(creds)
	hasTOTP, err := a.userHasConfirmedTOTP(r.Context(), u.ID)
	if err != nil {
		return nil, err
	}
	hasPassword, err := a.userHasOwnerPassword(r.Context(), u.ID, u.Role)
	if err != nil {
		return nil, err
	}
	_, totpAvailable := a.factorKey()
	return map[string]any{
		"user_id":           u.ID,
		"username":          u.Username,
		"role":              u.Role,
		"email":             u.Email,
		"email_verified":    u.EmailVerified,
		"has_passkey":       hasPasskey,
		"has_totp":          hasTOTP,
		"has_password":      hasPassword,
		"totp_available":    totpAvailable,
		"passkey_available": a.Passkey != nil,
		"setup_required":    setupRequired(u.Role, u.EmailVerified, hasPasskey, hasTOTP, hasPassword),
		"mail_available":    a.mailer(r.Context()) != nil,
	}, nil
}
