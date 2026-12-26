package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"

	"felis.lolicon.best/internal/authfactor"
	"felis.lolicon.best/internal/randid"
)

// requireNoAPIKey refuses API keys for changes that only the signed-in account holder may make.
func requireNoAPIKey(w http.ResponseWriter, r *http.Request, p *Principal) bool {
	if p != nil && p.APIKey != "" {
		writeError(w, r, newError(http.StatusForbidden, "session_required",
			"this change needs a signed-in session; an API key cannot make it"))
		return false
	}
	return true
}

type stepUpPasskeyFinishRequest struct {
	Assertion json.RawMessage `json:"assertion"`
}

type stepUpOTPVerifyRequest struct {
	Code string `json:"code"`
}

// stepUpPasskeyUser must use the same credential set at begin and finish.
func stepUpPasskeyUser(p *Principal, creds []PasskeyCredential) PasskeyUser {
	name := p.Email
	if name == "" {
		name = p.UserID
	}
	return PasskeyUser{ID: p.UserID, Name: name, DisplayName: name, Credentials: creds}
}

// beginStepUpPasskey requires a configured Passkey verifier.
func (a *API) beginStepUpPasskey(w http.ResponseWriter, r *http.Request, p *Principal, purpose, noPasskey string) {
	creds, err := a.usablePasskeys(r.Context(), p.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if len(creds) == 0 {
		writeError(w, r, newError(http.StatusBadRequest, "no_passkey", "%s", noPasskey))
		return
	}
	options, sessionData, err := a.Passkey.BeginLogin(stepUpPasskeyUser(p, creds))
	if err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "passkey_login_failed",
			"could not start passkey confirmation"))
		return
	}
	id := randid.Hex(16)
	expiresAt := a.now().Add(passkeyChallengeTTL)
	if err := a.Repo.CreatePasskeyChallenge(r.Context(), id, p.UserID, purpose, sessionData, expiresAt); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, options)
}

// finishStepUpPasskey requires a verifier and assertion; false means the error response was written.
func (a *API) finishStepUpPasskey(w http.ResponseWriter, r *http.Request, p *Principal, purpose, door string, assertion json.RawMessage) bool {
	invalid := func() bool {
		writeError(w, r, newError(http.StatusBadRequest, "passkey_login_invalid",
			"passkey confirmation could not be completed; begin again"))
		return false
	}
	sessionData, err := a.Repo.ConsumePasskeyChallengeByUser(r.Context(), p.UserID, purpose, a.now())
	if err != nil {
		if errors.Is(err, ErrPasskeyChallengeInvalid) {
			a.authFailure(r, door, "challenge_invalid", nil)
			return invalid()
		}
		writeError(w, r, err)
		return false
	}
	creds, err := a.usablePasskeys(r.Context(), p.UserID)
	if err != nil {
		writeError(w, r, err)
		return false
	}
	va, err := a.Passkey.FinishLogin(stepUpPasskeyUser(p, creds), sessionData, bytes.NewReader(assertion))
	if err != nil {
		a.authFailure(r, door, "bad_assertion", nil)
		return invalid()
	}
	// Apply the login policy for user verification, clone detection and sign-count updates.
	if err := a.applyAssertion(r.Context(), va, creds); err != nil {
		if a.passkeyAssertionRejected(r, door, nil, va.CredentialID, err) {
			return invalid()
		}
		writeError(w, r, err)
		return false
	}
	return true
}

// verifyStepUpTOTP spends the code and counts misses per keyPrefix and account; false means the error response was written.
func (a *API) verifyStepUpTOTP(w http.ResponseWriter, r *http.Request, p *Principal, keyPrefix, door, code string) bool {
	rec, err := a.Repo.GetTOTP(r.Context(), p.UserID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		writeError(w, r, err)
		return false
	}
	secret, openErr := a.decryptTOTPSecret(p.UserID, rec.SecretEnc)
	if err != nil || rec.Pending || openErr != nil {
		writeError(w, r, newError(http.StatusConflict, "no_step_up_factor", "no authenticator that works on this host is set up for this account"))
		return false
	}
	failKey := keyPrefix + ":" + p.UserID
	if ok, wait := a.factorFails.reserve(failKey, a.now()); !ok {
		writeError(w, r, errTooManyAttempts(wait))
		return false
	}
	refuse := func(reason string) bool {
		a.authFailure(r, door, reason, nil)
		writeError(w, r, newError(http.StatusBadRequest, "invalid_totp_code", "invalid authenticator code"))
		return false
	}
	step, valid := authfactor.VerifyTOTP(secret, code, a.now())
	if !valid {
		return refuse("bad_code")
	}
	unused, err := a.Repo.ConsumeTOTPStep(r.Context(), p.UserID, rec.SecretEnc, step)
	if err != nil {
		a.factorFails.refund(failKey)
		writeError(w, r, err)
		return false
	}
	if !unused {
		return refuse("replayed_code")
	}
	a.factorFails.clear(failKey)
	return true
}

// startStepUpOTP namespaces resend cooldowns by keyPrefix so ceremonies do not throttle each other.
func (a *API) startStepUpOTP(w http.ResponseWriter, r *http.Request, p *Principal, purpose, keyPrefix, auditAction string) {
	if err := a.checkMailBudget(r.Context()); err != nil {
		writeError(w, r, err)
		return
	}
	until, err := a.Repo.OTPLockedUntil(r.Context(), p.UserID, purpose, "", a.now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !until.IsZero() {
		writeOTPAccountLocked(w, r, until, a.now())
		return
	}
	release, ok := a.reserveOTPCooldown(keyPrefix, p.UserID, p.Email)
	if !ok {
		writeError(w, r, errOTPResendCooldown)
		return
	}
	expiresAt := a.now().Add(otpTTL)
	if err := a.issueEmailOTP(r.Context(), p.UserID, p.Email, purpose, expiresAt); err != nil {
		release()
		writeError(w, r, err)
		return
	}
	a.audit(r, auditAction, "")
	writeJSON(w, http.StatusAccepted, map[string]any{"sent": true, "expires_at": expiresAt.UTC()})
}

// verifyStepUpOTP consumes proof without changing the account address; false means the error response was written.
func (a *API) verifyStepUpOTP(w http.ResponseWriter, r *http.Request, p *Principal, purpose, door, code string) bool {
	var lock *OTPAccountLockedError
	err := a.Repo.ConsumeLoginEmailOTP(r.Context(), p.UserID, purpose, "", otpCodeHash(code), a.now())
	if isOTPRefusal(err) {
		a.authFailure(r, door, otpFailureReason(err), nil)
	}
	switch {
	case errors.As(err, &lock):
		a.noteOTPLock(r, err, p.UserID, purpose, "")
		writeOTPAccountLocked(w, r, lock.Until, a.now())
		return false
	case errors.Is(err, ErrOTPLocked):
		writeError(w, r, newError(http.StatusTooManyRequests, "otp_locked",
			"too many incorrect attempts; request a new code"))
		return false
	case errors.Is(err, ErrOTPInvalid):
		writeError(w, r, newError(http.StatusBadRequest, "invalid_code", "email code is invalid or expired"))
		return false
	case err != nil:
		writeError(w, r, err)
		return false
	}
	return true
}
