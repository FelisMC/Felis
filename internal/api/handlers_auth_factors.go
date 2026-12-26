package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"felis.lolicon.best/internal/authfactor"
)

const (
	ownerPasswordFallbackSettingKey  = "owner_password_fallback"
	ownerPasswordFallbackEnabledVal  = "enabled"
	ownerPasswordFallbackDisabledVal = "disabled"

	factorMaxFailures              = 5
	factorLockoutWindow            = 10 * time.Minute
	factorAnonMaxAttempts          = 5
	factorAnonWindow               = 24 * time.Hour
	factorDeviceMaxAttempts        = 5
	factorDeviceWindow             = 10 * time.Minute
	factorDeviceAccountMaxAttempts = 15
	factorDeviceAccountWindow      = 24 * time.Hour
	factorMaxGateKeys              = 4096
	totpEnrollTTL                  = 10 * time.Minute
	argonMaxConcurrent             = 2 // 64 MiB each, held under the API container's memory limit
	argonAcquireTimeout            = 2 * time.Second

	// factorAttemptRetention must cover the longest factor window above; older attempt rows are pruned.
	factorAttemptRetention = 24 * time.Hour
)

var argonSem = make(chan struct{}, argonMaxConcurrent)

func acquireArgonSlot(ctx context.Context) (func(), bool) {
	return acquireSlot(ctx, argonSem, argonAcquireTimeout)
}

func acquireSlot(ctx context.Context, slots chan struct{}, wait time.Duration) (func(), bool) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, true
	case <-timer.C:
		return nil, false
	case <-ctx.Done():
		return nil, false
	}
}

// factorFailGate tracks per-account verification failures with a hard cap to prevent unbounded memory growth.
type factorFailGate struct {
	mu      sync.Mutex
	entries map[string][]time.Time
}

// reserve atomically consumes one attempt slot before verification so concurrent probes cannot bypass the cap.
func (g *factorFailGate) reserve(key string, now time.Time) (bool, time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.entries == nil {
		g.entries = make(map[string][]time.Time)
	}
	cutoff := now.Add(-factorLockoutWindow)
	if len(g.entries) >= factorMaxGateKeys {
		g.sweepLocked(cutoff)
	}
	kept := pruneTimes(g.entries[key], cutoff)
	if len(kept) >= factorMaxFailures {
		g.entries[key] = kept
		wait := kept[0].Add(factorLockoutWindow).Sub(now)
		if wait < time.Second {
			wait = time.Second
		}
		return false, wait
	}
	g.entries[key] = append(kept, now)
	return true, 0
}

func (g *factorFailGate) sweepLocked(cutoff time.Time) {
	for k, ts := range g.entries {
		kept := pruneTimes(ts, cutoff)
		if len(kept) == 0 {
			delete(g.entries, k)
		} else {
			g.entries[k] = kept
		}
	}
	for len(g.entries) >= factorMaxGateKeys {
		var oldestKey string
		var oldestAt time.Time
		for k, ts := range g.entries {
			last := ts[len(ts)-1]
			if oldestKey == "" || last.Before(oldestAt) {
				oldestKey, oldestAt = k, last
			}
		}
		if oldestKey == "" {
			break
		}
		delete(g.entries, oldestKey)
	}
}

func (g *factorFailGate) refund(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ts := g.entries[key]; len(ts) > 1 {
		g.entries[key] = ts[:len(ts)-1]
		return
	}
	delete(g.entries, key)
}

func (g *factorFailGate) clear(keys ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, k := range keys {
		delete(g.entries, k)
	}
}

func pruneTimes(ts []time.Time, cutoff time.Time) []time.Time {
	if len(ts) == 0 {
		return nil
	}
	out := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			out = append(out, t)
		}
	}
	return out
}

func (a *API) factorKey() ([]byte, bool) {
	if len(a.FactorSecretKey) == 32 {
		return a.FactorSecretKey, true
	}
	return nil, false
}

func (a *API) canDecryptTOTP() bool {
	if len(a.FactorSecretKey) == 32 {
		return true
	}
	for _, k := range a.LegacyFactorKeys {
		if len(k) == 32 {
			return true
		}
	}
	return false
}

