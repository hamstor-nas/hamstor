// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func writeConfig(t *testing.T, dir, content string) string {
	t.Helper()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadCreatesDefaultFile(t *testing.T) {
	dir := t.TempDir()

	cfg, res, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !res.Created {
		t.Error("expected Created = true")
	}
	if !reflect.DeepEqual(cfg, Default()) {
		t.Errorf("config = %+v, want defaults %+v", cfg, Default())
	}

	info, err := os.Stat(res.Path)
	if err != nil {
		t.Fatalf("config file: %v", err)
	}
	if got := info.Mode().Perm(); got != FileMode {
		t.Errorf("mode = %o, want %o", got, FileMode)
	}

	data, _ := os.ReadFile(res.Path)
	text := string(data)
	for _, want := range []string{
		`"config_version": 1`,
		`"server": {`,
		`"port": 8443`,
		`"level": "info"`,
		`"admin_group": "hamstor-admin"`,
		`"session_timeout_minutes": 30`,
		`"max_failed_logins": 5`,
		`"lockout_minutes": 15`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("config file lacks %s:\n%s", want, text)
		}
	}

	// A second load reads the file without creating it again.
	_, res2, err := Load(dir)
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if res2.Created {
		t.Error("file was created again")
	}
}

func TestLoadReadsValuesAndFillsDefaults(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, `{
  "config_version": 1,
  "server": {"bind_address": "127.0.0.1", "port": 9443},
  "logging": {"level": "debug"},
  "auth": {"admin_group": "nas-admins"}
}`)

	cfg, res, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if res.Created || res.MigratedFrom != 0 {
		t.Errorf("unexpected result %+v", res)
	}
	if cfg.Server.ListenAddress() != "127.0.0.1:9443" {
		t.Errorf("listen address = %q", cfg.Server.ListenAddress())
	}
	if cfg.Logging.SlogLevel() != slog.LevelDebug {
		t.Errorf("log level = %v, want debug", cfg.Logging.SlogLevel())
	}
	if cfg.Auth.AdminGroup != "nas-admins" {
		t.Errorf("admin group = %q", cfg.Auth.AdminGroup)
	}
	// Missing keys take the defaults.
	if cfg.Auth.SessionTimeoutMinutes != 30 || cfg.Auth.MaxFailedLogins != 5 || cfg.Auth.LockoutMinutes != 15 {
		t.Errorf("auth defaults not applied: %+v", cfg.Auth)
	}
	// A file from before the zfs section existed gets its default.
	if cfg.ZFS.PollIntervalSeconds != 5 {
		t.Errorf("zfs.poll_interval_seconds = %d, want 5", cfg.ZFS.PollIntervalSeconds)
	}
	if cfg.Drives.SmartCacheSeconds != 60 {
		t.Errorf("drives.smart_cache_seconds = %d, want 60", cfg.Drives.SmartCacheSeconds)
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr []string
	}{
		{
			name:    "all invalid values reported together",
			content: `{"config_version":1,"server":{"bind_address":"nas.example","port":0},"logging":{"level":"trace"},"auth":{"admin_group":"Admins","session_timeout_minutes":0,"max_failed_logins":-1,"lockout_minutes":99999}}`,
			wantErr: []string{
				"server.bind_address", "server.port", "logging.level", "auth.admin_group",
				"auth.session_timeout_minutes", "auth.max_failed_logins", "auth.lockout_minutes",
			},
		},
		{"smart cache too small", `{"config_version":1,"drives":{"smart_cache_seconds":29}}`, []string{"drives.smart_cache_seconds", "between 30 and 3600"}},
		{"smart cache too large", `{"config_version":1,"drives":{"smart_cache_seconds":3601}}`, []string{"drives.smart_cache_seconds", "3601"}},
		{"poll interval too small", `{"config_version":1,"zfs":{"poll_interval_seconds":1}}`, []string{"zfs.poll_interval_seconds", "between 2 and 300"}},
		{"poll interval too large", `{"config_version":1,"zfs":{"poll_interval_seconds":301}}`, []string{"zfs.poll_interval_seconds", "301"}},
		{"no search path", `{"config_version":1,"zfs":{"import_search_paths":[]}}`, []string{"zfs.import_search_paths", "1 to 16"}},
		{"relative search path", `{"config_version":1,"zfs":{"import_search_paths":["dev/disk"]}}`, []string{"zfs.import_search_paths", "absolute"}},
		{"unclean search path", `{"config_version":1,"zfs":{"import_search_paths":["/dev/../etc"]}}`, []string{"zfs.import_search_paths", "absolute, clean"}},
		{"trailing slash", `{"config_version":1,"zfs":{"import_search_paths":["/srv/pools/"]}}`, []string{"zfs.import_search_paths"}},
		{"duplicate search path", `{"config_version":1,"zfs":{"import_search_paths":["/srv","/srv"]}}`, []string{"zfs.import_search_paths", "twice"}},
		{"control character", `{"config_version":1,"zfs":{"import_search_paths":["/srv/a\nb"]}}`, []string{"zfs.import_search_paths", "control"}},
		{"search paths not a list", `{"config_version":1,"zfs":{"import_search_paths":"/srv"}}`, []string{"import_search_paths"}},
		{"port too large", `{"config_version":1,"server":{"port":70000}}`, []string{"server.port", "70000"}},
		{"unknown key", `{"config_version":1,"server":{"prot":8443}}`, []string{`unknown field "prot"`}},
		{"wrong type", `{"config_version":1,"server":{"port":"8443"}}`, []string{"server.port"}},
		{"not JSON", `{"config_version":1,`, []string{"invalid JSON"}},
		{"missing version", `{"server":{"port":8443}}`, []string{"config_version is missing"}},
		{"version zero", `{"config_version":0}`, []string{"positive integer"}},
		{"version not integer", `{"config_version":1.5}`, []string{"positive integer"}},
		{"newer version", `{"config_version":99}`, []string{"newer than this program supports"}},
		{"trailing data", `{"config_version":1} {}`, []string{"unexpected data"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := writeConfig(t, dir, tt.content)

			_, _, err := Load(dir)
			if err == nil {
				t.Fatal("expected an error")
			}
			msg := err.Error()
			if !strings.Contains(msg, path) {
				t.Errorf("error does not name the file: %v", err)
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(msg, want) {
					t.Errorf("error lacks %q: %v", want, err)
				}
			}
			// An invalid file is never rewritten.
			data, _ := os.ReadFile(path)
			if string(data) != tt.content {
				t.Error("invalid config file was modified")
			}
		})
	}
}

