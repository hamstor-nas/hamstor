// SPDX-License-Identifier: AGPL-3.0-only

package accounts

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Numbers (UID and GID) an account or group of hamstor can have. Without a
// number in the request, the search starts at FirstNumber.
const (
	MinNumber   = 1000
	MaxNumber   = 59999
	FirstNumber = 10000
	// nobody is never shown or changed.
	nobody = 65534
)

// MaxDisplayName is the length of a display name in characters.
const MaxDisplayName = 64

// PackageGroup is the login group the package creates. It is protected also
// if auth.admin_group names another one.
const PackageGroup = "hamstor-admin"

var namePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// ValidName reports whether a name can be given to a new account or group.
func ValidName(name string) bool { return namePattern.MatchString(name) }

// reserved are names of system accounts and groups that can come with a
// package later. The package would take over an account that already has the
// name instead of creating its own.
var reserved = []string{
	"root", "daemon", "bin", "sys", "sync", "games", "man", "lp", "mail", "news", "uucp", "proxy", "www-data", "backup", "list", "irc",
	"nobody", "nogroup", "admin", "administrator", "adm", "sudo", "wheel", "operator", "staff", "users", "user", "shadow", "utmp", "disk",
	"tape", "tty", "dialout", "cdrom", "floppy", "audio", "video", "render", "input", "kvm", "kmem", "plugdev", "netdev", "src", "sgx",
	"crontab", "ssh", "sshd", "_ssh", "_apt", "_chrony", "_rpc", "messagebus", "polkitd", "avahi", "dnsmasq", "uuidd", "tcpdump", "tss",
	"docker", "podman", "lxd", "incus", "incus-admin", "libvirt", "libvirt-qemu", "qemu", "samba", "sambashare", "smbguest", "nfs", "statd",
	"ftp", "postgres", "mysql", "mariadb", "redis", "mongodb", "nginx", "apache", "caddy", "postfix", "postdrop", "dovecot", "exim",
	"nut", "grafana", "prometheus", "jellyfin", "plex", "emby", "minidlna", "nextcloud", "syncthing", "gitea", "git", "zfs",
}

// reservedName reports whether a name is kept for the system. admin are the
// names of the login groups.
func reservedName(name string, admin []string) bool {
	return slices.Contains(reserved, name) || slices.Contains(admin, name) ||
		strings.HasPrefix(name, "hamstor") || strings.HasPrefix(name, "systemd")
}

// ValidDisplayName reports whether a text fits into the first field of the
// comment of an account (GECOS). ":" and "," separate fields there.
func ValidDisplayName(s string) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= MaxDisplayName && strings.TrimSpace(s) == s &&
		!strings.ContainsAny(s, ":,") && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

// The mark of an account is the last field of its comment, "hamstor=<id>".
// Only root can change that field; programs show the first one as the name.
var markPattern = regexp.MustCompile(`^hamstor=([0-9a-f]{16})$`)

func comment(display, id string) string { return display + ",,,,hamstor=" + id }

// parseComment splits a comment into the display name and the ID of the mark,
// which is empty if there is none.
func parseComment(s string) (display, id string) {
	f := strings.SplitN(s, ",", 5)
	if len(f) == 5 {
		if m := markPattern.FindStringSubmatch(f[4]); m != nil {
			id = m[1]
		}
	}
	return f[0], id
}
