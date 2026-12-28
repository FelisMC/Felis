package api

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"strings"
	"time"

	"felis.lolicon.best/internal/mail"
	"felis.lolicon.best/internal/metrics"
	"felis.lolicon.best/internal/randid"
)

const (
	otpTTL = 10 * time.Minute
	// otpMaxAttempts bounds guesses per code; VerifyEmailOTP enforces it atomically.
	otpMaxAttempts = 5
	// otpPurposeOnboard isolates address-verification codes from other OTP flows.
	otpPurposeOnboard = "onboard_email"
	otpCodeDigits     = 6
	otpCodeBound      = 1_000_000
	// otpResendCooldown applies per principal and recipient to bound mailbox flooding.
	otpResendCooldown = 60 * time.Second
	// otpFailureBudget applies per (user, purpose) across resends, which reset the per-code attempt count.
	otpFailureBudget = 10
	otpFailureWindow = 24 * time.Hour
	// otpLiveLoginCodes preserves recent codes so unauthenticated starts cannot invalidate a recipient's sign-in proof.
	otpLiveLoginCodes = 3
	// Per-account caps keep one account from draining the shared mail budget by rotating addresses.
	onboardMailHourMax = 5
	onboardMailDayMax  = 20
)

// OTPMailer is nil without a relay; OTP endpoints then return mail_unavailable before minting codes.
type OTPMailer interface {
	SendOTP(ctx context.Context, email, code string) error
}

// newEmailOTP uses uniform cryptographic sampling and zero-pads to otpCodeDigits.
func newEmailOTP() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(otpCodeBound))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", otpCodeDigits, n.Int64()), nil
}

func otpCodeHash(code string) string { return hashCookie(code) }

const maxEmailBytes = 254 // RFC 5321 path limit

// looksLikeEmail checks basic syntax; delivery proves that the address is usable.
func looksLikeEmail(s string) bool {
	if len(s) < 3 || len(s) > maxEmailBytes || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	at := strings.IndexByte(s, '@')
	if at <= 0 || at != strings.LastIndexByte(s, '@') || at == len(s)-1 {
		return false
	}
	domain := s[at+1:]
	dot := strings.IndexByte(domain, '.')
	return dot > 0 && dot < len(domain)-1
}

type emailOTPStartRequest struct {
	Email string `json:"email"`
}

var errOTPResendCooldown = newError(http.StatusTooManyRequests, "otp_resend_cooldown",
	"a code was sent recently; wait a moment before requesting another")

func otpResendRefusal(last, now time.Time) error {
	return errOTPResendCooldown.retryAfter(last.Add(otpResendCooldown).Sub(now))
}

// reserveOTPCooldown namespaces the resend cooldown by keyPrefix so ceremonies do not throttle each other.
func (a *API) reserveOTPCooldown(keyPrefix, userID, email string) (release func(), err error) {
	userKey, emailKey := keyPrefix+"user:"+userID, keyPrefix+"email:"+strings.ToLower(email)
	lim := a.otpLimiter()
	userAt, ok := lim.reserve(userKey, otpResendCooldown)
	if !ok {
		return nil, otpResendRefusal(userAt, a.now())
	}
	emailAt, ok := lim.reserve(emailKey, otpResendCooldown)
	if !ok {
		lim.release(userKey, userAt)
		return nil, otpResendRefusal(emailAt, a.now())
	}
	return func() {
		lim.release(userKey, userAt)
		lim.release(emailKey, emailAt)
	}, nil
}

func onboardMailHourKey(userID string) string { return "onboard-mail:" + userID }

func onboardMailDayKey(userID string) string { return "onboard-mail-day:" + userID }

func (a *API) reserveOnboardMail(ctx context.Context, userID string) (bool, time.Duration, error) {
	now := a.now()
	admitted, wait, err := a.Repo.ReserveFactorAttempt(ctx, onboardMailHourKey(userID), now, time.Hour, onboardMailHourMax)
	if err != nil || !admitted {
		return admitted, wait, err
	}
	admitted, wait, err = a.Repo.ReserveFactorAttempt(ctx, onboardMailDayKey(userID), now, 24*time.Hour, onboardMailDayMax)
	if err != nil || !admitted {
		a.refundMailAttempts(ctx, onboardMailHourKey(userID))
	}
	return admitted, wait, err
}

func (a *API) refundMailAttempts(ctx context.Context, keys ...string) {
	ctx, cancel := detachedCleanupCtx(ctx)
	defer cancel()
	for _, key := range keys {
		if err := a.Repo.RefundFactorAttempt(ctx, key); err != nil {
			log.Printf("api: refund mail attempt %s: %v", key, err)
		}
	}
}

