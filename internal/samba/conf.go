// SPDX-License-Identifier: AGPL-3.0-only

package samba

import (
	"context"
	"errors"
	"strings"

	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

// Section is one section of the configuration. The keys are in lower case.
type Section struct {
	Name   string
	Values map[string]string
}

// Conf is what Samba makes of its configuration, with all defaults.
type Conf struct {
	Global Section
	Shares []Section
}

// Check reads a configuration with testparm. A configuration that Samba does
// not accept is an error with a message (Message). Some errors, e.g. a domain
// member without a realm, still come with the values: then both are returned.
func Check(ctx context.Context, r sysexec.Runner, path string) (*Conf, error) {
	out, err := r.Run(ctx, TestparmPath, "-s", "-v", path)
	if err != nil {
		c, _ := parseConf(string(out))
		return c, err
	}
	return parseConf(string(out))
}

func parseConf(out string) (*Conf, error) {
	c := &Conf{}
	var all []*Section
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if name, ok := strings.CutPrefix(line, "["); ok && strings.HasSuffix(name, "]") {
			all = append(all, &Section{Name: strings.TrimSuffix(name, "]"), Values: map[string]string{}})
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || len(all) == 0 {
			return nil, errors.New("testparm: unexpected output")
		}
		all[len(all)-1].Values[strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(value)
	}
	for _, s := range all {
		if strings.EqualFold(s.Name, "global") {
			c.Global = *s
		} else {
			c.Shares = append(c.Shares, *s)
		}
	}
	if c.Global.Values == nil {
		return nil, errors.New("testparm: no global section")
	}
	return c, nil
}

// Share returns a share by its name, or nil. Names are not case-sensitive.
func (c *Conf) Share(name string) *Section {
	for i := range c.Shares {
		if strings.EqualFold(c.Shares[i].Name, name) {
			return &c.Shares[i]
		}
	}
	return nil
}

// Value is the effective value of a share: testparm leaves out what is the
// same as the default in [global].
func (c *Conf) Value(s *Section, key string) string {
	if v, ok := s.Values[key]; ok {
		return v
	}
	return c.Global.Values[key]
}

// True reports whether a value is yes.
func True(v string) bool { return strings.EqualFold(v, "yes") }

// Message is the part of the error output of a program that says what is
// wrong, for display.
func Message(err error) string {
	var ce *sysexec.CommandError
	if !errors.As(err, &ce) {
		return ""
	}
	var out []string
	for line := range strings.Lines(ce.Stderr) {
		line = strings.TrimSpace(strings.ToValidUTF8(line, "?"))
		// testparm 4.22 crashes after the error; that is no help.
		if strings.HasPrefix(line, "talloc:") || strings.HasPrefix(line, "=====") {
			break
		}
		if line == "" || strings.HasPrefix(line, "Load smb config") || strings.HasPrefix(line, "NOTE:") || strings.HasPrefix(line, "Weak crypto") || strings.HasPrefix(line, "WARNING:") {
			continue
		}
		if out = append(out, line); len(out) == 3 {
			break
		}
	}
	return strings.Join(out, " ")
}
