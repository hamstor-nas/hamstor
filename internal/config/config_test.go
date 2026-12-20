// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureDirCreatesMissingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "etc", "hamstor")

	if err := EnsureDir("config", dir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("%s is not a directory", dir)
	}
	if got := info.Mode().Perm(); got != DirMode {
		t.Errorf("mode = %o, want %o", got, DirMode)
	}
}

func TestEnsureDirKeepsExistingDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "keep")
	if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := EnsureDir("config", dir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("existing content was touched: %v", err)
	}
	info, _ := os.Stat(dir)
	if got := info.Mode().Perm(); got != 0o750 {
		t.Errorf("mode of existing dir changed to %o", got)
	}
}

func TestEnsureDirRejectsFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir("config", file); err == nil {
		t.Fatal("expected an error for a regular file")
	}
}

func TestEnsureDirRejectsEmpty(t *testing.T) {
	if err := EnsureDir("config", ""); err == nil {
		t.Fatal("expected an error for an empty path")
	}
}

func TestEnsureDirNamesTheDirectory(t *testing.T) {
	err := EnsureDir("state", "")
	if err == nil || err.Error() != "state directory must not be empty" {
		t.Fatalf("got %v", err)
	}
}

func TestDefaultDirsAreSeparate(t *testing.T) {
	// The state directory holds the secret key; it must never be inside
	// the configuration directory or the other way round.
	if strings.HasPrefix(DefaultStateDir+"/", DefaultDir+"/") || strings.HasPrefix(DefaultDir+"/", DefaultStateDir+"/") {
		t.Fatalf("%s and %s overlap", DefaultDir, DefaultStateDir)
	}
}
