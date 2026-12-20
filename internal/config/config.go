// SPDX-License-Identifier: AGPL-3.0-only

// Package config handles the configuration and state directories.
package config

import (
	"fmt"
	"os"
)

// DefaultDir is the configuration directory of an installed system: the
// files an administrator may edit or replace (config.json, the TLS
// certificate and key).
const DefaultDir = "/etc/hamstor"

// DefaultStateDir is the state directory of an installed system: what the
// service writes by itself (the secret key, settings made in the UI,
// snapshot policies, the account list, notification state).
const DefaultStateDir = "/var/lib/hamstor"

// DirMode is the mode for a newly created configuration or state directory.
// Both hold secrets (the TLS key, the secret key), so only the owner (root)
// may access them.
const DirMode os.FileMode = 0o700

// EnsureDir creates a directory (including parents) if it does not exist;
// what names it in errors, e.g. "config" or "state". An existing directory is
// left untouched, including its mode.
func EnsureDir(what, dir string) error {
	if dir == "" {
		return fmt.Errorf("%s directory must not be empty", what)
	}
	info, err := os.Stat(dir)
	switch {
	case err == nil:
		if !info.IsDir() {
			return fmt.Errorf("%s path %s exists but is not a directory", what, dir)
		}
		return nil
	case os.IsNotExist(err):
		if err := os.MkdirAll(dir, DirMode); err != nil {
			return fmt.Errorf("create %s directory: %w", what, err)
		}
		return nil
	default:
		return fmt.Errorf("check %s directory: %w", what, err)
	}
}
