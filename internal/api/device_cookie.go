package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net/http"
	"strings"
	"time"
)

const (
	deviceCookieName         = "__Host-felis_device"
	deviceCookieTTL          = 180 * 24 * time.Hour
	maxTrustedDevicesPerUser = 10
)

func (a *API) deviceCookieSigningKey() []byte {
	if len(a.FactorSecretKey) >= 32 {
		sum := sha256.Sum256(append([]byte("felis-device-cookie-v1:"), a.FactorSecretKey...))
		return sum[:]
	}
	if tokens, ok := a.Internal.(CallerTokens); ok {
		for _, caller := range []Caller{CallerOps, CallerVelocity} {
			if tok := strings.TrimSpace(tokens[caller]); tok != "" {
				sum := sha256.Sum256([]byte("felis-device-cookie-v1:" + tok))
				return sum[:]
			}
		}
	}
	// Deterministic fallback only for unit tests with no configured secrets.
	sum := sha256.Sum256([]byte("felis-device-cookie-test"))
	return sum[:]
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

// trustedDevice reads a signed device cookie whose device is still trusted.
func (a *API) trustedDevice(r *http.Request) (userID, deviceID string, ok bool) {
	c, err := r.Cookie(deviceCookieName)
	if err != nil || c.Value == "" {
		return "", "", false
	}
	uid, devID, ok := parseSignedDeviceToken(c.Value, a.deviceCookieSigningKey())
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

func (a *API) setDeviceCookie(w http.ResponseWriter, r *http.Request, userID string) {
	if userID == "" {
		return
	}
	devID, ok := a.knownDeviceID(r, userID)
	if !ok {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return
		}
		devID = hex.EncodeToString(raw[:])
	}
	now := a.now()
	expires := now.Add(deviceCookieTTL)
	if err := a.Repo.UpsertTrustedDevice(r.Context(), userID, devID, now, expires, maxTrustedDevicesPerUser); err != nil {
		log.Printf("api: record trusted device (request_id=%s): %v", requestIDFromContext(r.Context()), err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     deviceCookieName,
		Value:    signDeviceToken(a.deviceCookieSigningKey(), userID, devID),
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *API) loginIdentGateKey(r *http.Request, prefix, ident string) string {
	low := strings.ToLower(ident)
	if _, devID, ok := a.trustedDevice(r); ok {
		return prefix + ":dev:" + devID + ":" + low
	}
	src := "unknown"
	if ip := a.clientIP(r); ip.IsValid() {
		src = sourceKey(ip)
	}
	return prefix + ":src:" + src + ":" + low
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

func (a *API) reserveLoginFactorAttempt(ctx context.Context, r *http.Request, prefix, ident, userID string) (factorAttempt, error) {
	now := a.now()
	if devID, ok := a.knownDeviceID(r, userID); ok {
		devBucket, acctBucket := prefix+":dev:"+userID+":"+devID, prefix+":dev-acct:"+userID
		admitted, wait, err := a.Repo.ReserveFactorAttempt(ctx, devBucket, now, factorDeviceWindow, factorDeviceMaxAttempts)
		if err != nil || !admitted {
			return factorAttempt{wait: wait}, err
		}
		admitted, wait, err = a.Repo.ReserveFactorAttempt(ctx, acctBucket, now, factorDeviceAccountWindow, factorDeviceAccountMaxAttempts)
		if err != nil || !admitted {
			return factorAttempt{wait: wait}, err
		}
		return factorAttempt{admitted: true, clear: devBucket, refund: acctBucket}, nil
	}
	admitted, wait, err := a.reserveAnonLoginAttempt(ctx, prefix, ident)
	return factorAttempt{admitted: admitted, wait: wait, clear: anonLoginBucket(prefix, ident)}, err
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

// clearLoginLockouts lifts the account's new-browser lockout, and the redeeming network's, once it has signed in through a setup link.
func (a *API) clearLoginLockouts(r *http.Request, u *StaffUser) {
	for _, prefix := range []string{"totp-login", "pw-login"} {
		for _, ident := range []string{u.Username, u.Email} {
			if ident == "" {
				continue
			}
			a.identFails.clear(a.loginIdentGateKey(r, prefix, ident))
			a.completeLoginFactorAttempt(r.Context(), factorAttempt{clear: anonLoginBucket(prefix, ident)})
		}
	}
}
