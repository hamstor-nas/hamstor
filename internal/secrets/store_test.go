// SPDX-License-Identifier: AGPL-3.0-only

package secrets

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testValue is a dummy secret used only in tests. Failure messages never
// print it.
const testValue = "dummy-smtp-pw-4711"

func TestRoundTrip(t *testing.T) {
	store := NewStore(t.TempDir())

	for _, plain := range []string{testValue, "", "äöü ✓ with spaces and \"quotes\""} {
		enc, err := store.Encrypt(NewSecret(plain))
		if err != nil {
			t.Fatalf("Encrypt: %v", err)
		}
		if !strings.HasPrefix(enc, "v1:") {
			t.Errorf("encrypted value lacks the version prefix")
		}
		if plain != "" && strings.Contains(enc, plain) {
			t.Errorf("encrypted value contains the plaintext")
		}
		dec, err := store.Decrypt(enc)
		if err != nil {
			t.Fatalf("Decrypt: %v", err)
		}
		if dec.Reveal() != plain {
			t.Errorf("round trip changed the value")
		}
	}
}

func TestFreshNoncePerValue(t *testing.T) {
	store := NewStore(t.TempDir())
	a, _ := store.Encrypt(NewSecret(testValue))
	b, _ := store.Encrypt(NewSecret(testValue))
	if a == b {
		t.Error("two encryptions of the same value are identical")
	}
}

func TestKeyPersistsAcrossStores(t *testing.T) {
	dir := t.TempDir()
	enc, err := NewStore(dir).Encrypt(NewSecret(testValue))
	if err != nil {
		t.Fatal(err)
	}
	dec, err := NewStore(dir).Decrypt(enc)
	if err != nil {
		t.Fatalf("Decrypt with a new store: %v", err)
	}
	if dec.Reveal() != testValue {
		t.Error("value changed")
	}
}

func TestTamperedCiphertextFails(t *testing.T) {
	store := NewStore(t.TempDir())
	enc, err := store.Encrypt(NewSecret(testValue))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(enc, "v1:"))

	for _, pos := range []int{0, len(raw) / 2, len(raw) - 1} { // nonce, body, tag
		tampered := append([]byte(nil), raw...)
		tampered[pos] ^= 0x01
		_, err := store.Decrypt("v1:" + base64.RawStdEncoding.EncodeToString(tampered))
		if !errors.Is(err, ErrDecrypt) {
			t.Errorf("byte %d flipped: err = %v, want ErrDecrypt", pos, err)
		}
	}
}

func TestMalformedCiphertextFails(t *testing.T) {
	store := NewStore(t.TempDir())
	if _, err := store.Encrypt(NewSecret("x")); err != nil { // creates the key
		t.Fatal(err)
	}
	for _, in := range []string{"", "plaintext", "v2:AAAA", "v1:not base64!", "v1:AAAA"} {
		if _, err := store.Decrypt(in); !errors.Is(err, ErrMalformed) {
			t.Errorf("Decrypt(%q): err = %v, want ErrMalformed", in, err)
		}
	}
}

func TestWrongKeyFails(t *testing.T) {
	enc, err := NewStore(t.TempDir()).Encrypt(NewSecret(testValue))
	if err != nil {
		t.Fatal(err)
	}
	other := NewStore(t.TempDir())
	if _, err := other.Encrypt(NewSecret("x")); err != nil { // other key
		t.Fatal(err)
	}
	_, err = other.Decrypt(enc)
	if !errors.Is(err, ErrDecrypt) {
		t.Fatalf("err = %v, want ErrDecrypt", err)
	}
	if strings.Contains(err.Error(), testValue) {
		t.Error("error message contains the secret value")
	}
}

func TestKeyFile(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	keyPath := filepath.Join(dir, KeyFileName)

	if _, err := os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("key file exists before first use")
	}
	if _, err := store.Encrypt(NewSecret(testValue)); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("key file: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("key file mode = %o, want 600", got)
	}
	data, _ := os.ReadFile(keyPath)
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(key) != 32 {
		t.Errorf("key file does not hold 32 base64-encoded bytes")
	}
}

func TestDecryptDoesNotCreateKey(t *testing.T) {
	dir := t.TempDir()
	_, err := NewStore(dir).Decrypt("v1:" + base64.RawStdEncoding.EncodeToString(make([]byte, 40)))
	if !errors.Is(err, ErrNoKey) {
		t.Fatalf("err = %v, want ErrNoKey", err)
	}
	if _, err := os.Stat(filepath.Join(dir, KeyFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Error("Decrypt created a key file")
	}
}

func TestKeyFileWithLoosePermissionsIsRefused(t *testing.T) {
	dir := t.TempDir()
	enc, err := NewStore(dir).Encrypt(NewSecret(testValue))
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, KeyFileName)
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = NewStore(dir).Decrypt(enc)
	if err == nil {
		t.Fatal("expected a permission error")
	}
	for _, want := range []string{keyPath, "644", "chmod 600 " + keyPath} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
}

func TestInvalidKeyFileIsRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, KeyFileName), []byte("c2hvcnQ=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := NewStore(dir).Encrypt(NewSecret(testValue))
	if err == nil || !strings.Contains(err.Error(), "is invalid") {
		t.Fatalf("expected an invalid-key error, got %v", err)
	}
	// The broken key file must not be replaced by a new key.
	data, _ := os.ReadFile(filepath.Join(dir, KeyFileName))
	if string(data) != "c2hvcnQ=\n" {
		t.Error("invalid key file was overwritten")
	}
}