func (a *API) decryptTOTPSecret(userID string, blob []byte) (string, error) {
	var lastErr error
	if len(a.FactorSecretKey) == 32 {
		secret, err := authfactor.DecryptSecret(a.FactorSecretKey, userID, blob)
		if err == nil {
			return secret, nil
		}
		lastErr = err
	}
	for _, k := range a.LegacyFactorKeys {
		if len(k) != 32 {
			continue
		}
		secret, err := authfactor.DecryptSecret(k, userID, blob)
		if err == nil {
			return secret, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		return "", errors.New("totp factor key unavailable")
	}
	return "", lastErr
}

// MigrateLegacyTOTPSecrets re-encrypts TOTP rows still wrapped under legacy service-token keys onto FactorSecretKey and lists the users whose rows no key opens.
func (a *API) MigrateLegacyTOTPSecrets(ctx context.Context) (migrated int, unreadable []string, err error) {
	if len(a.FactorSecretKey) != 32 || a.Repo == nil {
		return 0, nil, nil
	}
	records, err := a.Repo.ListAllTOTPRecords(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("list totp records: %w", err)
	}
	for _, rec := range records {
		if _, err := authfactor.DecryptSecret(a.FactorSecretKey, rec.UserID, rec.SecretEnc); err == nil {
			continue
		}
		plain, err := a.decryptTOTPSecret(rec.UserID, rec.SecretEnc)
		if err != nil {
			unreadable = append(unreadable, rec.UserID)
			continue
		}
		reenc, err := authfactor.EncryptSecret(a.FactorSecretKey, rec.UserID, plain)
		if err != nil {
			return migrated, unreadable, fmt.Errorf("re-encrypt totp record for user %s: %w", rec.UserID, err)
		}
		if err := a.Repo.UpdateTOTPSecretEnc(ctx, rec.UserID, reenc); err != nil {
			return migrated, unreadable, fmt.Errorf("save migrated totp record for user %s: %w", rec.UserID, err)
		}
		migrated++
	}
	return migrated, unreadable, nil
}

// opensTOTP reports whether a key this host holds opens the stored secret; one sealed under another host's key is no usable authenticator.
func (a *API) opensTOTP(userID string, blob []byte) bool {
	_, err := a.decryptTOTPSecret(userID, blob)
	return err == nil
}

func parseOwnerPasswordFallbackSetting(raw []byte) bool {
	var s string
	return json.Unmarshal(raw, &s) == nil && s == ownerPasswordFallbackEnabledVal
}

func encodeOwnerPasswordFallbackSetting(enabled bool) []byte {
	val := ownerPasswordFallbackDisabledVal
	if enabled {
		val = ownerPasswordFallbackEnabledVal
	}
	raw, _ := json.Marshal(val)
	return raw
}

func ownerPasswordFallbackEnabled(ctx context.Context, repo Repo) (bool, error) {
	raw, err := repo.GetSetting(ctx, ownerPasswordFallbackSettingKey)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return parseOwnerPasswordFallbackSetting(raw), nil
}

func (a *API) userHasConfirmedTOTP(ctx context.Context, userID string) (bool, error) {
	rec, err := a.Repo.GetTOTP(ctx, userID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !rec.Pending && a.opensTOTP(userID, rec.SecretEnc), nil
}

func (a *API) userHasOwnerPassword(ctx context.Context, userID, role string) (bool, error) {
	if !isOwnerRole(role) {
		return false, nil
	}
	enabled, err := ownerPasswordFallbackEnabled(ctx, a.Repo)
	if err != nil || !enabled {
		return false, err
	}
	hash, err := a.Repo.GetOwnerPasswordHash(ctx, userID)
	if err != nil {
		return false, err
	}
	return hash != "", nil
}

func (a *API) hasPasskeyOrTOTP(ctx context.Context, userID string) (bool, error) {
	creds, err := a.usablePasskeys(ctx, userID)
	if err != nil {
		return false, err
	}
	if hasVerifiedPasskey(creds) {
		return true, nil
	}
	return a.userHasConfirmedTOTP(ctx, userID)
}

// hasNonEmailSignInFactor counts a linked game account only for ordinary users, because staff cannot sign in with one.
func (a *API) hasNonEmailSignInFactor(ctx context.Context, userID, role string) (bool, error) {
	enrolled, err := a.hasPasskeyOrTOTP(ctx, userID)
	if err != nil || enrolled {
		return enrolled, err
	}
	if staffRole(role) {
		return a.userHasOwnerPassword(ctx, userID, role)
	}
	return a.Repo.IsLinked(ctx, userID)
}

func verifyPasswordWithSlot(ctx context.Context, password, hash string) (valid, busy bool) {
	release, ok := acquireArgonSlot(ctx)
	if !ok {
		return false, true
	}
	defer release()
	return authfactor.VerifyPassword(password, hash), false
}

func (a *API) userByLoginIdentifier(ctx context.Context, raw string) (*StaffUser, error) {
	ident := strings.TrimSpace(raw)
	if ident == "" {
		return nil, ErrNotFound
	}
	if strings.Contains(ident, "@") {
		u, err := a.Repo.UserByEmail(ctx, ident)
		if err == nil {
			return u, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	return a.Repo.UserByUsername(ctx, ident)
}

func (a *API) handleTOTPStatus(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	rec, err := a.Repo.GetTOTP(r.Context(), p.UserID)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "confirmed_at": nil})
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":      !rec.Pending && a.opensTOTP(p.UserID, rec.SecretEnc),
		"confirmed_at": rec.ConfirmedAt,
	})
}

