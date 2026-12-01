// Package authfactor implements RFC 6238 TOTP and Argon2id fallback password verification.
package authfactor

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	totpSecretBytes = 20
	totpPeriodSec   = 30
	totpDigits      = 6
	totpSkewSteps   = 1
	totpAADPrefix   = "felis-totp-v1:"
)

var (
	ErrInvalidKey        = errors.New("authfactor: encryption key must be 32 bytes")
	ErrInvalidCiphertext = errors.New("authfactor: invalid ciphertext")
)

// DeriveKey derives a 32-byte AES-256 key from external key material using a fixed domain separator.
func DeriveKey(material []byte) []byte {
	h := sha256.New()
	h.Write([]byte("felis-authfactor-key-v1:"))
	h.Write(material)
	return h.Sum(nil)
}

// GenerateTOTPSecret returns 160 bits of random secret encoded as unpadded uppercase Base32.
func GenerateTOTPSecret() (string, error) {
	raw := make([]byte, totpSecretBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("authfactor: generate totp secret: %w", err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw), nil
}

// TOTPUri builds an otpauth://totp URI compatible with standard authenticator apps.
func TOTPUri(issuer, account, secret string) string {
	label := url.PathEscape(issuer + ":" + account)
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// EncryptSecret seals a TOTP secret with AES-256-GCM bound to userID as AAD.
func EncryptSecret(key []byte, userID, secret string) ([]byte, error) {
	if len(key) != 32 {
		return nil, ErrInvalidKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	aad := []byte(totpAADPrefix + userID)
	return gcm.Seal(nonce, nonce, []byte(secret), aad), nil
}

// DecryptSecret opens an AES-256-GCM sealed TOTP secret bound to userID.
func DecryptSecret(key []byte, userID string, blob []byte) (string, error) {
	if len(key) != 32 {
		return "", ErrInvalidKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(blob) < gcm.NonceSize()+gcm.Overhead() {
		return "", ErrInvalidCiphertext
	}
	nonce := blob[:gcm.NonceSize()]
	ct := blob[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ct, []byte(totpAADPrefix+userID))
	if err != nil {
		return "", ErrInvalidCiphertext
	}
	return string(plain), nil
}

// VerifyTOTP checks a 6-digit RFC 6238 code within +-1 time step and returns the matched step for replay tracking.
func VerifyTOTP(secret, code string, now time.Time) (int64, bool) {
	normalized := strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(normalized) != totpDigits {
		return 0, false
	}
	for i := 0; i < len(normalized); i++ {
		if normalized[i] < '0' || normalized[i] > '9' {
			return 0, false
		}
	}
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil || len(raw) == 0 {
		return 0, false
	}
	baseStep := now.Unix() / totpPeriodSec
	var matchedStep int64
	matched := false
	for delta := int64(-totpSkewSteps); delta <= totpSkewSteps; delta++ {
		step := baseStep + delta
		if step < 0 {
			continue
		}
		candidate := totpCodeAt(raw, uint64(step))
		if subtle.ConstantTimeCompare([]byte(normalized), []byte(candidate)) == 1 {
			matchedStep = step
			matched = true
		}
	}
	return matchedStep, matched
}

// TOTPCode computes the 6-digit RFC 6238 code at a given timestamp.
func TOTPCode(secret string, at time.Time) (string, error) {
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil || len(raw) == 0 {
		return "", errors.New("authfactor: invalid base32 secret")
	}
	return totpCodeAt(raw, uint64(at.Unix()/totpPeriodSec)), nil
}

func totpCodeAt(key []byte, step uint64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], step)
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	binCode := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	return fmt.Sprintf("%06d", binCode%1_000_000)
}
