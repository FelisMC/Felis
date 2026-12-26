package api

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net/http"
	"strings"
	"time"

	"felis.lolicon.best/internal/randid"
)

const (
	deviceCookieName         = "__Host-felis_device"
	deviceCookieKeyLabel     = "felis-device-cookie-v1"
	deviceCookieTTL          = 180 * 24 * time.Hour
	maxTrustedDevicesPerUser = 10
)

// derivedKey turns the host's long-lived secret into one key per label; it is nil on a host without a secret.
func (a *API) derivedKey(label string) []byte {
	secret := string(a.FactorSecretKey)
	if tokens, ok := a.Internal.(CallerTokens); ok && secret == "" {
		secret = cmp.Or(strings.TrimSpace(tokens[CallerOps]), strings.TrimSpace(tokens[CallerVelocity]))
	}
	if secret == "" {
		return nil
	}
	key := sha256.Sum256([]byte(label + ":" + secret))
	return key[:]
}

func signDeviceToken(key []byte, userID, deviceID string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("v1:" + userID + ":" + deviceID))
	return "v1." + userID + "." + deviceID + "." + hex.EncodeToString(mac.Sum(nil))
}

func parseSignedDeviceToken(raw string, key []byte) (userID, deviceID string, ok bool) {
	parts := strings.Split(raw, ".")
	if len(parts) != 4 || parts[0] != "v1" || parts[1] == "" || len(parts[2]) < 16 {
		return "", "", false
	}
	expected := signDeviceToken(key, parts[1], parts[2])
	if !hmac.Equal([]byte(raw), []byte(expected)) {
		return "", "", false
	}
	return parts[1], parts[2], true
}

func (a *API) trustedDevice(r *http.Request) (userID, deviceID string, ok bool) {
	c, err := r.Cookie(deviceCookieName)
	if err != nil || c.Value == "" {
		return "", "", false
	}
	key := a.derivedKey(deviceCookieKeyLabel)
	if key == nil {
		return "", "", false
	}
	uid, devID, ok := parseSignedDeviceToken(c.Value, key)
	if !ok {
		return "", "", false
	}
	active, err := a.Repo.IsTrustedDeviceActive(r.Context(), uid, devID, a.now())
	if err != nil || !active {
		return "", "", false
	}
	return uid, devID, true
}

func (a *API) knownDeviceID(r *http.Request, userID string) (string, bool) {
	uid, devID, ok := a.trustedDevice(r)
	if !ok || uid != userID {
		return "", false
	}
	return devID, true
}