// refundOnboardMail keeps slots spent on failures that an address can cause, so that one account cannot try addresses without limit.
func (a *API) refundOnboardMail(ctx context.Context, p *Principal, err error) {
	hour, day := onboardMailHourKey(p.UserID), onboardMailDayKey(p.UserID)
	if errors.Is(err, mail.ErrMessageFailed) {
		a.refundMailAttempts(ctx, hour)
		return
	}
	// Some relays refuse a wrong sender only at the recipient, and staff correct that during setup.
	if errors.Is(err, mail.ErrRecipientRefused) && !staffRole(p.Role) {
		return
	}
	a.refundMailAttempts(ctx, hour, day)
}

// issueEmailOTP stores the code after its delivery, so that a failed resend keeps the earlier code valid.
func (a *API) issueEmailOTP(ctx context.Context, userID, email, purpose string, expiresAt time.Time) error {
	code, err := newEmailOTP()
	if err != nil {
		return err
	}
	// A client that hangs up cannot abort the delivery and get its attempt back.
	if err := a.deliverOTP(context.WithoutCancel(ctx), email, code); err != nil {
		return err
	}
	ctx, cancel := detachedCleanupCtx(ctx)
	defer cancel()
	return a.Repo.CreateEmailOTP(ctx, randid.Hex(16), userID, email, otpCodeHash(code), purpose, expiresAt)
}

// handleEmailOTPStart supersedes the previous onboarding code and delivers it only by email.
func (a *API) handleEmailOTPStart(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	var req emailOTPStartRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	email := strings.TrimSpace(req.Email)
	if !looksLikeEmail(email) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_email", "a valid email is required"))
		return
	}
	// Check mail availability before requiring proof that depends on it.
	if err := a.checkMailBudget(r.Context()); err != nil {
		writeError(w, r, err)
		return
	}
	if !requireNoAPIKey(w, r, p) {
		return
	}
	until, err := a.Repo.OTPLockedUntil(r.Context(), p.UserID, otpPurposeOnboard, "", a.now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !until.IsZero() {
		writeOTPAccountLocked(w, r, until, a.now())
		return
	}
	release, err := a.reserveOTPCooldown("", p.UserID, email)
	if err != nil {
		writeError(w, r, err)
		return
	}
	committed := false
	defer func() {
		if !committed {
			release()
		}
	}()
	admitted, wait, err := a.reserveOnboardMail(r.Context(), p.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !admitted {
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited",
			"this account has requested too many verification emails; try again later").retryAfter(wait))
		return
	}

	expiresAt := a.now().Add(otpTTL)
	if err := a.issueEmailOTP(r.Context(), p.UserID, email, otpPurposeOnboard, expiresAt); err != nil {
		a.refundOnboardMail(r.Context(), p, err)
		writeError(w, r, err)
		return
	}
	committed = true
	a.audit(r, "account.email.otp_sent", "")
	writeJSON(w, http.StatusAccepted, map[string]any{"sent": true, "expires_at": expiresAt.UTC()})
}

type emailOTPVerifyRequest struct {
	Code string `json:"code"`
}

// handleEmailOTPVerify leaves the code live on email_taken so the caller can resolve the address conflict.
func (a *API) handleEmailOTPVerify(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if p == nil || p.APIKey != "" {
		writeError(w, r, newError(http.StatusForbidden, "session_required",
			"email verification requires a signed-in browser session"))
		return
	}
	var req emailOTPVerifyRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "code is required"))
		return
	}
	email, ended, err := a.Repo.VerifyEmailOTP(r.Context(), p.UserID, otpPurposeOnboard, otpCodeHash(code), a.now(), a.keptAccess(r, p))
	if isOTPRefusal(err) {
		a.authFailure(r, "onboard_email", otpFailureReason(err), nil)
	}
	var lock *OTPAccountLockedError
	switch {
	case errors.As(err, &lock):
		a.noteOTPLock(r, err, p.UserID, otpPurposeOnboard, "")
		writeOTPAccountLocked(w, r, lock.Until, a.now())
		return
	case errors.Is(err, ErrOTPLocked):
		writeError(w, r, newError(http.StatusTooManyRequests, "otp_locked",
			"too many incorrect attempts; request a new code"))
		return
	case errors.Is(err, ErrOTPInvalid):
		writeError(w, r, newError(http.StatusBadRequest, "invalid_code", "email code is invalid or expired"))
		return
	case errors.Is(err, ErrEmailTaken):
		writeError(w, r, newError(http.StatusConflict, "email_taken",
			"that email is already verified on another account; sign in with it or use another address"))
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	a.audit(r, "account.email.verified", "")
	// Changing a verified address retires sessions opened through the old address and notifies that mailbox.
	if p.EmailVerified && !strings.EqualFold(p.Email, email) {
		countSecurityRevocations(ended)
		a.notifyEmailChanged(r, p.Email, email)
	}
	writeJSON(w, http.StatusOK, map[string]any{"verified": true, "email": email})
}

