package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"felis.lolicon.best/internal/randid"
)

// Bind codes can create player sessions only when the internal caller minted them from an authenticated in-game UUID.

type bindRedeemRequest struct {
	Code string `json:"code"`
}

// handleBindRedeem permits returning-player login but never mints staff sessions; in team mode only accounts with server access get a session, and others are linked only where the entry policy requires it.
func (a *API) handleBindRedeem(w http.ResponseWriter, r *http.Request) {
	if !localAuthEnabled(r.Context(), a.Repo) {
		writeError(w, r, newError(http.StatusForbidden, "local_auth_disabled",
			"session login is disabled"))
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var body bindRedeemRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	code := strings.ToUpper(strings.TrimSpace(body.Code))
	if code == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "code is required"))
		return
	}

	team, linkRequired, err := a.teamLinkRequired(r.Context())
	if err != nil {
		writeError(w, r, errAuthUnavailable)
		return
	}
	newUserID := randid.Hex(16)
	if team && !linkRequired {
		newUserID = ""
	}
	userID, mcUUID, authSource, err := a.Repo.RedeemPlayerBindCode(r.Context(), newUserID, code, a.now())
	switch {
	case errors.Is(err, ErrPlayerNotLinked):
		a.authFailure(r, "bind_redeem", "team_mode_staff_only", nil)
		writeError(w, r, errTeamModeOnly)
		return
	case errors.Is(err, ErrLinkCodeInvalid):
		a.authFailure(r, "bind_redeem", "bad_code", nil)
		writeError(w, r, newError(http.StatusBadRequest, "invalid_code", "bind code is invalid or expired"))
		return
	case errors.Is(err, ErrPlayerBindForbidden):
		a.authFailure(r, "bind_redeem", "staff_account", nil)
		writeError(w, r, newError(http.StatusForbidden, "staff_account",
			"that Minecraft account belongs to staff; sign in at the operator console"))
		return
	case errors.Is(err, ErrPlayerAccountRetired):
		a.authFailure(r, "bind_redeem", "account_retired", nil)
		// Disabled accounts cannot sign in; the code remains usable within its TTL if the account is re-enabled.
		writeError(w, r, newError(http.StatusForbidden, "account_retired",
			"this Minecraft account's Felis account is disabled or deleted; contact the operator"))
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	allowed, err := a.panelPortalAllowed(r.Context(), userID, string(RoleUser))
	if err != nil {
		writeError(w, r, errAuthUnavailable)
		return
	}
	if !allowed && !linkRequired {
		a.authFailure(r, "bind_redeem", "team_mode_staff_only", nil)
		writeError(w, r, errTeamModeOnly)
		return
	}
	if allowed {
		if err := a.startSession(w, r, userID, bindCodeSignIn); err != nil {
			writeError(w, r, err)
			return
		}
	}
	a.auditEntry(r, AuditEntry{Actor: "mc:" + mcUUID, ActorUserID: userID, Action: "account.bind_redeem"})
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": userID, "linked": true, "mc_uuid": mcUUID, "auth_source": authSource, "signed_in": allowed,
	})
}

// teamLinkRequired reports whether the platform runs in team mode and whether its players must then still link an account before they can play.
func (a *API) teamLinkRequired(ctx context.Context) (team, linkRequired bool, err error) {
	if a.Nano {
		return false, false, nil
	}
	mode, err := a.effectiveMode(ctx)
	if err != nil || mode != ModeTeam {
		return false, false, err
	}
	policy, _, err := a.readEntryPolicyForMode(ctx, true)
	return true, policy.RequireAccountLink, err
}
