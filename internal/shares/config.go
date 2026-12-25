// SPDX-License-Identifier: AGPL-3.0-only

package shares

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hamstor-nas/hamstor/internal/accounts"
)

// ConfPath is the only file hamstor writes for Samba, besides one line in
// smb.conf. It is the only place where the shares are kept: each section has a
// comment line with the share as JSON, and the rest of the file follows from
// these lines. So it can be checked whether somebody has changed the file.
const ConfPath = "/etc/samba/hamstor.conf"

// SmbConfPath is the configuration of the admin.
const SmbConfPath = "/etc/samba/smb.conf"

// confVersion changes with the fixed settings below.
const confVersion = 2

const (
	keyEncrypt = "server smb encrypt"
	// encryptRequired may replace our value: it is stricter.
	encryptRequired = "required"
)

const (
	headerPrefix = "# hamstor-version: "
	sharePrefix  = "# hamstor-share: "
)

// Types of Access.
const (
	TypeUser  = "user"
	TypeGroup = "group"
)

// Share is one SMB share.
type Share struct {
	Name string `json:"name"`
	// Dataset is the ZFS file system, Path where it was mounted when the
	// share was created.
	Dataset string `json:"dataset"`
	Path    string `json:"path"`
	Comment string `json:"comment"`
	// ReadOnly takes away the write access of everybody. Access keeps it,
	// for when the switch is turned off again.
	ReadOnly bool     `json:"read_only"`
	Access   []Access `json:"access"`
}

// Access is the right of a user or group. Without Write it is read-only. If
// several apply to somebody, the highest counts.
type Access struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Write bool   `json:"write"`
}

// setting is one line of the configuration and what testparm makes of it.
type setting struct{ key, value, effective string }

// globalSettings apply to the whole server, also to shares in smb.conf. The
// reasons are in docs/SHARES.md.
var globalSettings = []setting{
	{"server role", "standalone server", ""},
	{"passdb backend", "tdbsam", ""},
	{"server min protocol", "SMB3_00", ""},
	{"server max protocol", "SMB3", ""},
	{"server signing", "mandatory", "required"},
	{keyEncrypt, "desired", ""},
	{"ntlm auth", "ntlmv2-only", ""},
	{"smb ports", "445", ""},
	{"disable netbios", "yes", ""},
	{"map to guest", "never", ""},
	{"restrict anonymous", "2", ""},
	{"usershare max shares", "0", ""},
	{"usershare allow guests", "no", ""},
	{"load printers", "no", ""},
	{"printing", "bsd", ""},
	{"printcap name", "/dev/null", ""},
	{"disable spoolss", "yes", ""},
	{"unix password sync", "no", ""},
	{"pam password change", "no", ""},
	{"allow insecure wide links", "no", ""},
}

// switchedOff are the special sections of Debian's smb.conf. They are merged
// with those there.
var switchedOff = []struct {
	name  string
	lines []string
}{
	{"homes", []string{"available = no"}},
	{"printers", []string{"available = no", "path = /var/tmp", "printable = yes"}},
	{"print$", []string{"available = no", "path = /var/lib/samba/printers"}},
}

// settings are the lines of a share. Those that repeat a default are there
// because smb.conf can change the default for all shares.
func (s Share) settings() []setting {
	var valid, read, write []string
	for _, a := range s.Access {
		name := a.Name
		if a.Type == TypeGroup {
			name = "+" + name // a group of the system, never a netgroup
		}
		valid = append(valid, name)
		if a.Write && !s.ReadOnly {
			write = append(write, name)
		} else {
			read = append(read, name)
		}
	}
	list := func(names []string) string { return strings.Join(names, ", ") }
	return []setting{
		{"comment", s.Comment, ""},
		{"path", s.Path, ""},
		{"available", "yes", ""},
		{"browseable", "yes", ""},
		{"printable", "no", ""},
		{"guest ok", "no", ""},
		{"guest only", "no", ""},
		{"read only", "yes", ""},
		{"valid users", list(valid), ""},
		{"invalid users", "", ""},
		{"read list", list(read), ""},
		{"write list", list(write), ""},
		{"admin users", "", ""},
		{"force user", "", ""},
		{"force group", "", ""},
		{"inherit permissions", "yes", ""},
		{"map archive", "no", ""},
		{"wide links", "no", ""},
	}
}

func writeSettings(b *strings.Builder, list []setting) {
	for _, s := range list {
		b.WriteString(strings.TrimRight("\t"+s.key+" = "+s.value, " ") + "\n")
	}
}

// render returns the file for the shares.
func render(shares []Share) []byte {
	var b strings.Builder
	b.WriteString("# SMB shares of hamstor. Do not edit: use the page \"Shares\".\n")
	fmt.Fprintf(&b, "%s%d\n", headerPrefix, confVersion)
	b.WriteString("\n[global]\n")
	writeSettings(&b, globalSettings)
	for _, o := range switchedOff {
		b.WriteString("\n[" + o.name + "]\n")
		for _, l := range o.lines {
			b.WriteString("\t" + l + "\n")
		}
	}
	for _, s := range sorted(shares) {
		b.WriteString("\n" + s.section())
	}
	// What follows the include line in smb.conf belongs to [global] again;
	// without this, a global line there (e.g. server smb encrypt = required,
	// see docs/SHARES.md) would end up in the last share.
	b.WriteString("\n[global]\n")
	return []byte(b.String())
}