const asyncMailMaxConcurrent = 16

func (a *API) mailSem() chan struct{} {
	a.asyncMailSemOnce.Do(func() {
		a.asyncMailSem = make(chan struct{}, asyncMailMaxConcurrent)
	})
	return a.asyncMailSem
}

// dispatchAsyncMail bounds background SMTP goroutines so request latency and external timeouts are decoupled from auth responses.
func (a *API) dispatchAsyncMail(fn func(context.Context)) bool {
	sem := a.mailSem()
	select {
	case sem <- struct{}{}:
	default:
		return false
	}
	a.asyncMailWG.Add(1)
	go func() {
		defer a.asyncMailWG.Done()
		defer func() { <-sem }()
		ctx, cancel := context.WithTimeout(context.Background(), mail.SendTimeout)
		defer cancel()
		fn(ctx)
	}()
	return true
}

// WaitAsyncMail drains in-flight background authentication emails for tests and graceful shutdown.
func (a *API) WaitAsyncMail() {
	a.asyncMailWG.Wait()
}

func (a *API) enqueueUnauthOTP(r *http.Request, u *StaffUser, code, auditAction string, releaseCooldown func(), flow string) error {
	ctx := r.Context()
	mailer := a.mailer(ctx)
	if mailer == nil {
		return errMailUnavailable()
	}
	if ok, wait := a.takeMail(mailAnonymousCode); !ok {
		metrics.MailTotal.WithLabelValues("otp", "throttled").Inc()
		log.Printf("api: OTP mail refused by the unauthenticated or the install-wide mail budget (request_id=%s)", requestIDFromContext(ctx))
		return errMailRateLimited(wait)
	}
	sentAudit := a.accountAuditEntry(r, u, auditAction, "")
	reqID := requestIDFromContext(ctx)
	email := u.Email
	dispatched := a.dispatchAsyncMail(func(bgCtx context.Context) {
		if err := mailer.SendOTP(bgCtx, email, code); err != nil {
			metrics.MailTotal.WithLabelValues("otp", "failed").Inc()
			log.Printf("api: %s OTP delivery failed (request_id=%s): %v", flow, reqID, err)
			releaseCooldown()
			return
		}
		metrics.MailTotal.WithLabelValues("otp", "sent").Inc()
		a.writeAudit(bgCtx, sentAudit)
	})
	if !dispatched {
		metrics.MailTotal.WithLabelValues("otp", "limited").Inc()
		log.Printf("api: %s OTP queue saturated (request_id=%s)", flow, reqID)
		releaseCooldown()
	}
	return nil
}

// deliverOTP spends the shared mail budget; codes must never appear in responses or logs.
func (a *API) deliverOTP(ctx context.Context, email, code string) error {
	mailer := a.mailer(ctx)
	if mailer == nil {
		return errMailUnavailable()
	}
	if ok, wait := a.takeMail(mailSignedInCode); !ok {
		metrics.MailTotal.WithLabelValues("otp", "throttled").Inc()
		log.Printf("api: OTP mail refused by the install-wide mail budget (request_id=%s)", requestIDFromContext(ctx))
		return errMailRateLimited(wait)
	}
	if err := mailer.SendOTP(ctx, email, code); err != nil {
		metrics.MailTotal.WithLabelValues("otp", "failed").Inc()
		// Keep relay diagnostics in logs because they may expose SMTP account details.
		log.Printf("api: OTP delivery failed (request_id=%s): %v", requestIDFromContext(ctx), err)
		return errors.Join(newError(http.StatusBadGateway, "mail_undeliverable",
			"the mail relay refused this message; ask the server operator to check the SMTP settings"), err)
	}
	metrics.MailTotal.WithLabelValues("otp", "sent").Inc()
	return nil
}

type setEmailRequest struct {
	Email string `json:"email"`
}

// handleSetEmail records an unverified address for setup before SMTP is configured.
func (a *API) handleSetEmail(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req setEmailRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	email := strings.TrimSpace(req.Email)
	if !looksLikeEmail(email) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_email", "a valid email is required"))
		return
	}
	if !requireNoAPIKey(w, r, p) {
		return
	}
	ended, err := a.Repo.ChangeOwnEmail(r.Context(), p.UserID, email, a.signInSupport(r.Context()), a.keptAccess(r, p))
	switch {
	case errors.Is(err, ErrLastLoginMethod):
		writeError(w, r, newError(http.StatusConflict, "last_auth_factor", "enroll another sign-in method before replacing your verified email"))
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	if p.EmailVerified {
		countSecurityRevocations(ended)
		a.notifyEmailChanged(r, p.Email, email)
	}
	a.audit(r, "account.email.set", "")
	writeJSON(w, http.StatusOK, map[string]any{"email": email})
}
