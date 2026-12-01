package authfactor

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	argonTime    uint32 = 3
	argonMemory  uint32 = 64 * 1024
	argonThreads uint8  = 4
	argonKeyLen  uint32 = 32
	argonSaltLen        = 16

	MinPasswordRunes = 12
	MaxPasswordBytes = 128
)

var (
	ErrPasswordTooShort = errors.New("password must be at least 12 characters")
	ErrPasswordTooLong  = errors.New("password must be at most 128 bytes")
	ErrPasswordWeak     = errors.New("password must combine at least three of lowercase, uppercase, digits and symbols, and avoid common or account-derived words")
)

var weakPasswordStems = map[string]struct{}{
	"password":      {},
	"passw0rd":      {},
	"qwerty":        {},
	"admin":         {},
	"administrator": {},
	"felis":         {},
	"minecraft":     {},
	"owner":         {},
	"root":          {},
	"server":        {},
	"letmein":       {},
	"welcome":       {},
	"changeme":      {},
	"iloveyou":      {},
	"123456":        {},
}

func ValidateStrongPassword(password, username, email string) error {
	if utf8.RuneCountInString(password) < MinPasswordRunes {
		return ErrPasswordTooShort
	}
	if len(password) > MaxPasswordBytes {
		return ErrPasswordTooLong
	}
	if strings.TrimSpace(password) != password {
		return ErrPasswordWeak
	}
	var hasLower, hasUpper, hasDigit, hasSymbol bool
	for _, r := range password {
		switch {
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsDigit(r):
			hasDigit = true
		case unicode.IsPunct(r) || unicode.IsSymbol(r):
			hasSymbol = true
		}
	}
	classes := 0
	for _, ok := range []bool{hasLower, hasUpper, hasDigit, hasSymbol} {
		if ok {
			classes++
		}
	}
	if classes < 3 {
		return ErrPasswordWeak
	}
	lower := strings.ToLower(password)
	stem := strings.TrimRight(lower, "0123456789!@#$%^&*._-+=?")
	if _, blocked := weakPasswordStems[lower]; blocked {
		return ErrPasswordWeak
	}
	if _, blocked := weakPasswordStems[stem]; blocked {
		return ErrPasswordWeak
	}
	for _, token := range []string{username, strings.Split(email, "@")[0]} {
		t := strings.ToLower(strings.TrimSpace(token))
		if len(t) >= 3 && strings.Contains(lower, t) {
			return ErrPasswordWeak
		}
	}
	return nil
}

// HashPassword encodes an Argon2id PHC hash string using RFC 9106 parameters.
func HashPassword(password string) (string, error) {
	if len(password) > MaxPasswordBytes {
		return "", ErrPasswordTooLong
	}
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("authfactor: generate salt: %w", err)
	}
	sum := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		argonMemory,
		argonTime,
		argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(sum),
	), nil
}

// VerifyPassword checks password against an Argon2id PHC hash in constant time.
func VerifyPassword(password, encoded string) bool {
	if len(password) == 0 || len(password) > MaxPasswordBytes {
		return false
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	var mem, timeCost uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &timeCost, &threads); err != nil {
		return false
	}
	if mem < 8192 || mem > 256*1024 || timeCost < 1 || timeCost > 16 || threads < 1 || threads > 16 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 16 {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) != int(argonKeyLen) {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, timeCost, mem, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// DummyPasswordHash equalizes response latency when a login attempt targets a missing account.
var DummyPasswordHash = "$argon2id$v=19$m=65536,t=3,p=4$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