// section is the part of the file for one share.
func (s Share) section() string {
	var b strings.Builder
	var line bytes.Buffer
	enc := json.NewEncoder(&line)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // a struct of strings; ends with a line break
	b.WriteString("[" + s.Name + "]\n" + sharePrefix + line.String())
	writeSettings(&b, s.settings())
	return b.String()
}

func sorted(shares []Share) []Share {
	out := slices.Clone(shares)
	slices.SortFunc(out, func(a, b Share) int { return cmp.Compare(a.Name, b.Name) })
	for i := range out {
		out[i].Access = sortedAccess(out[i].Access)
	}
	return out
}

func sortedAccess(list []Access) []Access {
	out := slices.Clone(list)
	slices.SortFunc(out, func(a, b Access) int {
		return cmp.Or(cmp.Compare(b.Type, a.Type), cmp.Compare(a.Name, b.Name)) // users first
	})
	return out
}

// fileState says how the file fits to this version of hamstor.
type fileState int

const (
	fileMissing fileState = iota
	fileOK
	// fileOutdated: written by another version; the shares are fine.
	fileOutdated
	// fileModified: changed by hand. The shares are read, but nothing is
	// written.
	fileModified
)

// errConf: the file has no valid list of shares.
var errConf = errors.New("not a list of shares of hamstor")

// readConf reads the shares of the file.
func readConf(path string) ([]Share, fileState, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fileMissing, nil
	}
	if err != nil {
		return nil, fileModified, err
	}
	shares, version, err := parseConf(data)
	if err != nil {
		return nil, fileModified, err
	}
	switch {
	case bytes.Equal(render(shares), data):
		return shares, fileOK, nil
	case version != confVersion:
		return shares, fileOutdated, nil
	}
	return shares, fileModified, nil
}

func parseConf(data []byte) ([]Share, int, error) {
	version := 0
	shares := []Share{}
	for line := range strings.Lines(string(data)) {
		line = strings.TrimRight(line, "\r\n")
		if v, ok := strings.CutPrefix(line, headerPrefix); ok {
			if _, err := fmt.Sscanf(v, "%d", &version); err != nil {
				return nil, 0, errConf
			}
			continue
		}
		v, ok := strings.CutPrefix(line, sharePrefix)
		if !ok {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(v))
		dec.DisallowUnknownFields()
		var s Share
		if err := dec.Decode(&s); err != nil || !s.valid() || findShare(shares, s.Name) != nil {
			return nil, 0, errConf
		}
		shares = append(shares, s)
	}
	if version < 1 {
		return nil, 0, errConf
	}
	return shares, version, nil
}

func findShare(list []Share, name string) *Share {
	for i := range list {
		if strings.EqualFold(list[i].Name, name) {
			return &list[i]
		}
	}
	return nil
}

var namePattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// ValidName reports whether a share can have this name.
func ValidName(s string) bool { return namePattern.MatchString(s) && s[0] != '-' }

// reservedNames have a meaning for Samba or Windows. Names with "$" are not
// valid anyway.
var reservedNames = []string{
	"global", "homes", "printers", "print", "ipc", "admin", "netlogon", "sysvol", "profiles", "printer",
	"con", "prn", "aux", "nul", "lpt1", "com1", "pipe", "mailslot", "davwwwroot",
}

func reservedName(s string) bool { return slices.Contains(reservedNames, s) }

// maxComment is the limit for a comment, in characters.
const maxComment = 64

// ValidComment: "%" starts a variable for Samba, "\" at the end joins lines, and
// quotes are removed.
func ValidComment(s string) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= maxComment && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "%\\\"`$;#=[]") &&
		!strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

// pathPattern has no characters that mean something in smb.conf.
var pathPattern = regexp.MustCompile(`^(/[A-Za-z0-9_.:+@-]+)+$`)

// systemPaths are never shared, nor what is below, nor what contains them.
var systemPaths = []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/root", "/run", "/sbin", "/sys", "/tmp", "/usr", "/var"}

func validPath(p string) bool {
	return len(p) <= 255 && pathPattern.MatchString(p) && !strings.Contains(p+"/", "/../") && !strings.Contains(p+"/", "/./")
}

func systemPath(p string) bool {
	return slices.ContainsFunc(systemPaths, func(s string) bool {
		return strings.HasPrefix(p+"/", s+"/") || strings.HasPrefix(s+"/", p+"/")
	})
}

// maxAccess limits the users and groups of a share.
const maxAccess = 200

func validAccess(list []Access) bool {
	seen := map[Access]bool{}
	for _, a := range list {
		key := Access{Type: a.Type, Name: a.Name}
		if a.Type != TypeUser && a.Type != TypeGroup || !accounts.ValidName(a.Name) || seen[key] {
			return false
		}
		seen[key] = true
	}
	// Without a name, "valid users" would let everybody in.
	return len(list) > 0 && len(list) <= maxAccess
}

// valid checks a share of the file.
func (s Share) valid() bool {
	return ValidName(s.Name) && !reservedName(s.Name) && validPath(s.Path) && !systemPath(s.Path) && ValidComment(s.Comment) && validAccess(s.Access) &&
		s.Dataset != "" && !strings.ContainsFunc(s.Dataset, unicode.IsControl)
}