func TestLoadAcceptsIPv6BindAddress(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, `{"config_version":1,"server":{"bind_address":"::1","port":8443}}`)
	cfg, _, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Server.ListenAddress(); got != "[::1]:8443" {
		t.Errorf("listen address = %q", got)
	}
}

func TestImportSearchPaths(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, `{"config_version":1,"zfs":{"import_search_paths":["/srv/pools","/dev/disk/by-id"]}}`)
	cfg, _, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := strings.Join(cfg.ZFS.ImportSearchPaths, ","); got != "/srv/pools,/dev/disk/by-id" {
		t.Errorf("paths = %q", got)
	}
	if d := Default().ZFS.ImportSearchPaths; len(d) != 1 || d[0] != "/dev/disk/by-id" {
		t.Errorf("default = %q", d)
	}
}

func TestDefaultIsValid(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatalf("defaults are invalid: %v", err)
	}
}

// Dummy migration for tests only: version 1 -> 2 renames server.port to
// server.https_port. Production code has no migrations yet.
func renamePort(cfg map[string]any) error {
	srv, ok := cfg["server"].(map[string]any)
	if !ok {
		return errors.New("server section missing")
	}
	srv["https_port"] = srv["port"]
	delete(srv, "port")
	return nil
}

func TestMigrationBacksUpAndMigratesStepByStep(t *testing.T) {
	dir := t.TempDir()
	original := `{"config_version": 1, "server": {"port": 9443}}`
	path := writeConfig(t, dir, original)

	var steps []int
	migrations := map[int]Migration{
		1: func(cfg map[string]any) error {
			steps = append(steps, 1)
			return renamePort(cfg)
		},
		2: func(cfg map[string]any) error {
			steps = append(steps, 2)
			// Back to the current struct layout, so decoding works.
			srv := cfg["server"].(map[string]any)
			srv["port"] = srv["https_port"]
			delete(srv, "https_port")
			return nil
		},
	}
	now := func() time.Time { return time.Date(2026, 11, 21, 18, 30, 0, 0, time.UTC) }

	cfg, res, err := load(dir, 3, migrations, now)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(steps) != 2 || steps[0] != 1 || steps[1] != 2 {
		t.Errorf("migration steps = %v, want [1 2]", steps)
	}
	if res.MigratedFrom != 1 {
		t.Errorf("MigratedFrom = %d, want 1", res.MigratedFrom)
	}
	wantBackup := path + ".bak-v1-20261121T183000Z"
	if res.BackupPath != wantBackup {
		t.Errorf("BackupPath = %q, want %q", res.BackupPath, wantBackup)
	}
	backup, err := os.ReadFile(wantBackup)
	if err != nil {
		t.Fatalf("backup: %v", err)
	}
	if string(backup) != original {
		t.Errorf("backup content = %q, want the original", backup)
	}
	info, _ := os.Stat(wantBackup)
	if info.Mode().Perm() != FileMode {
		t.Errorf("backup mode = %o, want %o", info.Mode().Perm(), FileMode)
	}

	if cfg.ConfigVersion != 3 || cfg.Server.Port != 9443 {
		t.Errorf("migrated config = %+v", cfg)
	}
	var onDisk map[string]any
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &onDisk); err != nil {
		t.Fatalf("migrated file: %v", err)
	}
	if onDisk["config_version"] != float64(3) {
		t.Errorf("config_version on disk = %v, want 3", onDisk["config_version"])
	}
}

