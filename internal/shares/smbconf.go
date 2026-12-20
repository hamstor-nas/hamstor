// SPDX-License-Identifier: AGPL-3.0-only

package shares

import (
	"errors"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"syscall"

	"github.com/hamstor-nas/hamstor/internal/samba"
)

// smb.conf belongs to the admin. hamstor adds at most one line to it, and only
// if the file is simple enough to see where; otherwise the admin gets the line
// to add.

// Why the line cannot be added.
const (
	ManualMissing  = "smb_conf_missing"
	ManualFile     = "smb_conf_special_file" // a link, or not owned by root
	ManualEncoding = "smb_conf_encoding"
	ManualGlobal   = "smb_conf_global" // no [global], or several
	ManualInclude  = "smb_conf_include"
)

// includeLine is what hamstor adds, without the indentation.
func includeLine(conf string) string { return "include = " + conf }

const maxSmbConf = 1 << 20

// smbConf is the content of smb.conf.
type smbConf struct {
	text string
	mode os.FileMode
	// included: the line is there. manual is why it cannot be added.
	included bool
	manual   string
	// insert is where it would go.
	insert int
}

func readSmbConf(path, conf string) (smbConf, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return smbConf{manual: ManualMissing}, nil
	}
	if err != nil {
		return smbConf{}, err
	}
	if fi.Size() > maxSmbConf {
		return smbConf{manual: ManualFile}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return smbConf{}, err
	}
	c := scanSmbConf(data, conf)
	c.mode = fi.Mode().Perm()
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !c.included && (!fi.Mode().IsRegular() || !ok || int(st.Uid) != os.Geteuid()) {
		c.manual = ManualFile
	}
	return c, nil
}

// confLine is one logical line: key and value, or a section.
type confLine struct {
	section, key, value string
	end                 int // offset behind it
}

// confLines splits the text as Samba does: a "\" at the end continues a line,
// also that of a comment.
func confLines(text string) []confLine {
	var out []confLine
	offset, joined := 0, ""
	for raw := range strings.Lines(text) {
		offset += len(raw)
		line := strings.TrimRight(raw, " \t\r\n")
		if rest, ok := strings.CutSuffix(line, "\\"); ok {
			joined += rest
			continue
		}
		line, joined = strings.TrimSpace(joined+line), ""
		l := confLine{end: offset}
		switch {
		case line == "" || line[0] == '#' || line[0] == ';':
			continue
		case line[0] == '[':
			name, _, _ := strings.Cut(line[1:], "]")
			l.section = strings.ToLower(strings.Join(strings.Fields(name), " "))
			if l.section == "" {
				l.section = "?"
			}
		default:
			key, value, _ := strings.Cut(line, "=")
			// Samba ignores case and spaces in names.
			l.key, l.value = strings.ToLower(strings.Join(strings.Fields(key), "")), strings.Trim(strings.TrimSpace(value), `"`)
		}
		out = append(out, l)
	}
	return out
}

// oddComment: not every parser agrees on whether a comment can be continued.
var oddComment = regexp.MustCompile(`(?m)^[ \t]*[#;].*\\[ \t]*$`)

func scanSmbConf(data []byte, conf string) smbConf {
	c := smbConf{text: string(data)}
	if strings.ContainsAny(c.text, "\x00\r") || oddComment.MatchString(c.text) {
		c.manual = ManualEncoding
	}
	section, globals := "", 0
	for _, l := range confLines(c.text) {
		switch {
		case l.section != "":
			section = l.section
			if section == "global" {
				globals++
				c.insert = l.end
			}
		case section == "":
			c.manual = ManualGlobal // settings before the first section
		case section == "global":
			c.insert = l.end
			switch {
			case l.key == "include" && l.value == conf:
				c.included = true
			case l.key == "configfile", l.key == "configbackend", l.key == "include" && l.value == "registry":
				c.manual = ManualInclude
			}
		}
	}
	if globals != 1 {
		c.manual = ManualGlobal
	}
	return c
}

// withInclude returns the text with the line for conf.
func (c smbConf) withInclude(conf string) string {
	head := c.text[:c.insert]
	if !strings.HasSuffix(head, "\n") {
		head += "\n"
	}
	return head + "   " + includeLine(conf) + "\n" + c.text[c.insert:]
}

