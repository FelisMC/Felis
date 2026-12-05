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

func (a *API) knownDeviceID(r *http.Request, userID string) (string, bool) {
	if r == nil || userID == "" || a.Repo == nil {
		return "", false
	}
	c, err := r.Cookie(deviceCookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	uid, devID, ok := parseSignedDeviceToken(c.Value, a.deviceCookieSigningKey())
	if !ok || uid != userID {
		return "", false
	}
	active, err := a.Repo.IsTrustedDeviceActive(r.Context(), userID, devID, a.now())
	if err != nil || !active {
		return "", false
	}
	return devID, true
}

func (a *API) setDeviceCookie(w http.ResponseWriter, r *http.Request, userID string) {
	if userID == "" || a.Repo == nil {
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

func (a *API) anyKnownDeviceID(r *http.Request) (string, bool) {
	if r == nil || a.Repo == nil {
		return "", false
	}
	c, err := r.Cookie(deviceCookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	uid, devID, ok := parseSignedDeviceToken(c.Value, a.deviceCookieSigningKey())
	if !ok {
		return "", false
	}
	active, err := a.Repo.IsTrustedDeviceActive(r.Context(), uid, devID, a.now())
	if err != nil || !active {
		return "", false
	}
	return devID, true
}

func (a *API) loginIdentGateKey(r *http.Request, prefix, ident string) string {
	low := strings.ToLower(ident)
	if devID, ok := a.anyKnownDeviceID(r); ok {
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

func (a *API) reserveLoginFactorAttempt(ctx context.Context, r *http.Request, prefix, ident, userID string) (bucket string, knownDevice, admitted bool, wait time.Duration, err error) {
	now := a.now()
	if devID, ok := a.knownDeviceID(r, userID); ok {
		devBucket := prefix + ":dev:" + userID + ":" + devID
		devAdmitted, devWait, devErr := a.Repo.ReserveFactorAttempt(ctx, devBucket, now, factorDeviceWindow, factorDeviceMaxAttempts)
		if devErr != nil || !devAdmitted {
			return "", true, devAdmitted, devWait, devErr
		}
		acctAdmitted, acctWait, acctErr := a.Repo.ReserveFactorAttempt(ctx, prefix+":dev-acct:"+userID, now, factorDeviceAccountWindow, factorDeviceAccountMaxAttempts)
		if acctErr != nil || !acctAdmitted {
			return "", true, acctAdmitted, acctWait, acctErr
		}
		return devBucket, true, true, 0, nil
	}
	anonAdmitted, anonWait, anonErr := a.reserveAnonLoginAttempt(ctx, prefix, ident)
	return anonLoginBucket(prefix, ident), false, anonAdmitted, anonWait, anonErr
}

func (a *API) completeLoginFactorAttempt(ctx context.Context, prefix, userID, bucket string, knownDevice bool) {
	if bucket != "" {
		_ = a.Repo.ClearFactorAttempt(ctx, bucket)
	}
	if knownDevice {
		_ = a.Repo.RefundFactorAttempt(ctx, prefix+":dev-acct:"+userID)
	}
}
