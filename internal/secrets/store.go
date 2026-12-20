// SPDX-License-Identifier: AGPL-3.0-only

// Package secrets encrypts secrets that hamstor has to use itself in
// plaintext (e.g. the SMTP password) with AES-256-GCM.
//
// The 32-byte key is generated randomly on first use and stored in its own
// key file in the state directory (mode 0600), never in config.json.
// Encrypted values are versioned text ("v1:<base64>") so they fit into JSON.
//
// This protects against accidental disclosure of the configuration (backup,
// copy), not against an attacker with root access to the server.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/hamstor-nas/hamstor/internal/atomicfile"
)

// KeyFileName is the name of the key file in the state directory.
const KeyFileName = "secret.key"

// KeyFileMode is the mode of the key file: readable by root only.
const KeyFileMode os.FileMode = 0o600

const (
	keySize = 32 // AES-256
	// formatV1 is the prefix of encrypted values: AES-256-GCM, 12-byte
	// random nonce, base64 (standard, unpadded) of nonce||ciphertext||tag.
	formatV1 = "v1:"
	// additionalData binds ciphertexts to this format version.
	additionalData = "hamstor-secret-v1"
)

// Errors returned by Decrypt. They never contain the value.
var (
	ErrNoKey     = errors.New("secret key file does not exist")
	ErrMalformed = errors.New("encrypted value is malformed")
	ErrDecrypt   = errors.New("encrypted value cannot be decrypted: wrong key or tampered data")
)

// Store encrypts and decrypts secrets with the key in the configuration
// directory. The key file is read or created on first use. A Store is safe
// for concurrent use.
type Store struct {
	keyPath string

	mu   sync.Mutex
	aead cipher.AEAD
}

// NewStore returns a store for the key file in stateDir. It does not touch
// the file system yet.
func NewStore(stateDir string) *Store {
	return &Store{keyPath: filepath.Join(stateDir, KeyFileName)}
}

// Encrypt encrypts the secret with a fresh random nonce. It creates the key
// file if it does not exist yet.
func (s *Store) Encrypt(plaintext Secret) (string, error) {
	aead, err := s.cipher(true)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	sealed := aead.Seal(nonce, nonce, []byte(plaintext.Reveal()), []byte(additionalData))
	return formatV1 + base64.RawStdEncoding.EncodeToString(sealed), nil
}

// Decrypt decrypts a value produced by Encrypt. It never creates a key file:
// without the original key the value cannot be recovered anyway.
func (s *Store) Decrypt(ciphertext string) (Secret, error) {
	encoded, ok := strings.CutPrefix(ciphertext, formatV1)
	if !ok {
		return Secret{}, fmt.Errorf("%w: unknown format version", ErrMalformed)
	}
	sealed, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return Secret{}, fmt.Errorf("%w: invalid base64", ErrMalformed)
	}
	aead, err := s.cipher(false)
	if err != nil {
		return Secret{}, err
	}
	if len(sealed) < aead.NonceSize()+aead.Overhead() {
		return Secret{}, fmt.Errorf("%w: too short", ErrMalformed)
	}
	nonce, body := sealed[:aead.NonceSize()], sealed[aead.NonceSize():]
	plain, err := aead.Open(nil, nonce, body, []byte(additionalData))
	if err != nil {
		return Secret{}, ErrDecrypt
	}
	return NewSecret(string(plain)), nil
}

// cipher returns the AEAD, loading or (if create is set) generating the key.
func (s *Store) cipher(create bool) (cipher.AEAD, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.aead != nil {
		return s.aead, nil
	}

	key, err := s.loadKey()
	if errors.Is(err, ErrNoKey) && create {
		key, err = s.createKey()
	}
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("init cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("init cipher: %w", err)
	}
	s.aead = aead
	return aead, nil
}

// loadKey reads the key file. It refuses a file that group or others can
// access, like ssh does for private keys, instead of silently using it.
func (s *Store) loadKey() ([]byte, error) {
	info, err := os.Stat(s.keyPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNoKey, s.keyPath)
	}
	if err != nil {
		return nil, fmt.Errorf("check key file: %w", err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("key file %s has mode %o, but must be accessible by its owner only; fix it with: chmod 600 %s", s.keyPath, perm, s.keyPath)
	}
	data, err := os.ReadFile(s.keyPath)
	if err != nil {
		return nil, fmt.Errorf("read key file: %w", err)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(key) != keySize {
		return nil, fmt.Errorf("key file %s is invalid: expected %d bytes, base64 encoded", s.keyPath, keySize)
	}
	return key, nil
}

func (s *Store) createKey() ([]byte, error) {
	key := make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate key: %w", err)
	}
	data := base64.StdEncoding.EncodeToString(key) + "\n"
	if err := atomicfile.Write(s.keyPath, []byte(data), KeyFileMode); err != nil {
		return nil, fmt.Errorf("write key file: %w", err)
	}
	return key, nil
}