// replaceInclude returns the text with another file in place of conf, or
// without the line if it is empty.
func (c smbConf) replaceInclude(conf, with string) string {
	var b strings.Builder
	start := 0
	for _, l := range confLines(c.text) {
		if l.key == "include" && l.value == conf {
			begin := strings.LastIndex(strings.TrimRight(c.text[:l.end], "\n"), "\n") + 1
			b.WriteString(c.text[start:begin])
			if with != "" {
				b.WriteString(includeLine(with) + "\n")
			}
			start = l.end
		}
	}
	return b.String() + c.text[start:]
}

// Problems of the effective configuration.
const (
	// ProblemSetting: smb.conf changes a setting that hamstor needs.
	ProblemSetting = "setting_overridden"
	// ProblemShare: smb.conf has a section with the name of a share.
	ProblemShare = "share_overridden"
	// ProblemGuest: a share of smb.conf lets in guests.
	ProblemGuest = "guest_share"
	// ProblemRole: not a server on its own, e.g. a member of a domain.
	ProblemRole = "server_role"
	// ProblemPassdb: the passwords are not in Samba's own database.
	ProblemPassdb = "passdb_backend"
	// ProblemEncrypt: smb.conf requires encryption, and our line after it would
	// only ask for it.
	ProblemEncrypt = "encryption_lowered"
	// ProblemInvalid: Samba does not accept the configuration.
	ProblemInvalid = "configuration_invalid"
)

// Problem is something the admin has to solve.
type Problem = samba.Problem

// verify compares the effective configuration with what the file says.
func verify(c *samba.Conf, shares []Share) []Problem {
	out := []Problem{}
	for _, s := range globalSettings {
		if !s.holds(c.Global.Values[s.key]) {
			out = append(out, Problem{Code: ProblemSetting, Detail: s.key})
		}
	}
	for _, s := range switchedOff {
		if sec := c.Share(s.name); sec == nil || samba.True(c.Value(sec, "available")) {
			out = append(out, Problem{Code: ProblemSetting, Detail: "[" + s.name + "]"})
		}
	}
	for _, share := range sorted(shares) {
		sec := c.Share(share.Name)
		if sec == nil {
			out = append(out, Problem{Code: ProblemShare, Detail: share.Name})
			continue
		}
		for _, s := range share.settings() {
			if !s.holds(c.Value(sec, s.key)) {
				out = append(out, Problem{Code: ProblemShare, Detail: share.Name + ": " + s.key})
			}
		}
	}
	for _, f := range foreign(c, shares) {
		if f.Guest {
			out = append(out, Problem{Code: ProblemGuest, Detail: f.Name})
		}
	}
	return out
}

// holds compares a value with that of testparm. Lists are printed with spaces.
func (s setting) holds(got string) bool {
	want := s.value
	if s.effective != "" {
		want = s.effective
	}
	norm := func(v string) string {
		return strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(v, ",", " ")), " "))
	}
	return norm(got) == norm(want) || s.key == keyEncrypt && norm(got) == encryptRequired
}

// Foreign is a share of smb.conf.
type Foreign struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Guest bool   `json:"guest"`
}

// foreign lists the shares that are not from hamstor.
func foreign(c *samba.Conf, shares []Share) []Foreign {
	out := []Foreign{}
	for i := range c.Shares {
		s := &c.Shares[i]
		if findShare(shares, s.Name) != nil || !samba.True(c.Value(s, "available")) {
			continue
		}
		out = append(out, Foreign{Name: s.Name, Path: c.Value(s, "path"),
			Guest: samba.True(c.Value(s, "guest ok")) || samba.True(c.Value(s, "guest only"))})
	}
	return out
}

// requiresEncryption reports whether the admin has decided that all clients must
// encrypt.
func requiresEncryption(c *samba.Conf) bool {
	return strings.EqualFold(c.Global.Values[keyEncrypt], encryptRequired)
}

// checkBase checks smb.conf without the file of hamstor: servers that work in
// another way are not taken over.
func checkBase(c *samba.Conf) *Problem {
	g := c.Global.Values
	if role := strings.ToLower(g["server role"]); role != "auto" && role != "standalone server" {
		return &Problem{Code: ProblemRole, Detail: g["server role"]}
	}
	if sec := strings.ToLower(g["security"]); sec != "auto" && sec != "user" {
		// Samba is a member of the domain then, whatever the role says.
		return &Problem{Code: ProblemRole, Detail: "security = " + g["security"]}
	}
	if samba.True(g["domain logons"]) {
		return &Problem{Code: ProblemRole, Detail: "domain logons = yes"}
	}
	if db := strings.ToLower(g["passdb backend"]); db != "tdbsam" {
		// Without the value: it can be the address of a directory server.
		return &Problem{Code: ProblemPassdb}
	}
	return nil
}