func (a *API) handleTOTPEnrollBegin(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	key, ok := a.factorKey()
	if !ok {
		writeError(w, r, newError(http.StatusServiceUnavailable, "totp_unavailable", "TOTP enrollment is unavailable on this host"))
		return
	}
	secret := authfactor.GenerateTOTPSecret()
	enc, err := authfactor.EncryptSecret(key, p.UserID, secret)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.Repo.StageTOTP(r.Context(), p.UserID, enc, a.now()); err != nil {
		writeError(w, r, err)
		return
	}
	account := p.Email
	if account == "" {
		account = p.Username
	}
	issuer := "Felis"
	writeJSON(w, http.StatusOK, map[string]any{
		"secret":      secret,
		"otpauth_uri": authfactor.TOTPUri(issuer, account, secret),
		"issuer":      issuer,
		"account":     account,
	})
}

var errTOTPNotPending = newError(http.StatusBadRequest, "totp_not_pending", "no pending TOTP enrollment")

type totpCodeRequest struct {
	Code string `json:"code"`
}

func (a *API) handleTOTPEnrollFinish(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req totpCodeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	key, ok := a.factorKey()
	if !ok {
		writeError(w, r, newError(http.StatusServiceUnavailable, "totp_unavailable", "TOTP enrollment is unavailable on this host"))
		return
	}
	failKey := "totp-enroll:" + p.UserID
	if ok, wait := a.factorFails.reserve(failKey, a.now()); !ok {
		writeError(w, r, errTooManyAttempts(wait))
		return
	}
	rec, err := a.Repo.GetTOTP(r.Context(), p.UserID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		a.factorFails.refund(failKey)
		writeError(w, r, err)
		return
	}
	staged, since, ok := rec.enrolling()
	if !ok {
		writeError(w, r, errTOTPNotPending)
		return
	}
	if since.Add(totpEnrollTTL).Before(a.now()) {
		if rec.Pending {
			_ = a.Repo.DeleteTOTP(r.Context(), p.UserID)
		}
		writeError(w, r, newError(http.StatusBadRequest, "totp_enroll_expired", "pending TOTP enrollment expired; generate a new key"))
		return
	}
	secret, err := authfactor.DecryptSecret(key, p.UserID, staged)
	if err != nil {
		writeError(w, r, err)
		return
	}
	step, valid := authfactor.VerifyTOTP(secret, req.Code, a.now())
	if !valid {
		writeError(w, r, newError(http.StatusBadRequest, "invalid_totp_code", "invalid authenticator code"))
		return
	}
	var keep *KeptAccess
	if !rec.Pending && a.opensTOTP(p.UserID, rec.SecretEnc) {
		keep = new(a.keptAccess(r, p))
	}
	ended, err := a.Repo.ConfirmTOTP(r.Context(), p.UserID, staged, step, a.now(), keep)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, r, errTOTPNotPending)
		return
	case err != nil:
		a.factorFails.refund(failKey)
		writeError(w, r, err)
		return
	}
	a.factorFails.clear(failKey)
	countSecurityRevocations(ended)
	a.audit(r, "account.totp_enrolled", "")
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true})
}

