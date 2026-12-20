// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxPoolNameLen is the longest accepted pool name (ZFS allows names
// shorter than 256 bytes).
const MaxPoolNameLen = 255

// maxTextLen bounds other strings taken from zpool output (vdev names,
// paths).
const maxTextLen = 1024

// ValidPoolName reports whether name follows the ZFS rules for pool names
// (zpool_name_valid in OpenZFS): it starts with a letter and contains only
// letters, digits, '_', '-', '.', ':' and spaces. Names starting with
// "mirror", "raidz", "draid" or "spare", the name "log" and names like
// "c0..." (c followed by a digit) are reserved.
func ValidPoolName(name string) bool {
	if name == "" || len(name) > MaxPoolNameLen {
		return false
	}
	first := name[0]
	if !(first >= 'a' && first <= 'z' || first >= 'A' && first <= 'Z') {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '_' || c == '-' || c == '.' || c == ':' || c == ' ':
		default:
			return false
		}
	}
	for _, reserved := range []string{"mirror", "raidz", "draid", "spare"} {
		if strings.HasPrefix(name, reserved) {
			return false
		}
	}
	if name == "log" {
		return false
	}
	if name[0] == 'c' && len(name) > 1 && name[1] >= '0' && name[1] <= '9' {
		return false
	}
	return true
}

// cleanText makes a string from zpool output safe to pass on: invalid
// UTF-8 and control characters are replaced and the length is limited.
// HTML escaping is the job of the frontend (Svelte escapes all text).
func cleanText(s string) string {
	if len(s) > maxTextLen {
		s = s[:maxTextLen]
	}
	if utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range strings.ToValidUTF8(s, "�") {
		if unicode.IsControl(r) {
			r = '�'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// maxMessageLen bounds the "status" and "action" texts of a pool.
const maxMessageLen = 4096

// cleanMessage makes a multi-line text from ZFS ("status", "action") safe
// to pass on as plain text: line breaks are kept, the tab that zpool puts
// after each line break is removed, other control characters are dropped,
// and the length is limited. Returns "" for absent or blank text.
func cleanMessage(s string) string {
	if len(s) > maxMessageLen {
		s = s[:maxMessageLen]
	}
	s = strings.ToValidUTF8(s, "\uFFFD")
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, line := range lines {
		line = strings.Map(func(r rune) rune {
			if r == '\t' {
				return ' '
			}
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, line)
		lines[i] = strings.TrimSpace(line)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// cleanHealth maps a state from zpool output to a known value.
func cleanHealth(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if knownHealth[s] {
		return s
	}
	return HealthUnknown
}

// cleanFeature maps the state of a pool feature to a known value or "unknown".
func cleanFeature(s string) string {
	switch s {
	case "enabled", "active", "disabled":
		return s
	}
	return "unknown"
}

// cleanVdevType maps a vdev type to a known value or "unknown".
func cleanVdevType(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if knownVdevTypes[s] {
		return s
	}
	return "unknown"
}
