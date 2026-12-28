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
	// NotStaff gives up the unconfirmed staff link of the player who received the code.
	NotStaff bool `json:"not_staff"`
}

// handleBindRedeem permits returning-player login but never mints staff sessions; in team mode only accounts with server access get a session, and others are linked only where the entry policy requires it.
func (a *API) handleBindRedeem(w http.ResponseWriter, r *http.Request) {
	if !a.requireLocalAuth(w, r) {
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
	bound, err := a.Repo.RedeemPlayerBindCode(r.Context(), newUserID, code, body.NotStaff, a.now())
	switch {
	case errors.Is(err, ErrPlayerNotLinked):
		a.authFailure(r, "bind_redeem", "team_mode_staff_only", nil)
		writeError(w, r, errTeamModeOnly)
		return
	case errors.Is(err, ErrStaffLinkUnproven):
		a.authFailure(r, "bind_redeem", "staff_link_unconfirmed", nil)
		writeError(w, r, newError(http.StatusConflict, "staff_link_unconfirmed",
			"a staff account linked that Minecraft account without an in-game code; staff enter the code on their account page, anyone else repeats the request with not_staff"))
		return
	case errors.Is(err, ErrCodeLinkOnly):
		a.authFailure(r, "bind_redeem", "code_cannot_sign_in", nil)
		writeError(w, r, newError(http.StatusForbidden, "code_cannot_sign_in",
			"this code comes from a server outside the platform and signs in to no existing account; get a code in the login space or on a platform server"))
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
	a.savePlayerName(r.Context(), bound.MCUUID)
	allowed, err := a.panelPortalAllowed(r.Context(), bound.UserID, string(RoleUser))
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
		if err := a.startSession(w, r, bound.UserID, bindCodeSignIn); err != nil {
			writeError(w, r, err)
			return
		}
	}
	entry := AuditEntry{Actor: "mc:" + bound.MCUUID, ActorUserID: bound.UserID, Action: "account.bind_redeem"}
	if bound.ReplacedStaffID != "" {
		entry.Payload = auditPayload(map[string]any{"replaced_staff_user_id": bound.ReplacedStaffID})
	}
	a.auditEntry(r, entry)
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": bound.UserID, "linked": true, "mc_uuid": bound.MCUUID, "auth_source": bound.AuthSource, "signed_in": allowed,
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