func (a *API) handleTOTPDelete(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	ended, err := a.Repo.RemoveOwnTOTP(r.Context(), p.UserID, a.signInSupport(r.Context()), a.keptAccess(r, p))
	switch {
	case errors.Is(err, ErrLastLoginMethod):
		writeError(w, r, newError(http.StatusConflict, "last_auth_factor", "add another sign-in method before removing your authenticator app"))
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	countSecurityRevocations(ended)
	a.audit(r, "account.totp_removed", "")
	writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
}

func (a *API) signInSupport(ctx context.Context) SignInSupport {
	return SignInSupport{
		PasskeyDomain: a.passkeyDomain(),
		Passkeys:      a.Passkey != nil,
		Mail:          a.mailer(ctx) != nil,
		OpensTOTP:     a.opensTOTP,
	}
}

// signsInByPasskeyOrEmail reports whether a passkey, where passkeysWork, or an email code signs p in.
func (a *API) signsInByPasskeyOrEmail(ctx context.Context, p *Principal, passkeysWork bool) (bool, error) {
	if passkeysWork {
		creds, err := a.usablePasskeys(ctx, p.UserID)
		if err != nil {
			return false, err
		}
		if hasVerifiedPasskey(creds) {
			return true, nil
		}
	}
	return p.EmailVerified && a.mailer(ctx) != nil, nil
}

var errAuthBusy = newError(http.StatusTooManyRequests, "rate_limited", "authentication busy; retry shortly").retryAfter(2 * time.Second)

func errTooManyAttempts(wait time.Duration) error {
	return newError(http.StatusTooManyRequests, "rate_limited", "too many attempts; retry shortly").retryAfter(wait)
}

// chargeUnmatchedLogin spends the identifier's quota before a refusal, exactly as a wrong guess against a real account would.
func (a *API) chargeUnmatchedLogin(r *http.Request, identKey, prefix, ident string) error {
	admitted, wait, err := a.reserveAnonLoginAttempt(r.Context(), prefix, ident)
	if err != nil {
		a.returnLoginAttempt(r, identKey, factorAttempt{})
		return errAuthUnavailable
	}
	if !admitted {
		return errTooManyAttempts(wait)
	}
	return nil
}

// lockedOutWait answers a browser that used up its own attempts with the stored limit when that lasts longer, and tells the account holder.
func (a *API) lockedOutWait(r *http.Request, prefix, ident string, factor lockoutFactor, wait time.Duration) time.Duration {
	u, err := a.userByLoginIdentifier(r.Context(), ident)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return wait
	}
	stored, err := a.loginFactorWait(r, prefix, ident, u)
	if err != nil || stored == 0 {
		return wait
	}
	if u != nil && a.hasLoginFactor(r.Context(), u, factor) {
		a.notifyFactorLockout(r, u, factor)
	}
	return max(wait, stored)
}

func (a *API) hasLoginFactor(ctx context.Context, u *StaffUser, factor lockoutFactor) bool {
	switch factor {
	case lockoutTOTP:
		rec, err := a.Repo.GetTOTP(ctx, u.ID)
		return err == nil && !rec.Pending
	case lockoutPassword:
		hash, err := a.Repo.GetOwnerPasswordHash(ctx, u.ID)
		return err == nil && hash != ""
	default:
		return false
	}
}

type totpLoginRequest struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

var errTOTPLoginRefused = newError(http.StatusUnauthorized, "invalid_credentials", "invalid account or authenticator code")

