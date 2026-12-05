package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	factorReauthMaxAttempts        = 5
	factorReauthWindow             = 10 * time.Minute
	factorReauthDayMaxAttempts     = 15
	factorReauthDayWindow          = 24 * time.Hour
	factorMaxGateKeys              = 4096
	totpEnrollTTL                  = 10 * time.Minute
	argonMaxConcurrent             = 4
	argonAcquireTimeout            = 2 * time.Second

	// factorAttemptRetention must cover the longest factor window above; older attempt rows are pruned.
	factorAttemptRetention = 24 * time.Hour

	reauthFactorTOTP     = "totp"
	reauthFactorPassword = "password"
)

var argonSem = make(chan struct{}, argonMaxConcurrent)

func acquireArgonSlot(ctx context.Context) (func(), bool) {
	timer := time.NewTimer(argonAcquireTimeout)
	defer timer.Stop()
	select {
	case argonSem <- struct{}{}:
		return func() { <-argonSem }, true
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

// MigrateLegacyTOTPSecrets re-encrypts any TOTP rows still wrapped under legacy service-token keys onto the dedicated FactorSecretKey.
func (a *API) MigrateLegacyTOTPSecrets(ctx context.Context) (int, error) {
	if len(a.FactorSecretKey) != 32 || len(a.LegacyFactorKeys) == 0 || a.Repo == nil {
		return 0, nil
	}
	records, err := a.Repo.ListAllTOTPRecords(ctx)
	if err != nil {
		return 0, fmt.Errorf("list totp records: %w", err)
	}
	migrated := 0
	for _, rec := range records {
		if _, err := authfactor.DecryptSecret(a.FactorSecretKey, rec.UserID, rec.SecretEnc); err == nil {
			continue
		}
		var plain string
		var decrypted bool
		for _, lk := range a.LegacyFactorKeys {
			if len(lk) != 32 {
				continue
			}
			if s, err := authfactor.DecryptSecret(lk, rec.UserID, rec.SecretEnc); err == nil {
				plain = s
				decrypted = true
				break
			}
		}
		if !decrypted {
			return migrated, fmt.Errorf("totp record for user %s cannot be decrypted with primary or legacy factor keys", rec.UserID)
		}
		reenc, err := authfactor.EncryptSecret(a.FactorSecretKey, rec.UserID, plain)
		if err != nil {
			return migrated, fmt.Errorf("re-encrypt totp record for user %s: %w", rec.UserID, err)
		}
		if err := a.Repo.UpdateTOTPSecretEnc(ctx, rec.UserID, reenc); err != nil {
			return migrated, fmt.Errorf("save migrated totp record for user %s: %w", rec.UserID, err)
		}
		migrated++
	}
	return migrated, nil
}

func parseOwnerPasswordFallbackSetting(raw []byte) bool {
	if len(bytes.TrimSpace(raw)) == 0 {
		return false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s == ownerPasswordFallbackEnabledVal
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b
	}
	return false
}

func encodeOwnerPasswordFallbackSetting(enabled bool) []byte {
	val := ownerPasswordFallbackDisabledVal
	if enabled {
		val = ownerPasswordFallbackEnabledVal
	}
	raw, _ := json.Marshal(val)
	return raw
}

func ownerPasswordFallbackEnabled(ctx context.Context, repo Repo) bool {
	raw, err := repo.GetSetting(ctx, ownerPasswordFallbackSettingKey)
	if err != nil {
		return false
	}
	return parseOwnerPasswordFallbackSetting(raw)
}

func (a *API) userHasConfirmedTOTP(ctx context.Context, userID string) (bool, error) {
	rec, err := a.Repo.GetTOTP(ctx, userID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !rec.Pending, nil
}

func (a *API) userHasOwnerPassword(ctx context.Context, userID, role string) (bool, error) {
	if !isOwnerRole(role) || !ownerPasswordFallbackEnabled(ctx, a.Repo) {
		return false, nil
	}
	hash, err := a.Repo.GetOwnerPasswordHash(ctx, userID)
	if err != nil {
		return false, err
	}
	return hash != "", nil
}

func (a *API) hasNonEmailSignInFactor(ctx context.Context, userID, role string) (bool, error) {
	creds, err := a.Repo.PasskeyCredentialsForUser(ctx, userID)
	if err != nil {
		return false, err
	}
	if hasVerifiedPasskey(creds) {
		return true, nil
	}
	hasTOTP, err := a.userHasConfirmedTOTP(ctx, userID)
	if err != nil || hasTOTP {
		return hasTOTP, err
	}
	return a.userHasOwnerPassword(ctx, userID, role)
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
		"enabled":      !rec.Pending,
		"confirmed_at": rec.ConfirmedAt,
	})
}

func (a *API) handleTOTPEnrollBegin(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !a.requireReauth(w, r, p) {
		return
	}
	key, ok := a.factorKey()
	if !ok {
		writeError(w, r, newError(http.StatusServiceUnavailable, "totp_unavailable", "TOTP enrollment is unavailable on this host"))
		return
	}
	secret, err := authfactor.GenerateTOTPSecret()
	if err != nil {
		writeError(w, r, err)
		return
	}
	enc, err := authfactor.EncryptSecret(key, p.UserID, secret)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.Repo.UpsertPendingTOTP(r.Context(), p.UserID, enc, a.now()); err != nil {
		if errors.Is(err, ErrTOTPAlreadyEnabled) {
			writeError(w, r, newError(http.StatusConflict, "totp_already_enabled", "an authenticator app is already enabled; remove it first"))
			return
		}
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

type totpCodeRequest struct {
	Code string `json:"code"`
}

func (a *API) handleTOTPEnrollFinish(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !a.requireReauth(w, r, p) {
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
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited", "too many attempts; retry shortly").retryAfter(wait))
		return
	}
	rec, err := a.Repo.GetTOTP(r.Context(), p.UserID)
	if errors.Is(err, ErrNotFound) || (err == nil && !rec.Pending) {
		writeError(w, r, newError(http.StatusBadRequest, "totp_not_pending", "no pending TOTP enrollment"))
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	if rec.CreatedAt.Add(totpEnrollTTL).Before(a.now()) {
		_ = a.Repo.DeleteTOTP(r.Context(), p.UserID)
		writeError(w, r, newError(http.StatusBadRequest, "totp_enroll_expired", "pending TOTP enrollment expired; generate a new key"))
		return
	}
	secret, err := authfactor.DecryptSecret(key, p.UserID, rec.SecretEnc)
	if err != nil {
		writeError(w, r, err)
		return
	}
	step, valid := authfactor.VerifyTOTP(secret, req.Code, a.now())
	if !valid {
		writeError(w, r, newError(http.StatusBadRequest, "invalid_totp_code", "invalid authenticator code"))
		return
	}
	if err := a.Repo.ConfirmTOTP(r.Context(), p.UserID, step, a.now()); err != nil {
		writeError(w, r, err)
		return
	}
	a.factorFails.clear(failKey)
	a.markReauthQuietly(r)
	a.audit(r, "account.totp_enrolled", "")
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true})
}

func (a *API) handleTOTPDelete(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !a.requireReauth(w, r, p) {
		return
	}
	if staffRole(p.Role) && !p.EmailVerified {
		creds, err := a.Repo.PasskeyCredentialsForUser(r.Context(), p.UserID)
		if err != nil {
			writeError(w, r, err)
			return
		}
		hasAlt := hasVerifiedPasskey(creds)
		if !hasAlt {
			hasAlt, err = a.userHasOwnerPassword(r.Context(), p.UserID, p.Role)
			if err != nil {
				writeError(w, r, err)
				return
			}
		}
		if !hasAlt {
			writeError(w, r, newError(http.StatusConflict, "last_auth_factor", "add another sign-in method before removing your authenticator app"))
			return
		}
	}
	if err := a.Repo.DeleteTOTP(r.Context(), p.UserID); err != nil {
		writeError(w, r, err)
		return
	}
	a.revokeOtherSessionsAfter(r, "totp removal")
	a.audit(r, "account.totp_removed", "")
	writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
}

// refuseUnmatchedLogin spends the identifier's quota before refusing, exactly as a wrong guess against a real account would.
func (a *API) refuseUnmatchedLogin(w http.ResponseWriter, r *http.Request, prefix, ident string, refuse func()) {
	admitted, wait, err := a.reserveAnonLoginAttempt(r.Context(), prefix, ident)
	if err != nil {
		writeError(w, r, errAuthUnavailable)
		return
	}
	if !admitted {
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited", "too many attempts; retry shortly").retryAfter(wait))
		return
	}
	refuse()
}

type totpLoginRequest struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

func (a *API) handleTOTPLogin(w http.ResponseWriter, r *http.Request) {
	if !localAuthEnabled(r.Context(), a.Repo) {
		writeError(w, r, newError(http.StatusForbidden, "local_auth_disabled", "session login is disabled"))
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
	if !a.canDecryptTOTP() {
		writeError(w, r, newError(http.StatusServiceUnavailable, "totp_unavailable", "TOTP sign-in is unavailable on this host"))
		return
	}
	identKey := a.loginIdentGateKey(r, "totp-login", ident)
	if ok, wait := a.identFails.reserve(identKey, a.now()); !ok {
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited", "too many attempts; retry shortly").retryAfter(wait))
		return
	}
	refuse := func(reason string, u *StaffUser) {
		a.refuseUnmatchedLogin(w, r, "totp-login", ident, func() {
			a.authFailure(r, "totp_login", reason, u)
			writeError(w, r, newError(http.StatusUnauthorized, "invalid_credentials", "invalid account or authenticator code"))
		})
	}
	u, err := a.userByLoginIdentifier(r.Context(), ident)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			refuse("bad_credentials", nil)
			return
		}
		writeError(w, r, err)
		return
	}
	rec, err := a.Repo.GetTOTP(r.Context(), u.ID)
	if errors.Is(err, ErrNotFound) || (err == nil && rec.Pending) {
		refuse("no_totp", u)
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	uidBucket, knownDev, admitted, wait, err := a.reserveLoginFactorAttempt(r.Context(), r, "totp-login", ident, u.ID)
	if err != nil {
		writeError(w, r, errAuthUnavailable)
		return
	}
	if !admitted {
		a.notifyFactorLockout(r, u, "totp")
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited", "too many attempts; retry shortly").retryAfter(wait))
		return
	}
	secret, err := a.decryptTOTPSecret(u.ID, rec.SecretEnc)
	if err != nil {
		writeError(w, r, err)
		return
	}
	step, valid := authfactor.VerifyTOTP(secret, req.Code, a.now())
	if !valid {
		a.authFailure(r, "totp_login", "bad_code", u)
		writeError(w, r, newError(http.StatusUnauthorized, "invalid_credentials", "invalid account or authenticator code"))
		return
	}
	allowed, err := a.panelPortalAllowed(r.Context(), u.ID, u.Role)
	if err != nil {
		writeError(w, r, errAuthUnavailable)
		return
	}
	if !allowed {
		a.authFailure(r, "totp_login", "team_mode_staff_only", u)
		writeError(w, r, errTeamModeOnly)
		return
	}
	consumed, err := a.Repo.ConsumeTOTPStep(r.Context(), u.ID, step)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !consumed {
		a.authFailure(r, "totp_login", "replayed_code", u)
		writeError(w, r, newError(http.StatusUnauthorized, "invalid_credentials", "invalid account or authenticator code"))
		return
	}
	// Clear only the bucket this caller consumed so Owner logins never refresh an external attacker's daily anonymous quota.
	a.identFails.clear(identKey)
	a.completeLoginFactorAttempt(r.Context(), "totp-login", u.ID, uidBucket, knownDev)
	token, session, err := a.mintSession(r, u.ID, provenSignIn)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.Repo.CreateSession(r.Context(), session); err != nil {
		writeError(w, r, err)
		return
	}
	setSessionCookie(w, token, session.ExpiresAt)
	a.setDeviceCookie(w, r, u.ID)
	a.auditAccount(r, u, "auth.totp_login", "")
	writeJSON(w, http.StatusOK, map[string]any{"user_id": u.ID, "role": u.Role})
}

func (a *API) handleReauthTOTP(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireReauthSession(w, r, p) {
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
	if !a.canDecryptTOTP() {
		writeError(w, r, newError(http.StatusServiceUnavailable, "totp_unavailable", "TOTP reauth is unavailable on this host"))
		return
	}
	admitted, wait, err := a.reserveReauthAttempt(r.Context(), "totp-reauth", p.UserID)
	if err != nil {
		writeError(w, r, errAuthUnavailable)
		return
	}
	if !admitted {
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited", "too many attempts; retry shortly").retryAfter(wait))
		return
	}
	rec, err := a.Repo.GetTOTP(r.Context(), p.UserID)
	if errors.Is(err, ErrNotFound) || (err == nil && rec.Pending) {
		writeError(w, r, newError(http.StatusConflict, "no_totp", "no authenticator app enrolled"))
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	secret, err := a.decryptTOTPSecret(p.UserID, rec.SecretEnc)
	if err != nil {
		writeError(w, r, err)
		return
	}
	step, valid := authfactor.VerifyTOTP(secret, req.Code, a.now())
	if !valid {
		writeError(w, r, newError(http.StatusUnauthorized, "invalid_totp_code", "invalid authenticator code"))
		return
	}
	consumed, err := a.Repo.ConsumeTOTPStep(r.Context(), p.UserID, step)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !consumed {
		writeError(w, r, newError(http.StatusUnauthorized, "invalid_totp_code", "invalid authenticator code"))
		return
	}
	a.completeReauthAttempt(r.Context(), "totp-reauth", p.UserID)
	a.markReauth(w, r, p, reauthFactorTOTP)
}

// reserveReauthAttempt pairs the short reauth window with a daily per-account cap.
func (a *API) reserveReauthAttempt(ctx context.Context, prefix, userID string) (bool, time.Duration, error) {
	now := a.now()
	admitted, wait, err := a.Repo.ReserveFactorAttempt(ctx, prefix+":"+userID, now, factorReauthWindow, factorReauthMaxAttempts)
	if err != nil || !admitted {
		return admitted, wait, err
	}
	return a.Repo.ReserveFactorAttempt(ctx, prefix+"-day:"+userID, now, factorReauthDayWindow, factorReauthDayMaxAttempts)
}

func (a *API) completeReauthAttempt(ctx context.Context, prefix, userID string) {
	_ = a.Repo.ClearFactorAttempt(ctx, prefix+":"+userID)
	_ = a.Repo.RefundFactorAttempt(ctx, prefix+"-day:"+userID)
}

type reauthPasswordRequest struct {
	Password string `json:"password"`
}

func (a *API) handleReauthPassword(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if p.Role != "owner" {
		writeError(w, r, newError(http.StatusForbidden, "forbidden", "owner role required"))
		return
	}
	if !requireReauthSession(w, r, p) {
		return
	}
	if !ownerPasswordFallbackEnabled(r.Context(), a.Repo) {
		writeError(w, r, newError(http.StatusForbidden, "password_login_disabled", "password sign-in is disabled"))
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req reauthPasswordRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if req.Password == "" || len(req.Password) > authfactor.MaxPasswordBytes {
		writeError(w, r, newError(http.StatusUnauthorized, "invalid_credentials", "invalid password"))
		return
	}
	admitted, wait, err := a.reserveReauthAttempt(r.Context(), "pw-reauth", p.UserID)
	if err != nil {
		writeError(w, r, errAuthUnavailable)
		return
	}
	if !admitted {
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited", "too many attempts; retry shortly").retryAfter(wait))
		return
	}
	hash, err := a.Repo.GetOwnerPasswordHash(r.Context(), p.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if hash == "" {
		writeError(w, r, newError(http.StatusUnauthorized, "invalid_credentials", "invalid password"))
		return
	}
	valid, busy := verifyPasswordWithSlot(r.Context(), req.Password, hash)
	if busy {
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited", "authentication busy; retry shortly").retryAfter(2*time.Second))
		return
	}
	if !valid {
		writeError(w, r, newError(http.StatusUnauthorized, "invalid_credentials", "invalid password"))
		return
	}
	a.completeReauthAttempt(r.Context(), "pw-reauth", p.UserID)
	a.markReauth(w, r, p, reauthFactorPassword)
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
	Password        string `json:"password"`
	AcknowledgeRisk bool   `json:"acknowledge_risk"`
}

func (a *API) handleOwnerPasswordSet(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if p.Role != "owner" {
		writeError(w, r, newError(http.StatusForbidden, "forbidden", "owner role required"))
		return
	}
	if !a.requireReauth(w, r, p) {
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
	if !req.AcknowledgeRisk {
		writeError(w, r, newError(http.StatusBadRequest, "risk_acknowledgement_required", "explicit risk acknowledgement is required to enable password fallback"))
		return
	}
	if err := authfactor.ValidateStrongPassword(req.Password, p.Username, p.Email); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "weak_password", "%s", err.Error()))
		return
	}
	release, ok := acquireArgonSlot(r.Context())
	if !ok {
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited", "authentication busy; retry shortly").retryAfter(2*time.Second))
		return
	}
	hash, err := authfactor.HashPassword(req.Password)
	release()
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.Repo.SetOwnerPasswordFallback(r.Context(), p.UserID, hash, true); err != nil {
		writeError(w, r, err)
		return
	}
	a.revokeOtherSessionsAfter(r, "owner password enable")
	a.markReauthQuietly(r)
	a.audit(r, "account.owner_password_enabled", "")
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true})
}

func (a *API) handleOwnerPasswordDisable(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if p.Role != "owner" {
		writeError(w, r, newError(http.StatusForbidden, "forbidden", "owner role required"))
		return
	}
	if !a.requireReauth(w, r, p) {
		return
	}
	if !p.EmailVerified {
		creds, err := a.Repo.PasskeyCredentialsForUser(r.Context(), p.UserID)
		if err != nil {
			writeError(w, r, err)
			return
		}
		hasAlt := hasVerifiedPasskey(creds)
		if !hasAlt {
			hasAlt, err = a.userHasConfirmedTOTP(r.Context(), p.UserID)
			if err != nil {
				writeError(w, r, err)
				return
			}
		}
		if !hasAlt {
			writeError(w, r, newError(http.StatusConflict, "last_auth_factor", "enroll a passkey, authenticator app, or verified email before disabling password login"))
			return
		}
	}
	if err := a.Repo.SetOwnerPasswordFallback(r.Context(), p.UserID, "", false); err != nil {
		writeError(w, r, err)
		return
	}
	a.revokeOtherSessionsAfter(r, "owner password disable")
	a.audit(r, "account.owner_password_disabled", "")
	writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
}

type passwordLoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (a *API) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	if !localAuthEnabled(r.Context(), a.Repo) {
		writeError(w, r, newError(http.StatusForbidden, "local_auth_disabled", "session login is disabled"))
		return
	}
	// Hard default-closed gate: when Owner password fallback is not explicitly enabled, reject immediately.
	if !ownerPasswordFallbackEnabled(r.Context(), a.Repo) {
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
	if len(req.Password) > authfactor.MaxPasswordBytes {
		writeError(w, r, newError(http.StatusUnauthorized, "invalid_credentials", "invalid account or password"))
		return
	}
	identKey := a.loginIdentGateKey(r, "pw-login", ident)
	if ok, wait := a.identFails.reserve(identKey, a.now()); !ok {
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited", "too many attempts; retry shortly").retryAfter(wait))
		return
	}

	refuse := func(reason string, u *StaffUser) {
		a.refuseUnmatchedLogin(w, r, "pw-login", ident, func() {
			if _, busy := verifyPasswordWithSlot(r.Context(), req.Password, authfactor.DummyPasswordHash); busy {
				writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited", "authentication busy; retry shortly").retryAfter(2*time.Second))
				return
			}
			a.authFailure(r, "password_login", reason, u)
			writeError(w, r, newError(http.StatusUnauthorized, "invalid_credentials", "invalid account or password"))
		})
	}
	u, err := a.userByLoginIdentifier(r.Context(), ident)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			refuse("bad_credentials", nil)
			return
		}
		writeError(w, r, err)
		return
	}
	if !isOwnerRole(u.Role) {
		refuse("not_owner", u)
		return
	}
	hash, err := a.Repo.GetOwnerPasswordHash(r.Context(), u.ID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if hash == "" {
		refuse("bad_password", u)
		return
	}
	uidBucket, knownDev, admitted, wait, err := a.reserveLoginFactorAttempt(r.Context(), r, "pw-login", ident, u.ID)
	if err != nil {
		writeError(w, r, errAuthUnavailable)
		return
	}
	if !admitted {
		a.notifyFactorLockout(r, u, "password")
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited", "too many attempts; retry shortly").retryAfter(wait))
		return
	}
	valid, busy := verifyPasswordWithSlot(r.Context(), req.Password, hash)
	if busy {
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited", "authentication busy; retry shortly").retryAfter(2*time.Second))
		return
	}
	if !valid {
		a.authFailure(r, "password_login", "bad_password", u)
		writeError(w, r, newError(http.StatusUnauthorized, "invalid_credentials", "invalid account or password"))
		return
	}
	a.identFails.clear(identKey)
	a.completeLoginFactorAttempt(r.Context(), "pw-login", u.ID, uidBucket, knownDev)
	token, session, err := a.mintSession(r, u.ID, provenSignIn)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.Repo.CreateSession(r.Context(), session); err != nil {
		writeError(w, r, err)
		return
	}
	setSessionCookie(w, token, session.ExpiresAt)
	a.setDeviceCookie(w, r, u.ID)
	a.auditAccount(r, u, "auth.password_login", "")
	writeJSON(w, http.StatusOK, map[string]any{"user_id": u.ID, "role": u.Role})
}
