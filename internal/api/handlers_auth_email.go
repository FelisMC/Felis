package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"felis.lolicon.best/internal/randid"
)

// otpPurposeLogin isolates login codes from onboarding codes.
const otpPurposeLogin = "login_email"

type loginEmailStartRequest struct {
	Email string `json:"email"`
}

func loginEmailCooldownKey(email string) string {
	return "login:email:" + strings.ToLower(email)
}

func (a *API) issueLoginEmailOTP(r *http.Request, u *StaffUser, expiresAt time.Time, releaseCooldown func()) error {
	code, err := newEmailOTP()
	if err != nil {
		return err
	}
	// Deliver to the stored address; lookup is case-insensitive.
	if err := a.Repo.AddLoginEmailOTP(r.Context(), randid.Hex(16), u.ID, u.Email, otpCodeHash(code), otpPurposeLogin, a.now(), expiresAt); err != nil {
		return err
	}
	return a.enqueueUnauthOTP(r, u, code, "auth.login_email.otp_sent", releaseCooldown, "login_email")
}

// handleLoginEmailStart preserves existing codes and returns the same 202 for unknown, locked and verified accounts.
func (a *API) handleLoginEmailStart(w http.ResponseWriter, r *http.Request) {
	if !a.requireLocalAuth(w, r) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req loginEmailStartRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	email := strings.TrimSpace(req.Email)
	if !looksLikeEmail(email) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "a valid email is required"))
		return
	}
	// Check the unauthenticated mail budget before resolving the address so every address receives the same 429.
	if err := a.checkUnauthMailBudget(r.Context()); err != nil {
		writeError(w, r, err)
		return
	}

	// Reserve atomically before sending; namespace the recipient key separately from onboarding.
	emailKey := loginEmailCooldownKey(email)
	lim := a.otpLimiter()
	emailAt, ok := lim.reserve(emailKey, otpResendCooldown)
	if !ok {
		writeJSON(w, http.StatusAccepted, map[string]any{"sent": true, "expires_at": emailAt.Add(otpTTL).UTC()})
		return
	}
	committed := false
	defer func() {
		if !committed {
			lim.release(emailKey, emailAt)
		}
	}()
	expiresAt := emailAt.Add(otpTTL)
	if err := a.takeUnauthSourceMail(r); err != nil {
		writeError(w, r, err)
		return
	}

	u, err := a.Repo.UserByEmail(r.Context(), email)
	if errors.Is(err, ErrNotFound) {
		// Keep the cooldown for unknown addresses to prevent enumeration through resend behavior.
		committed = true
		writeJSON(w, http.StatusAccepted, map[string]any{"sent": true, "expires_at": expiresAt.UTC()})
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	// Locked accounts receive the same 202 without email to prevent enumeration.
	devID, _ := a.knownDeviceID(r, u.ID)
	until, err := a.Repo.OTPLockedUntil(r.Context(), u.ID, otpPurposeLogin, devID, a.now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !until.IsZero() {
		committed = true
		writeJSON(w, http.StatusAccepted, map[string]any{"sent": true, "expires_at": expiresAt.UTC()})
		return
	}

	if err := a.issueLoginEmailOTP(r, u, expiresAt, func() { lim.release(emailKey, emailAt) }); err != nil {
		writeError(w, r, err)
		return
	}
	committed = true
	writeJSON(w, http.StatusAccepted, map[string]any{"sent": true, "expires_at": expiresAt.UTC()})
}

type loginEmailVerifyRequest struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

func (a *API) checkLoginEmailEligibility(w http.ResponseWriter, r *http.Request, u *StaffUser) (staff bool, ok bool) {
	// Staff with a passkey must use it; the check follows consumption so the response cannot reveal staff accounts.
	staff = staffRole(u.Role)
	if staff {
		creds, err := a.usablePasskeys(r.Context(), u.ID)
		if err != nil {
			writeError(w, r, err)
			return false, false
		}
		if hasVerifiedPasskey(creds) {
			a.authFailure(r, "login_email", "staff_passkey", u)
			writeError(w, r, newError(http.StatusForbidden, "staff_passkey",
				"this staff account has a passkey; sign in with it"))
			return false, false
		}
	}
	allowed, err := a.panelPortalAllowed(r.Context(), u.ID, u.Role)
	if err != nil {
		writeError(w, r, errAuthUnavailable)
		return false, false
	}
	if !allowed {
		a.authFailure(r, "login_email", "team_mode_staff_only", u)
		writeError(w, r, errTeamModeOnly)
		return false, false
	}
	return staff, true
}

// handleLoginEmailVerify returns a uniform invalid_code response and refuses staff with a passkey only after consuming valid proof.
func (a *API) handleLoginEmailVerify(w http.ResponseWriter, r *http.Request) {
	if !a.requireLocalAuth(w, r) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req loginEmailVerifyRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	email, code := strings.TrimSpace(req.Email), strings.TrimSpace(req.Code)
	if !looksLikeEmail(email) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "a valid email is required"))
		return
	}
	if code == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "code is required"))
		return
	}

	u, err := a.Repo.UserByEmail(r.Context(), email)
	if errors.Is(err, ErrNotFound) {
		a.authFailure(r, "login_email", "no_account", nil)
		writeError(w, r, newError(http.StatusBadRequest, "invalid_code", "email code is invalid or expired"))
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}

	// Consume before checking the role to prevent staff enumeration; login proof must not rewrite the account email.
	devID, _ := a.knownDeviceID(r, u.ID)
	switch err := a.Repo.ConsumeLoginEmailOTP(r.Context(), u.ID, otpPurposeLogin, devID, otpCodeHash(code), a.now()); {
	case errors.Is(err, ErrOTPInvalid), errors.Is(err, ErrOTPLocked), errors.Is(err, ErrOTPAccountLocked):
		a.noteOTPLock(r, err, u.ID, otpPurposeLogin, devID)
		a.authFailure(r, "login_email", otpFailureReason(err), u)
		writeError(w, r, newError(http.StatusBadRequest, "invalid_code", "email code is invalid or expired"))
		return
	case err != nil:
		writeError(w, r, err)
		return
	}

	// The mailed code is spent, so the next sign-in may request another one at once.
	a.otpLimiter().forget(loginEmailCooldownKey(email))
	staff, ok := a.checkLoginEmailEligibility(w, r, u)
	if !ok {
		return
	}
	if err := a.startCredentialSession(w, r, "login_email", u, SignInCredential{Email: u.Email}); err != nil {
		writeError(w, r, err)
		return
	}
	a.refundSignInMail(r, u.ID)
	a.auditAccount(r, u, "auth.login_email", "")
	if staff {
		a.notifyStaffEmailSignIn(r, u.Email)
	}
	writeJSON(w, http.StatusOK, map[string]any{"user_id": u.ID, "role": u.Role})
}