func (a *API) setDeviceCookie(w http.ResponseWriter, r *http.Request, userID, sessionHash string) {
	key := a.derivedKey(deviceCookieKeyLabel)
	if userID == "" || key == nil {
		return
	}
	devID, ok := a.knownDeviceID(r, userID)
	if !ok {
		devID = randid.Hex(16)
	}
	now := a.now()
	expires := now.Add(deviceCookieTTL)
	if err := a.Repo.UpsertTrustedDevice(r.Context(), userID, devID, sessionHash, now, expires, maxTrustedDevicesPerUser); err != nil {
		log.Printf("api: record trusted device (request_id=%s): %v", requestIDFromContext(r.Context()), err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     deviceCookieName,
		Value:    signDeviceToken(key, userID, devID),
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(deviceCookieTTL.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *API) loginIdentGateKey(r *http.Request, prefix, ident string) string {
	if _, devID, ok := a.trustedDevice(r); ok {
		return deviceIdentGateKey(prefix, devID, ident)
	}
	src := "unknown"
	if ip := a.clientIP(r); ip.IsValid() {
		src = sourceKey(ip)
	}
	return prefix + ":src:" + src + ":" + strings.ToLower(ident)
}

func deviceIdentGateKey(prefix, deviceID, ident string) string {
	return prefix + ":dev:" + deviceID + ":" + strings.ToLower(ident)
}

func deviceBucket(prefix, userID, deviceID string) string {
	return prefix + ":dev:" + userID + ":" + deviceID
}

func deviceAccountBucket(prefix, userID string) string {
	return prefix + ":dev-acct:" + userID
}

// anonLoginBucket counts per sign-in identifier, matched account or not, so its exhaustion never reveals whether an account exists.
func anonLoginBucket(prefix, ident string) string {
	return prefix + ":anon:" + strings.ToLower(strings.TrimSpace(ident))
}

func (a *API) reserveAnonLoginAttempt(ctx context.Context, prefix, ident string) (admitted bool, wait time.Duration, err error) {
	return a.Repo.ReserveFactorAttempt(ctx, anonLoginBucket(prefix, ident), a.now(), factorAnonWindow, factorAnonMaxAttempts)
}

// factorAttempt is a charged sign-in attempt; a success clears its bucket and refunds the device's account-wide charge.
type factorAttempt struct {
	admitted bool
	wait     time.Duration
	clear    string
	refund   string
}

// reserveLoginFactorAttempt returns the buckets already charged even with an error, for returnLoginAttempt.
func (a *API) reserveLoginFactorAttempt(ctx context.Context, r *http.Request, prefix, ident, userID string) (factorAttempt, error) {
	now := a.now()
	if devID, ok := a.knownDeviceID(r, userID); ok {
		devBucket, acctBucket := deviceBucket(prefix, userID, devID), deviceAccountBucket(prefix, userID)
		admitted, wait, err := a.Repo.ReserveFactorAttempt(ctx, devBucket, now, factorDeviceWindow, factorDeviceMaxAttempts)
		if err != nil || !admitted {
			return factorAttempt{wait: wait}, err
		}
		admitted, wait, err = a.Repo.ReserveFactorAttempt(ctx, acctBucket, now, factorDeviceAccountWindow, factorDeviceAccountMaxAttempts)
		if err != nil || !admitted {
			return factorAttempt{wait: wait, clear: devBucket}, err
		}
		return factorAttempt{admitted: true, clear: devBucket, refund: acctBucket}, nil
	}
	admitted, wait, err := a.reserveAnonLoginAttempt(ctx, prefix, ident)
	if err != nil {
		return factorAttempt{}, err
	}
	return factorAttempt{admitted: admitted, wait: wait, clear: anonLoginBucket(prefix, ident)}, nil
}

// loginFactorWait reports how long reserveLoginFactorAttempt would refuse; a nil u stands for an unknown account.
func (a *API) loginFactorWait(r *http.Request, prefix, ident string, u *StaffUser) (time.Duration, error) {
	ctx, now := r.Context(), a.now()
	var devID string
	var known bool
	if u != nil {
		devID, known = a.knownDeviceID(r, u.ID)
	}
	if !known {
		return a.Repo.FactorAttemptWait(ctx, anonLoginBucket(prefix, ident), now, factorAnonWindow, factorAnonMaxAttempts)
	}
	device, err := a.Repo.FactorAttemptWait(ctx, deviceBucket(prefix, u.ID, devID), now, factorDeviceWindow, factorDeviceMaxAttempts)
	if err != nil {
		return 0, err
	}
	account, err := a.Repo.FactorAttemptWait(ctx, deviceAccountBucket(prefix, u.ID), now, factorDeviceAccountWindow, factorDeviceAccountMaxAttempts)
	return max(device, account), err
}

// returnLoginAttempt gives back an attempt that ended without a verdict on the code or password.
func (a *API) returnLoginAttempt(r *http.Request, identKey string, attempt factorAttempt) {
	a.identFails.refund(identKey)
	ctx, cancel := detachedCleanupCtx(r.Context())
	defer cancel()
	for _, bucket := range []string{attempt.clear, attempt.refund} {
		if bucket == "" {
			continue
		}
		if err := a.Repo.RefundFactorAttempt(ctx, bucket); err != nil {
			log.Printf("api: refund sign-in attempt %s (request_id=%s): %v", bucket, requestIDFromContext(ctx), err)
		}
	}
}

func (a *API) completeLoginFactorAttempt(ctx context.Context, attempt factorAttempt) {
	if err := a.Repo.ClearFactorAttempt(ctx, attempt.clear); err != nil {
		log.Printf("api: clear sign-in attempts %s (request_id=%s): %v", attempt.clear, requestIDFromContext(ctx), err)
	}
	if attempt.refund == "" {
		return
	}
	if err := a.Repo.RefundFactorAttempt(ctx, attempt.refund); err != nil {
		log.Printf("api: refund sign-in attempt %s (request_id=%s): %v", attempt.refund, requestIDFromContext(ctx), err)
	}
}

// clearLoginLockouts lifts every lockout of the account and of the redeeming network after a sign-in through a setup link.
func (a *API) clearLoginLockouts(r *http.Request, u *StaffUser) {
	if err := a.Repo.ClearOTPFailures(r.Context(), u.ID); err != nil {
		log.Printf("api: clear mail code failures of %s (request_id=%s): %v", u.ID, requestIDFromContext(r.Context()), err)
	}
	for _, prefix := range []string{"totp-login", "pw-login"} {
		devices := a.clearDeviceLockouts(r.Context(), prefix, u.ID)
		for _, ident := range []string{u.Username, u.Email} {
			if ident == "" {
				continue
			}
			a.identFails.clear(a.loginIdentGateKey(r, prefix, ident))
			for _, devID := range devices {
				a.identFails.clear(deviceIdentGateKey(prefix, devID, ident))
			}
			a.completeLoginFactorAttempt(r.Context(), factorAttempt{clear: anonLoginBucket(prefix, ident)})
		}
	}
}

// clearDeviceLockouts resets the counters of the account's remembered browsers and returns the browsers that had one.
func (a *API) clearDeviceLockouts(ctx context.Context, prefix, userID string) []string {
	a.completeLoginFactorAttempt(ctx, factorAttempt{clear: deviceAccountBucket(prefix, userID)})
	bucketPrefix := deviceBucket(prefix, userID, "")
	keys, err := a.Repo.ClearFactorAttempts(ctx, bucketPrefix)
	if err != nil {
		log.Printf("api: clear sign-in attempts %s (request_id=%s): %v", bucketPrefix, requestIDFromContext(ctx), err)
	}
	devices := make([]string, 0, len(keys))
	for _, key := range keys {
		devices = append(devices, strings.TrimPrefix(key, bucketPrefix))
	}
	return devices
}
