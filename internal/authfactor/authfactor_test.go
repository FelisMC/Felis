package authfactor

import (
	"testing"
	"time"
)

func TestTOTPRoundTripAndAADBinding(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret: %v", err)
	}
	key := DeriveKey([]byte("unit-test-secret-material"))
	blob, err := EncryptSecret(key, "user-1", secret)
	if err != nil {
		t.Fatalf("EncryptSecret: %v", err)
	}
	got, err := DecryptSecret(key, "user-1", blob)
	if err != nil || got != secret {
		t.Fatalf("DecryptSecret = %q, %v; want %q", got, err, secret)
	}
	if _, err := DecryptSecret(key, "user-2", blob); err == nil {
		t.Fatal("expected AAD mismatch for different userID to fail")
	}

	now := time.Unix(1700000015, 0)
	code, err := TOTPCode(secret, now)
	if err != nil {
		t.Fatalf("TOTPCode: %v", err)
	}
	step, ok := VerifyTOTP(secret, code, now)
	if !ok || step != now.Unix()/30 {
		t.Fatalf("VerifyTOTP = (%d, %v), want (%d, true)", step, ok, now.Unix()/30)
	}
	if _, ok := VerifyTOTP(secret, "000000", now); ok && code != "000000" {
		t.Fatal("expected wrong TOTP code to fail")
	}
}

func TestPasswordPolicyAndArgon2id(t *testing.T) {
	if err := ValidateStrongPassword("short1A!", "owner", "owner@example.com"); err == nil {
		t.Fatal("expected short password to fail")
	}
	if err := ValidateStrongPassword("onlylowercaseletters", "owner", "owner@example.com"); err == nil {
		t.Fatal("expected low-diversity password to fail")
	}
	if err := ValidateStrongPassword("OwnerSuperPass123!", "owner", "owner@example.com"); err == nil {
		t.Fatal("expected username-derived password to fail")
	}
	for _, weak := range []string{"Password12345", "Felis@2026!!", "Minecraft999!", "Admin!202600", "Qwerty123456!"} {
		if err := ValidateStrongPassword(weak, "alice", "alice@example.com"); err == nil {
			t.Fatalf("expected weak stem password %q to fail", weak)
		}
	}
	valid := "Tr0ub4dor&Horse#2026"
	if err := ValidateStrongPassword(valid, "owner", "owner@example.com"); err != nil {
		t.Fatalf("ValidateStrongPassword(%q) unexpected err: %v", valid, err)
	}
	hash, err := HashPassword(valid)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !VerifyPassword(valid, hash) {
		t.Fatal("VerifyPassword returned false for valid password")
	}
	if VerifyPassword("WrongPassword123!", hash) {
		t.Fatal("VerifyPassword returned true for wrong password")
	}
}
