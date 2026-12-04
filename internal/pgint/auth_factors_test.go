//go:build pgint

package pgint

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"felis.lolicon.best/internal/api"
)

func TestOwnerPasswordFallbackPGAndPasskeyDelete(t *testing.T) {
	ctx := context.Background()
	o1 := newUser(t, "owner", "pw-o1")
	o2 := newUser(t, "owner", "pw-o2")
	pkID := "pk-" + suffix(t)
	if err := repo.CreatePasskeyCredential(ctx, api.PasskeyCredential{
		ID: pkID, UserID: o1.ID, CredentialID: "cred-" + suffix(t), PublicKey: "pk-pub",
		UserVerified: true, CreatedAt: mustNow(),
	}); err != nil {
		t.Fatalf("CreatePasskeyCredential: %v", err)
	}

	if err := repo.SetOwnerPasswordFallback(ctx, o1.ID, "hash-1", true); err != nil {
		t.Fatalf("SetOwnerPasswordFallback(o1, enable): %v", err)
	}
	raw, err := repo.GetSetting(ctx, "owner_password_fallback")
	if err != nil {
		t.Fatalf("GetSetting(owner_password_fallback): %v", err)
	}
	if !json.Valid(raw) {
		t.Fatalf("owner_password_fallback is not valid JSON: %q", string(raw))
	}
	var flag string
	if err := json.Unmarshal(raw, &flag); err != nil || flag != "enabled" {
		t.Fatalf("owner_password_fallback = %q (%v), want \"enabled\"", string(raw), err)
	}

	// Passkey deletion must query platform_settings (not settings) and allow delete while fallback password is enabled.
	if err := repo.DeletePasskeyCredential(ctx, o1.ID, pkID); err != nil {
		t.Fatalf("DeletePasskeyCredential with owner fallback enabled = %v, want nil", err)
	}

	// Second owner also enables fallback password; disabling o1 leaves global flag enabled and wipes o1 hash.
	if err := repo.SetOwnerPasswordFallback(ctx, o2.ID, "hash-2", true); err != nil {
		t.Fatalf("SetOwnerPasswordFallback(o2, enable): %v", err)
	}
	if err := repo.SetOwnerPasswordFallback(ctx, o1.ID, "", false); err != nil {
		t.Fatalf("SetOwnerPasswordFallback(o1, disable): %v", err)
	}
	h1, err := repo.GetOwnerPasswordHash(ctx, o1.ID)
	if err != nil || h1 != "" {
		t.Fatalf("o1 hash after disable = %q (%v), want empty", h1, err)
	}
	raw, err = repo.GetSetting(ctx, "owner_password_fallback")
	if err != nil {
		t.Fatalf("GetSetting after o1 disable: %v", err)
	}
	_ = json.Unmarshal(raw, &flag)
	if flag != "enabled" {
		t.Fatalf("flag with active o2 hash = %q, want enabled", flag)
	}

	// Disabling the last owner with a password clears the global setting cleanly.
	if err := repo.SetOwnerPasswordFallback(ctx, o2.ID, "", false); err != nil {
		t.Fatalf("SetOwnerPasswordFallback(o2, disable): %v", err)
	}
	raw, err = repo.GetSetting(ctx, "owner_password_fallback")
	if err != nil {
		t.Fatalf("GetSetting after o2 disable: %v", err)
	}
	_ = json.Unmarshal(raw, &flag)
	if flag != "disabled" {
		t.Fatalf("flag after all owners disabled = %q, want disabled", flag)
	}

	// Re-adding and deleting last passkey on unverified o1 with password disabled must return ErrLastPasskey.
	pkID2 := "pk2-" + suffix(t)
	if err := repo.CreatePasskeyCredential(ctx, api.PasskeyCredential{
		ID: pkID2, UserID: o1.ID, CredentialID: "cred2-" + suffix(t), PublicKey: "pk-pub-2",
		UserVerified: true, CreatedAt: mustNow(),
	}); err != nil {
		t.Fatalf("CreatePasskeyCredential 2: %v", err)
	}
	if err := repo.DeletePasskeyCredential(ctx, o1.ID, pkID2); !errors.Is(err, api.ErrLastPasskey) {
		t.Fatalf("DeletePasskeyCredential without fallback = %v, want ErrLastPasskey", err)
	}
}
