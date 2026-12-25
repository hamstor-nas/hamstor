// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hamstor-nas/hamstor/internal/atomicfile"
)

// SettingsFile is the settings store in the state directory. It is
// separate from config.json because it is changed at runtime from the UI.
const SettingsFile = "notifications.json"

const (
	fileMode        os.FileMode = 0o600
	dirMode         os.FileMode = 0o700
	settingsVersion             = 1
)

// Values of Settings.Security.
const (
	SecuritySTARTTLS = "starttls"
	SecuritySMTPS    = "smtps"
	SecurityNone     = "none"
)

// Limits of the settings.
const (
	maxRecipients           = 20
	maxAddressLen           = 254
	maxUserLen              = 256
	maxPasswordLen          = 1024
	minReminderHours        = 1
	maxReminderHours        = 720
	minDriveIntervalSeconds = 60
	maxDriveIntervalSeconds = 86400
)

// Settings are the notification settings without the password; this is what
// the API returns and what goes into the audit log.
type Settings struct {
	Enabled    bool     `json:"enabled"`
	Host       string   `json:"host"`
	Port       int      `json:"port"`
	Security   string   `json:"security"`
	User       string   `json:"user"`
	From       string   `json:"from"`
	Recipients []string `json:"recipients"`
	// Language of the mails: "en" or "de".
	Language string `json:"language"`
	Groups   Groups `json:"groups"`
	// IncludeUSB also sends mails about drives behind USB bridges, whose
	// S.M.A.R.T. data can be unreliable.
	IncludeUSB                bool `json:"include_usb"`
	ReminderHours             int  `json:"reminder_hours"`
	DriveCheckIntervalSeconds int  `json:"drive_check_interval_seconds"`
}

// Groups switches the mails per group of alerts.
type Groups struct {
	Pools           bool `json:"pools"`
	Drives          bool `json:"drives"`
	SmartUnreadable bool `json:"smart_unreadable"`
	Snapshots       bool `json:"snapshots"`
	Memory          bool `json:"memory"`
}

// DefaultSettings are used until settings are saved.
func DefaultSettings() Settings {
	return Settings{
		Port:                      587,
		Security:                  SecuritySTARTTLS,
		Recipients:                []string{},
		Language:                  "en",
		Groups:                    Groups{Pools: true, Drives: true, SmartUnreadable: true, Snapshots: true, Memory: true},
		ReminderHours:             24,
		DriveCheckIntervalSeconds: 600,
	}
}

func (s Settings) clone() Settings {
	s.Recipients = append([]string{}, s.Recipients...)
	return s
}

func (s Settings) driveInterval() time.Duration {
	return time.Duration(s.DriveCheckIntervalSeconds) * time.Second
}

func (s Settings) reminder() time.Duration {
	return time.Duration(s.ReminderHours) * time.Hour
}

// Problems of a single field (translated by the UI).
const (
	ProblemRequired           = "required"
	ProblemInvalid            = "invalid"
	ProblemRange              = "out_of_range"
	ProblemCredentialsNeedTLS = "credentials_need_tls"
	ProblemUserRequired       = "user_required"
	ProblemPasswordForServer  = "password_for_new_server"
)

// problems maps a field (JSON name) to what is wrong with it.
type problems map[string]string

func (p problems) add(field, problem string) {
	if _, ok := p[field]; !ok {
		p[field] = problem
	}
}

var hostPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*\.?$`)

// validate checks all fields. Mail server, sender and recipients may stay
// empty while notifications are off (complete is false).
func (s Settings) validate(passwordSet, complete bool) problems {
	p := problems{}
	switch {
	case s.Host == "":
		if complete {
			p.add("host", ProblemRequired)
		}
	case len(s.Host) > 253 || (net.ParseIP(s.Host) == nil && !hostPattern.MatchString(s.Host)):
		p.add("host", ProblemInvalid)
	}
	if s.Port < 1 || s.Port > 65535 {
		p.add("port", ProblemRange)
	}
	switch s.Security {
	case SecuritySTARTTLS, SecuritySMTPS:
	case SecurityNone:
		if s.User != "" || passwordSet {
			p.add("security", ProblemCredentialsNeedTLS)
		}
	default:
		p.add("security", ProblemInvalid)
	}
	switch {
	case len(s.User) > maxUserLen || hasControl(s.User):
		p.add("user", ProblemInvalid)
	case s.User == "" && passwordSet:
		p.add("user", ProblemUserRequired)
	case s.User != "" && !passwordSet && complete:
		p.add("password", ProblemRequired)
	}
	switch {
	case s.From == "":
		if complete {
			p.add("from", ProblemRequired)
		}
	case !validAddress(s.From):
		p.add("from", ProblemInvalid)
	}
	if len(s.Recipients) == 0 && complete {
		p.add("recipients", ProblemRequired)
	}
	if len(s.Recipients) > maxRecipients {
		p.add("recipients", ProblemRange)
	}
	seen := map[string]bool{}
	for _, r := range s.Recipients {
		if !validAddress(r) || seen[strings.ToLower(r)] {
			p.add("recipients", ProblemInvalid)
		}
		seen[strings.ToLower(r)] = true
	}
	if _, ok := locales[s.Language]; !ok {
		p.add("language", ProblemInvalid)
	}
	if s.ReminderHours < minReminderHours || s.ReminderHours > maxReminderHours {
		p.add("reminder_hours", ProblemRange)
	}
	if s.DriveCheckIntervalSeconds < minDriveIntervalSeconds || s.DriveCheckIntervalSeconds > maxDriveIntervalSeconds {
		p.add("drive_check_interval_seconds", ProblemRange)
	}
	return p
}

// validAddress accepts a bare ASCII address (no display name), so that it
// can go into the SMTP envelope and the headers as it is.
func validAddress(s string) bool {
	if len(s) > maxAddressLen || strings.ContainsAny(s, " \t\"<>(),;:\\") || hasControl(s) {
		return false
	}
	for _, r := range s {
		if r > 0x7e {
			return false
		}
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Name == "" && a.Address == s
}

func hasControl(s string) bool {
	return !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0
}

// storedSettings is the content of notifications.json. The password is
// stored only encrypted (secrets.Store).
type storedSettings struct {
	Version int `json:"version"`
	Settings
	PasswordEncrypted string `json:"password_encrypted,omitempty"`
}

func loadSettings(path string) (storedSettings, error) {
	st := storedSettings{Version: settingsVersion, Settings: DefaultSettings()}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	got := st
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		return st, fmt.Errorf("invalid JSON: %w", err)
	}
	if got.Version != settingsVersion {
		return st, fmt.Errorf("version %d is not supported (expected %d)", got.Version, settingsVersion)
	}
	if got.Recipients == nil {
		got.Recipients = []string{}
	}
	if p := got.validate(got.PasswordEncrypted != "", got.Enabled); len(p) > 0 {
		return st, fmt.Errorf("invalid values: %s", p)
	}
	return got, nil
}

// String lists the problems in a fixed order, without any values.
func (p problems) String() string {
	parts := make([]string, 0, len(p))
	for _, f := range sortedKeys(p) {
		parts = append(parts, f+": "+p[f])
	}
	return strings.Join(parts, ", ")
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, append(data, '\n'), fileMode)
}

// setAside renames an unreadable file, so that it is neither used nor lost.
func setAside(path string) {
	_ = os.Rename(path, filepath.Join(filepath.Dir(path), filepath.Base(path)+".invalid"))
}
