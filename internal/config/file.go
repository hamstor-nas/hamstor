// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hamstor-nas/hamstor/internal/atomicfile"
)

// FileName is the name of the central configuration file.
const FileName = "config.json"

// FileMode is the mode of config.json. The file may hold (encrypted)
// secrets, so it is readable by the owner (root) only.
const FileMode os.FileMode = 0o600

// CurrentVersion is the config_version written by this program. Raise it
// together with a new entry in productionMigrations.
const CurrentVersion = 1

// Config is the content of config.json.
type Config struct {
	ConfigVersion int     `json:"config_version"`
	Server        Server  `json:"server"`
	Logging       Logging `json:"logging"`
	Auth          Auth    `json:"auth"`
	ZFS           ZFS     `json:"zfs"`
	Drives        Drives  `json:"drives"`
}

// Drives holds the settings of the drives module.
type Drives struct {
	// SmartCacheSeconds is how long S.M.A.R.T. data of a drive is reused
	// before smartctl runs again; also the poll interval of the live view.
	SmartCacheSeconds int `json:"smart_cache_seconds"`
}

// ZFS holds the settings of the pool module.
type ZFS struct {
	// PollIntervalSeconds is how often the pool state is read while at
	// least one browser has the live view open.
	PollIntervalSeconds int `json:"poll_interval_seconds"`
	// ImportSearchPaths are the directories the pool import scan
	// searches for devices (`zpool import -d <dir>` for each).
	ImportSearchPaths []string `json:"import_search_paths"`
}

// Server holds the settings of the HTTPS server.
type Server struct {
	// BindAddress is the IP address to listen on; empty means all interfaces.
	BindAddress string `json:"bind_address"`
	Port        int    `json:"port"`
}

// Logging holds the log settings. Changes take effect after a restart.
type Logging struct {
	// Level is "info" or "debug".
	Level string `json:"level"`
}

// Auth holds the login settings. They are stored and validated, but not
// used yet.
type Auth struct {
	AdminGroup            string `json:"admin_group"`
	SessionTimeoutMinutes int    `json:"session_timeout_minutes"`
	MaxFailedLogins       int    `json:"max_failed_logins"`
	LockoutMinutes        int    `json:"lockout_minutes"`
}

// Default returns the configuration used when config.json does not exist.
// Keys missing from an existing file also take these values.
func Default() Config {
	return Config{
		ConfigVersion: CurrentVersion,
		Server:        Server{BindAddress: "", Port: 8443},
		Logging:       Logging{Level: "info"},
		Auth: Auth{
			AdminGroup:            "hamstor-admin",
			SessionTimeoutMinutes: 30,
			MaxFailedLogins:       5,
			LockoutMinutes:        15,
		},
		ZFS:    ZFS{PollIntervalSeconds: 5, ImportSearchPaths: []string{"/dev/disk/by-id"}},
		Drives: Drives{SmartCacheSeconds: 60},
	}
}

// ListenAddress returns the configured address in host:port form, e.g.
// ":8443" or "192.0.2.10:8443".
func (s Server) ListenAddress() string {
	return net.JoinHostPort(s.BindAddress, strconv.Itoa(s.Port))
}