func (a *API) handleTOTPLogin(w http.ResponseWriter, r *http.Request) {
	if !a.requireLocalAuth(w, r) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req totpLoginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	ident := strings.TrimSpace(req.Email)
	if ident == "" || strings.TrimSpace(req.Code) == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "account and code are required"))
		return
	}
	if len(ident) > maxEmailBytes {
		writeError(w, r, errTOTPLoginRefused)
		return
	}
	if !a.canDecryptTOTP() {
		writeError(w, r, newError(http.StatusServiceUnavailable, "totp_unavailable", "TOTP sign-in is unavailable on this host"))
		return
	}
	identKey := a.loginIdentGateKey(r, "totp-login", ident)
	if ok, wait := a.identFails.reserve(identKey, a.now()); !ok {
		writeError(w, r, errTooManyAttempts(a.lockedOutWait(r, "totp-login", ident, lockoutTOTP, wait)))
		return
	}
	refuse := func(reason string, u *StaffUser) {
		if err := a.chargeUnmatchedLogin(r, identKey, "totp-login", ident); err != nil {
			writeError(w, r, err)
			return
		}
		a.authFailure(r, "totp_login", reason, u)
		writeError(w, r, errTOTPLoginRefused)
	}
	u, err := a.userByLoginIdentifier(r.Context(), ident)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			refuse("bad_credentials", nil)
			return
		}
		a.returnLoginAttempt(r, identKey, factorAttempt{})
		writeError(w, r, err)
		return
	}
	rec, err := a.Repo.GetTOTP(r.Context(), u.ID)
	if errors.Is(err, ErrNotFound) || (err == nil && rec.Pending) {
		refuse("no_totp", u)
		return
	}
	if err != nil {
		a.returnLoginAttempt(r, identKey, factorAttempt{})
		writeError(w, r, err)
		return
	}
	attempt, err := a.reserveLoginFactorAttempt(r.Context(), r, "totp-login", ident, u.ID)
	if err != nil {
		a.returnLoginAttempt(r, identKey, attempt)
		writeError(w, r, errAuthUnavailable)
		return
	}
	if !attempt.admitted {
		a.notifyFactorLockout(r, u, lockoutTOTP)
		writeError(w, r, errTooManyAttempts(attempt.wait))
		return
	}
	secret, err := a.decryptTOTPSecret(u.ID, rec.SecretEnc)
	if err != nil {
		a.authFailure(r, "totp_login", "totp_unreadable", u)
		writeError(w, r, errTOTPLoginRefused)
		return
	}
	step, valid := authfactor.VerifyTOTP(secret, req.Code, a.now())
	if !valid {
		a.authFailure(r, "totp_login", "bad_code", u)
		writeError(w, r, errTOTPLoginRefused)
		return
	}
	allowed, err := a.panelPortalAllowed(r.Context(), u.ID, u.Role)
	if err != nil {
		a.returnLoginAttempt(r, identKey, attempt)
		writeError(w, r, errAuthUnavailable)
		return
	}
	if !allowed {
		a.authFailure(r, "totp_login", "team_mode_staff_only", u)
		writeError(w, r, errTeamModeOnly)
		return
	}
	consumed, err := a.Repo.ConsumeTOTPStep(r.Context(), u.ID, rec.SecretEnc, step)
	if err != nil {
		a.returnLoginAttempt(r, identKey, attempt)
		writeError(w, r, err)
		return
	}
	if !consumed {
		a.authFailure(r, "totp_login", "replayed_code", u)
		writeError(w, r, errTOTPLoginRefused)
		return
	}
	// Clear only the bucket this caller consumed so Owner logins never refresh an external attacker's daily anonymous quota.
	a.identFails.clear(identKey)
	a.completeLoginFactorAttempt(r.Context(), attempt)
	if err := a.startCredentialSession(w, r, "totp_login", u, SignInCredential{TOTPSecretEnc: rec.SecretEnc}); err != nil {
		writeError(w, r, err)
		return
	}
	a.auditAccount(r, u, "auth.totp_login", "")
	writeJSON(w, http.StatusOK, map[string]any{"user_id": u.ID, "role": u.Role})
}

func (a *API) handleOwnerPasswordStatus(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	enabled, err := a.userHasOwnerPassword(r.Context(), p.UserID, p.Role)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": enabled})
}

type ownerPasswordSetRequest struct {
	Password string `json:"password"`
}

func (a *API) handleOwnerPasswordSet(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if p.Role != "owner" {
		writeError(w, r, newError(http.StatusForbidden, "forbidden", "owner role required"))
		return
	}
	if !requireNoAPIKey(w, r, p) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req ownerPasswordSetRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if err := authfactor.ValidatePassword(req.Password); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "weak_password", "%s", err.Error()))
		return
	}
	release, ok := acquireArgonSlot(r.Context())
	if !ok {
		writeError(w, r, errAuthBusy)
		return
	}
	hash, err := authfactor.HashPassword(req.Password)
	release()
	if err != nil {
		writeError(w, r, err)
		return
	}
	ended, err := a.Repo.SetOwnerPasswordFallback(r.Context(), p.UserID, hash, a.keptAccess(r, p))
	if err != nil {
		writeError(w, r, err)
		return
	}
	countSecurityRevocations(ended)
	a.audit(r, "account.owner_password_enabled", "")
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true})
}

