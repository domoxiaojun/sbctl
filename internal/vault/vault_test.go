package vault

import (
	"path/filepath"
	"sbctl/internal/kernel"
	"testing"
)

func TestVaultEncryptDecryptAndTamperProtection(t *testing.T) {
	t.Parallel()
	keyPath := filepath.Join(t.TempDir(), "master.key")
	CreateKey(keyPath)

	// Refuses overwriting an existing master key
	err := kernel.Attempt(func() { CreateKey(keyPath) })
	if kernel.PublicFault(err).Code != "KEY_EXISTS" {
		t.Fatalf("expected KEY_EXISTS, got %v", err)
	}

	v := NewVault(keyPath)
	if len(v.Fingerprint()) != 64 {
		t.Fatalf("expected 64-char sha256 fingerprint, got %q", v.Fingerprint())
	}

	cipherText := v.Encrypt(kernel.M{"token": "sec_123"})
	dec := kernel.Mapping(v.Decrypt(cipherText))
	if kernel.Str(dec["token"]) != "sec_123" {
		t.Fatalf("unexpected decrypted payload: %+v", dec)
	}

	otherPath := filepath.Join(t.TempDir(), "other.key")
	CreateKey(otherPath)
	other := NewVault(otherPath)
	mismatchErr := kernel.Attempt(func() { _ = other.Decrypt(cipherText) })
	if kernel.PublicFault(mismatchErr).Code != "KEY_MISMATCH" {
		t.Fatalf("expected KEY_MISMATCH, got %v", mismatchErr)
	}
}

func TestArgon2ParamsIsolatedConcurrency(t *testing.T) {
	t.Parallel()
	fast := Argon2Params{Time: 1, Memory: 8192, Threads: 1}
	encoded := PasswordHash("correct-horse-battery-staple", fast)
	if !PasswordValid(encoded, "correct-horse-battery-staple", fast) {
		t.Fatal("expected valid password")
	}
	if PasswordValid(encoded, "wrong-password", fast) {
		t.Fatal("expected wrong password rejection")
	}
}