// SlogLevel returns the log level for log/slog.
func (l Logging) SlogLevel() slog.Level {
	if l.Level == "debug" {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

// Limits for validation.
const (
	maxPort                  = 65535
	maxSessionTimeoutMinutes = 24 * 60
	maxFailedLogins          = 100
	maxLockoutMinutes        = 24 * 60
	minPollIntervalSeconds   = 2
	maxPollIntervalSeconds   = 300
	minSmartCacheSeconds     = 30
	maxSmartCacheSeconds     = 3600
	maxImportSearchPaths     = 16
	maxSearchPathLen         = 1024
)

// groupNamePattern follows the Debian rules for group names (adduser,
// NAME_REGEX without the optional trailing "$"), at most 32 characters.
var groupNamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// Validate checks all values and reports every problem it finds. The
// config_version is checked when loading, not here.
func (c Config) Validate() error {
	var errs []error
	add := func(key, format string, args ...any) {
		errs = append(errs, fmt.Errorf("%s: %s", key, fmt.Sprintf(format, args...)))
	}

	if c.Server.BindAddress != "" && net.ParseIP(c.Server.BindAddress) == nil {
		add("server.bind_address", "must be an IP address or empty for all interfaces (got %q)", c.Server.BindAddress)
	}
	if c.Server.Port < 1 || c.Server.Port > maxPort {
		add("server.port", "must be between 1 and %d (got %d)", maxPort, c.Server.Port)
	}
	if c.Logging.Level != "info" && c.Logging.Level != "debug" {
		add("logging.level", `must be "info" or "debug" (got %q)`, c.Logging.Level)
	}
	if !groupNamePattern.MatchString(c.Auth.AdminGroup) {
		add("auth.admin_group", "must be a valid group name: lowercase letters, digits, _ and -, starting with a letter or _, at most 32 characters (got %q)", c.Auth.AdminGroup)
	}
	if c.Auth.SessionTimeoutMinutes < 1 || c.Auth.SessionTimeoutMinutes > maxSessionTimeoutMinutes {
		add("auth.session_timeout_minutes", "must be between 1 and %d (got %d)", maxSessionTimeoutMinutes, c.Auth.SessionTimeoutMinutes)
	}
	if c.Auth.MaxFailedLogins < 1 || c.Auth.MaxFailedLogins > maxFailedLogins {
		add("auth.max_failed_logins", "must be between 1 and %d (got %d)", maxFailedLogins, c.Auth.MaxFailedLogins)
	}
	if c.Auth.LockoutMinutes < 1 || c.Auth.LockoutMinutes > maxLockoutMinutes {
		add("auth.lockout_minutes", "must be between 1 and %d (got %d)", maxLockoutMinutes, c.Auth.LockoutMinutes)
	}
	if c.ZFS.PollIntervalSeconds < minPollIntervalSeconds || c.ZFS.PollIntervalSeconds > maxPollIntervalSeconds {
		add("zfs.poll_interval_seconds", "must be between %d and %d (got %d)",
			minPollIntervalSeconds, maxPollIntervalSeconds, c.ZFS.PollIntervalSeconds)
	}
	if err := validSearchPaths(c.ZFS.ImportSearchPaths); err != "" {
		add("zfs.import_search_paths", "%s", err)
	}
	if c.Drives.SmartCacheSeconds < minSmartCacheSeconds || c.Drives.SmartCacheSeconds > maxSmartCacheSeconds {
		add("drives.smart_cache_seconds", "must be between %d and %d (got %d)",
			minSmartCacheSeconds, maxSmartCacheSeconds, c.Drives.SmartCacheSeconds)
	}
	return errors.Join(errs...)
}

// validSearchPaths checks the import search paths: 1 to 16 distinct,
// absolute, clean directory paths without control characters. Whether they
// exist is checked at scan time (a missing directory is reported there).
func validSearchPaths(paths []string) string {
	if len(paths) == 0 || len(paths) > maxImportSearchPaths {
		return fmt.Sprintf("must list 1 to %d directories (got %d)", maxImportSearchPaths, len(paths))
	}
	seen := map[string]bool{}
	for _, p := range paths {
		switch {
		case len(p) > maxSearchPathLen:
			return fmt.Sprintf("path longer than %d bytes", maxSearchPathLen)
		case strings.IndexFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 || !utf8.ValidString(p):
			return fmt.Sprintf("path %q contains control characters or invalid UTF-8", p)
		case !filepath.IsAbs(p) || filepath.Clean(p) != p:
			return fmt.Sprintf("must be absolute, clean paths such as /dev/disk/by-id (got %q)", p)
		case seen[p]:
			return fmt.Sprintf("path %q listed twice", p)
		}
		seen[p] = true
	}
	return ""
}

// LoadResult describes what Load did besides reading the file.
type LoadResult struct {
	// Path is the path of config.json.
	Path string
	// Created is true if config.json did not exist and was written with
	// the default values.
	Created bool
	// MigratedFrom is the config_version of the file before migration,
	// or 0 if no migration took place.
	MigratedFrom int
	// BackupPath is the copy of the file made before migrating it.
	BackupPath string
}

// Load reads config.json from dir. If the file does not exist, it is created
// with the default values. Older files are backed up and migrated to
// CurrentVersion. The returned configuration is validated.
func Load(dir string) (Config, LoadResult, error) {
	return load(dir, CurrentVersion, productionMigrations, time.Now)
}

func load(dir string, current int, migrations map[int]Migration, now func() time.Time) (Config, LoadResult, error) {
	path := filepath.Join(dir, FileName)
	res := LoadResult{Path: path}

	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg := Default()
		cfg.ConfigVersion = current
		if err := write(path, cfg); err != nil {
			return Config{}, res, fmt.Errorf("create %s: %w", path, err)
		}
		res.Created = true
		return cfg, res, nil
	}
	if err != nil {
		return Config{}, res, fmt.Errorf("read %s: %w", path, err)
	}

	version, err := readVersion(data)
	if err != nil {
		return Config{}, res, fmt.Errorf("%s: %w", path, err)
	}
	switch {
	case version > current:
		return Config{}, res, fmt.Errorf("%s: config_version %d is newer than this program supports (%d); was the program downgraded?", path, version, current)
	case version < current:
		backup, migrated, err := migrate(path, data, version, current, migrations, now)
		if err != nil {
			return Config{}, res, fmt.Errorf("migrate %s: %w", path, err)
		}
		res.MigratedFrom = version
		res.BackupPath = backup
		data = migrated
	}

	cfg, err := decode(data, current)
	if err != nil {
		return Config{}, res, fmt.Errorf("%s: %w", path, err)
	}
	if res.MigratedFrom != 0 {
		// Only persist a migrated file once it is known to be valid. On
		// failure the original file is left untouched.
		if err := write(path, cfg); err != nil {
			return Config{}, res, fmt.Errorf("write migrated %s: %w", path, err)
		}
	}
	return cfg, res, nil
}

// readVersion extracts config_version without interpreting the rest.
func readVersion(data []byte) (int, error) {
	var head struct {
		ConfigVersion *json.Number `json:"config_version"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&head); err != nil {
		return 0, fmt.Errorf("invalid JSON: %w", err)
	}
	if head.ConfigVersion == nil {
		return 0, errors.New("config_version is missing")
	}
	v, err := strconv.Atoi(head.ConfigVersion.String())
	if err != nil || v < 1 {
		return 0, fmt.Errorf("config_version must be a positive integer (got %s)", head.ConfigVersion)
	}
	return v, nil
}

// decode parses data strictly on top of the defaults and validates it.
// Unknown keys are rejected so that typos do not go unnoticed.
func decode(data []byte, current int) (Config, error) {
	cfg := Default()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("invalid configuration: %w", err)
	}
	if dec.More() {
		return Config{}, errors.New("invalid configuration: unexpected data after the JSON object")
	}
	if cfg.ConfigVersion != current {
		return Config{}, fmt.Errorf("config_version is %d after migration, want %d", cfg.ConfigVersion, current)
	}
	if err := cfg.Validate(); err != nil {
		// One line per problem from errors.Join; keep the log record on
		// a single line.
		return Config{}, fmt.Errorf("invalid configuration: %s", strings.ReplaceAll(err.Error(), "\n", "; "))
	}
	return cfg, nil
}

func write(path string, cfg Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, append(data, '\n'), FileMode)
}