func TestMigrationFailureKeepsOriginal(t *testing.T) {
	dir := t.TempDir()
	original := `{"config_version": 1, "server": {"port": 9443}}`
	path := writeConfig(t, dir, original)
	migrations := map[int]Migration{
		1: func(map[string]any) error { return errors.New("boom") },
	}

	_, _, err := load(dir, 2, migrations, time.Now)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected the migration error, got %v", err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != original {
		t.Error("original file was modified")
	}
}

func TestMigrationResultMustBeValid(t *testing.T) {
	dir := t.TempDir()
	original := `{"config_version": 1, "server": {"port": 9443}}`
	path := writeConfig(t, dir, original)
	// Leaves the renamed key in place, which the current struct rejects.
	migrations := map[int]Migration{1: renamePort}

	_, _, err := load(dir, 2, migrations, time.Now)
	if err == nil || !strings.Contains(err.Error(), "https_port") {
		t.Fatalf("expected an unknown-field error, got %v", err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != original {
		t.Error("original file was modified")
	}
}

func TestMigrationMissingStep(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, `{"config_version": 1}`)
	_, _, err := load(dir, 3, map[int]Migration{1: renamePort}, time.Now)
	if err == nil || !strings.Contains(err.Error(), "no migration from config_version 2 to 3") {
		t.Fatalf("expected a missing-migration error, got %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Error("a backup was written although the migration chain is incomplete")
	}
}

func TestProductionHasNoMigrations(t *testing.T) {
	if CurrentVersion != 1 || len(productionMigrations) != 0 {
		t.Fatal("update this test when adding the first production migration")
	}
}
