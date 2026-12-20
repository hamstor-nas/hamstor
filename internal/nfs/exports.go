// SPDX-License-Identifier: AGPL-3.0-only

package nfs

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Entry is an export in a file of the admin. hamstor only shows it; the parser
// is tolerant and does not check what exportfs would accept.
type Entry struct {
	// File is the name of the file, Path the exported directory.
	File string `json:"file"`
	Path string `json:"path"`
	// Clients as written, with their options.
	Clients []string `json:"clients"`
	// Options of all clients together, also the defaults ("-ro").
	options []string
}

// Sec reports whether a client of the entry uses another security flavor than
// sys, e.g. Kerberos.
func (e Entry) Sec() bool {
	for _, o := range e.options {
		if v, ok := strings.CutPrefix(o, "sec="); ok {
			for f := range strings.SplitSeq(v, ":") {
				if f != "sys" {
					return true
				}
			}
		}
	}
	return false
}

// Root reports whether the entry is the root of NFSv4 (fsid=0 or fsid=root):
// the paths of all other exports would then be relative to it.
func (e Entry) Root() bool {
	return slices.Contains(e.options, "fsid=0") || slices.Contains(e.options, "fsid=root")
}

// Crossmnt reports whether file systems below the path are reachable, too.
func (e Entry) Crossmnt() bool {
	return slices.Contains(e.options, "crossmnt") || slices.Contains(e.options, "nohide")
}

const (
	maxEntries   = 1000
	maxFileBytes = 1 << 20
)

// ReadEntries reads the exports of /etc/exports and of the files in its
// directory /etc/exports.d, but not the file skip. A file that cannot be read
// is an error.
func ReadEntries(main, dir, skip string) ([]Entry, error) {
	files := []string{main}
	names, err := filepath.Glob(filepath.Join(dir, "*.exports"))
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	files = append(files, names...)
	var out []Entry
	for _, f := range files {
		if f == skip {
			continue
		}
		fi, err := os.Stat(f)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if fi.Size() > maxFileBytes {
			return nil, os.ErrInvalid
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		for _, e := range ParseEntries(string(data)) {
			if len(out) == maxEntries {
				return out, nil
			}
			e.File = f
			out = append(out, e)
		}
	}
	return out, nil
}

// ParseEntries reads the text of an exports file (exports(5)).
func ParseEntries(text string) []Entry {
	text = strings.ToValidUTF8(text, "?")
	var out []Entry
	joined := ""
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		if rest, ok := strings.CutSuffix(line, "\\"); ok {
			joined += rest + " "
			continue
		}
		line, joined = joined+line, ""
		words := split(line)
		if len(words) == 0 {
			continue
		}
		e := Entry{Path: unescape(words[0]), Clients: []string{}}
		for _, w := range words[1:] {
			if o, ok := strings.CutPrefix(w, "-"); ok {
				e.options = append(e.options, strings.Split(o, ",")...)
				continue
			}
			e.Clients = append(e.Clients, w)
			if _, o, ok := strings.Cut(w, "("); ok {
				e.options = append(e.options, strings.Split(strings.TrimSuffix(o, ")"), ",")...)
			}
		}
		out = append(out, e)
	}
	return out
}

// split cuts a line into words; "#" starts a comment, quotes keep spaces.
func split(line string) []string {
	var words []string
	var w strings.Builder
	quoted, in := false, false
	for _, r := range line {
		switch {
		case r == '"':
			quoted, in = !quoted, true
		case !quoted && r == '#' && !in:
			return words
		case !quoted && (r == ' ' || r == '\t'):
			if in {
				words = append(words, w.String())
				w.Reset()
				in = false
			}
		default:
			w.WriteRune(r)
			in = true
		}
	}
	if in {
		words = append(words, w.String())
	}
	return words
}

// unescape turns "\040" into a space, as exportfs does.
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	if !utf8.ValidString(b.String()) {
		return strings.ToValidUTF8(b.String(), "?")
	}
	return b.String()
}