func (a *API) handleOwnerPasswordDisable(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if p.Role != "owner" {
		writeError(w, r, newError(http.StatusForbidden, "forbidden", "owner role required"))
		return
	}
	if !requireNoAPIKey(w, r, p) {
		return
	}
	ended, err := a.Repo.DisableOwnerPassword(r.Context(), p.UserID, a.signInSupport(r.Context()), a.keptAccess(r, p))
	switch {
	case errors.Is(err, ErrLastLoginMethod):
		writeError(w, r, newError(http.StatusConflict, "last_auth_factor", "enroll a passkey, authenticator app, or verified email before disabling password login"))
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	countSecurityRevocations(ended)
	a.audit(r, "account.owner_password_disabled", "")
	writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
}

type passwordLoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (a *API) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	if !a.requireLocalAuth(w, r) {
		return
	}
	enabled, err := ownerPasswordFallbackEnabled(r.Context(), a.Repo)
	if err != nil {
		log.Printf("api: read whether password sign-in is enabled (request_id=%s): %v", requestIDFromContext(r.Context()), err)
		writeError(w, r, errAuthUnavailable)
		return
	}
	if !enabled {
		writeError(w, r, newError(http.StatusForbidden, "password_login_disabled", "password sign-in is disabled"))
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req passwordLoginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	ident := strings.TrimSpace(req.Email)
	if ident == "" || req.Password == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "account and password are required"))
		return
	}
	if len(ident) > maxEmailBytes || len(req.Password) > authfactor.MaxPasswordBytes {
		writeError(w, r, newError(http.StatusUnauthorized, "invalid_credentials", "invalid account or password"))
		return
	}
	identKey := a.loginIdentGateKey(r, "pw-login", ident)
	if ok, wait := a.identFails.reserve(identKey, a.now()); !ok {
		writeError(w, r, errTooManyAttempts(a.lockedOutWait(r, "pw-login", ident, lockoutPassword, wait)))
		return
	}

	refuse := func(reason string, u *StaffUser) {
		if err := a.chargeUnmatchedLogin(r, identKey, "pw-login", ident); err != nil {
			writeError(w, r, err)
			return
		}
		if _, busy := verifyPasswordWithSlot(r.Context(), req.Password, authfactor.DummyPasswordHash); busy {
			a.returnLoginAttempt(r, identKey, factorAttempt{clear: anonLoginBucket("pw-login", ident)})
			writeError(w, r, errAuthBusy)
			return
		}
		a.authFailure(r, "password_login", reason, u)
		writeError(w, r, newError(http.StatusUnauthorized, "invalid_credentials", "invalid account or password"))
	}
	u, err := a.userByLoginIdentifier(r.Context(), ident)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			refuse("bad_credentials", nil)
			return
		}
		a.returnLoginAttempt(r, identKey, factorAttempt{})
		writeError(w, r, err)
		return
	}
	if !isOwnerRole(u.Role) {
		refuse("not_owner", u)
		return
	}
	hash, err := a.Repo.GetOwnerPasswordHash(r.Context(), u.ID)
	if err != nil {
		a.returnLoginAttempt(r, identKey, factorAttempt{})
		writeError(w, r, err)
		return
	}
	if hash == "" {
		refuse("bad_password", u)
		return
	}
	attempt, err := a.reserveLoginFactorAttempt(r.Context(), r, "pw-login", ident, u.ID)
	if err != nil {
		a.returnLoginAttempt(r, identKey, attempt)
		writeError(w, r, errAuthUnavailable)
		return
	}
	if !attempt.admitted {
		a.notifyFactorLockout(r, u, lockoutPassword)
		writeError(w, r, errTooManyAttempts(attempt.wait))
		return
	}
	valid, busy := verifyPasswordWithSlot(r.Context(), req.Password, hash)
	if busy {
		a.returnLoginAttempt(r, identKey, attempt)
		writeError(w, r, errAuthBusy)
		return
	}
	if !valid {
		a.authFailure(r, "password_login", "bad_password", u)
		writeError(w, r, newError(http.StatusUnauthorized, "invalid_credentials", "invalid account or password"))
		return
	}
	a.identFails.clear(identKey)
	a.completeLoginFactorAttempt(r.Context(), attempt)
	if err := a.startCredentialSession(w, r, "password_login", u, SignInCredential{OwnerPasswordHash: hash}); err != nil {
		writeError(w, r, err)
		return
	}
	a.auditAccount(r, u, "auth.password_login", "")
	writeJSON(w, http.StatusOK, map[string]any{"user_id": u.ID, "role": u.Role})
}
