// SPDX-License-Identifier: AGPL-3.0-only

package tlscert

import (
	"bytes"
	"crypto/x509"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadOrCreateGeneratesFiles(t *testing.T) {
	dir := t.TempDir()

	cert, created, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	if !created {
		t.Error("expected a new certificate to be created")
	}
	if len(cert.Certificate) == 0 {
		t.Fatal("returned certificate is empty")
	}

	keyInfo, err := os.Stat(filepath.Join(dir, KeyFile))
	if err != nil {
		t.Fatalf("key file: %v", err)
	}
	if got := keyInfo.Mode().Perm(); got != 0o600 {
		t.Errorf("key file mode = %o, want 600", got)
	}
	certInfo, err := os.Stat(filepath.Join(dir, CertFile))
	if err != nil {
		t.Fatalf("cert file: %v", err)
	}
	if got := certInfo.Mode().Perm(); got != 0o644 {
		t.Errorf("cert file mode = %o, want 644", got)
	}

	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	if err := leaf.VerifyHostname("localhost"); err != nil {
		t.Errorf("certificate not valid for localhost: %v", err)
	}
	if err := leaf.VerifyHostname("127.0.0.1"); err != nil {
		t.Errorf("certificate not valid for 127.0.0.1: %v", err)
	}
	if time.Until(leaf.NotAfter) < 365*24*time.Hour {
		t.Errorf("certificate expires too early: %v", leaf.NotAfter)
	}

	// No temporary files may remain.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("expected exactly 2 files in %s, got %d", dir, len(entries))
	}
}

func TestLoadOrCreateReusesExisting(t *testing.T) {
	dir := t.TempDir()

	first, _, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatalf("first LoadOrCreate: %v", err)
	}
	keyBefore, _ := os.ReadFile(filepath.Join(dir, KeyFile))

	second, created, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatalf("second LoadOrCreate: %v", err)
	}
	if created {
		t.Error("expected the existing certificate to be reused")
	}
	if !bytes.Equal(first.Certificate[0], second.Certificate[0]) {
		t.Error("certificate changed on second start")
	}
	keyAfter, _ := os.ReadFile(filepath.Join(dir, KeyFile))
	if !bytes.Equal(keyBefore, keyAfter) {
		t.Error("key file changed on second start")
	}
}

func TestLoadOrCreateRefusesPartialPair(t *testing.T) {
	for _, present := range []string{CertFile, KeyFile} {
		t.Run(present, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, present)
			if err := os.WriteFile(path, []byte("user data"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := LoadOrCreate(dir); err == nil {
				t.Fatal("expected an error when only one file exists")
			}
			got, _ := os.ReadFile(path)
			if string(got) != "user data" {
				t.Error("existing file was overwritten")
			}
		})
	}
}

func TestLoadOrCreateRejectsInvalidPair(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{CertFile, KeyFile} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("garbage"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := LoadOrCreate(dir); err == nil {
		t.Fatal("expected an error for invalid PEM files")
	}
}
