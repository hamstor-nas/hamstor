// SPDX-License-Identifier: AGPL-3.0-only

// Package atomicfile writes files atomically: the data goes to a temporary
// file in the target directory, which is synced and then renamed over the
// target. Readers see either the old or the new content, never a mix.
package atomicfile

import (
	"os"
	"path/filepath"
)

// Write atomically replaces path with data and sets the file mode to mode,
// independent of the umask. The temporary file is created with mode 0600,
// so the content is never readable by others while being written.
func Write(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename

	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	return syncDir(dir)
}

// syncDir makes the rename durable across a crash.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
