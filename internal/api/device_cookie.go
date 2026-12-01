package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"
)

const (
	deviceCookieName = "__Host-felis_device"
	deviceCookieTTL  = 180 * 24 * time.Hour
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

func (a *API) knownDeviceID(r *http.Request, userID string) (string, bool) {
	if r == nil || userID == "" {
		return "", false
	}
	c, err := r.Cookie(deviceCookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 4 || parts[0] != "v1" || parts[1] != userID || len(parts[2]) < 16 {
		return "", false
	}
	expected := signDeviceToken(a.deviceCookieSigningKey(), userID, parts[2])
	if !hmac.Equal([]byte(c.Value), []byte(expected)) {
		return "", false
	}
	return parts[2], true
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
	http.SetCookie(w, &http.Cookie{
		Name:     deviceCookieName,
		Value:    signDeviceToken(a.deviceCookieSigningKey(), userID, devID),
		Path:     "/",
		Expires:  a.now().Add(deviceCookieTTL),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *API) anyKnownDeviceID(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	c, err := r.Cookie(deviceCookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 4 || parts[0] != "v1" || parts[1] == "" || len(parts[2]) < 16 {
		return "", false
	}
	expected := signDeviceToken(a.deviceCookieSigningKey(), parts[1], parts[2])
	if !hmac.Equal([]byte(c.Value), []byte(expected)) {
		return "", false
	}
	return parts[2], true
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

func (a *API) loginAttemptBucket(r *http.Request, prefix, userID string) (bucket string, window time.Duration, maxAttempts int) {
	if devID, ok := a.knownDeviceID(r, userID); ok {
		return prefix + ":dev:" + userID + ":" + devID, factorDeviceWindow, factorDeviceMaxAttempts
	}
	return prefix + ":anon:" + userID, factorAnonWindow, factorAnonMaxAttempts
}
