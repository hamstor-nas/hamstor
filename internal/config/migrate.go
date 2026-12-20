// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/hamstor-nas/hamstor/internal/atomicfile"
)

// Migration converts a configuration from version N to N+1. It works on the
// generic JSON object, because the Config struct only describes the current
// version. It must not set config_version; the framework does that.
type Migration func(cfg map[string]any) error

// productionMigrations maps a version N to the migration from N to N+1.
// Version 1 is the first version, so there are no migrations yet.
var productionMigrations = map[int]Migration{}

// backupTimeFormat is used in backup file names (UTC).
const backupTimeFormat = "20060102T150405Z"

// migrate backs up the original file and applies the migrations from
// version from up to version to, one step at a time. It returns the backup
// path and the migrated JSON. The original file itself is not changed here.
func migrate(path string, data []byte, from, to int, migrations map[int]Migration, now func() time.Time) (string, []byte, error) {
	// Check that the whole chain exists before touching anything.
	for v := from; v < to; v++ {
		if migrations[v] == nil {
			return "", nil, fmt.Errorf("no migration from config_version %d to %d", v, v+1)
		}
	}

	backup := fmt.Sprintf("%s.bak-v%d-%s", path, from, now().UTC().Format(backupTimeFormat))
	if _, err := os.Lstat(backup); err == nil {
		return "", nil, fmt.Errorf("backup file %s already exists", backup)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", nil, fmt.Errorf("check backup file: %w", err)
	}
	if err := atomicfile.Write(backup, data, FileMode); err != nil {
		return "", nil, fmt.Errorf("write backup: %w", err)
	}

	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil {
		return backup, nil, fmt.Errorf("invalid JSON: %w", err)
	}
	for v := from; v < to; v++ {
		if err := migrations[v](obj); err != nil {
			return backup, nil, fmt.Errorf("migration from config_version %d to %d: %w", v, v+1, err)
		}
		obj["config_version"] = v + 1
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return backup, nil, err
	}
	return backup, out, nil
}
