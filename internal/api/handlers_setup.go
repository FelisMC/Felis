package api

import (
	"errors"
	"net/http"
	"strings"
)

// Setup-token sessions remain restricted by onboarding middleware until the account meets setup requirements.

type setupRedeemRequest struct {
	Token string `json:"token"`
}

var errSetupNeedsIPAddress = newError(http.StatusForbidden, "setup_needs_ip_address",
	"without a domain the administration pages open only by IP address; open this link with the server's IP address")

func (a *API) handleSetupRedeem(w http.ResponseWriter, r *http.Request) {
	if !a.requireLocalAuth(w, r) {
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

	u, err := a.Repo.SetupTokenUser(r.Context(), hashCookie(token), a.now())
	if err != nil {
		a.writeSetupTokenError(w, r, err)
		return
	}
	allowed, err := a.panelPortalAllowed(r.Context(), u.ID, u.Role)
	if err != nil {
		writeError(w, r, errAuthUnavailable)
		return
	}
	if !allowed {
		a.authFailure(r, "setup_redeem", "team_mode_staff_only", u)
		writeError(w, r, errTeamModeOnly)
		return
	}
	if isOwnerRole(u.Role) && singleOriginIPMode(a.RootDomain, a.PanelHostname, a.AdminHostname) && !hostIsIPOrLocalhost(r) {
		a.authFailure(r, "setup_redeem", "host_name_without_domain", u)
		writeError(w, r, errSetupNeedsIPAddress)
		return
	}
	view, err := a.buildSetupStatusView(r, u)
	if err != nil {
		writeError(w, r, err)
		return
	}
	// The link is spent in the transaction that stores the session, so no step after it may refuse.
	sessionToken, session := a.mintSession(r, "")
	if _, err := a.Repo.RedeemSetupToken(r.Context(), hashCookie(token), a.now(), session); err != nil {
		a.writeSetupTokenError(w, r, err)
		return
	}
	setSessionCookie(w, sessionToken, session.ExpiresAt)
	a.auditAccount(r, u, "auth.setup_redeem", "")
	a.clearLoginLockouts(r, u)
	a.setDeviceCookie(w, r, u.ID, session.TokenHash)
	writeJSON(w, http.StatusOK, view)
}

// writeSetupTokenError answers unknown, consumed and expired tokens with the same 400.
func (a *API) writeSetupTokenError(w http.ResponseWriter, r *http.Request, err error) {
	if !errors.Is(err, ErrNotFound) {
		writeError(w, r, err)
		return
	}
	a.authFailure(r, "setup_redeem", "bad_token", nil)
	writeError(w, r, newError(http.StatusBadRequest, "setup_token_invalid",
		"this setup link is invalid or has already been used"))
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
	creds, err := a.usablePasskeys(r.Context(), u.ID)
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
