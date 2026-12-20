// SPDX-License-Identifier: AGPL-3.0-only

// Package samba runs the tools of Samba for the modules accounts and shares:
// the password database, the open sessions, the check of the configuration and
// the service. It has no API of its own. Seen with Samba 4.22 (Debian 13).
package samba

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hamstor-nas/hamstor/internal/secrets"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

// Programs.
const (
	SmbdPath       = "/usr/sbin/smbd"
	SmbpasswdPath  = "/usr/bin/smbpasswd"
	PdbeditPath    = "/usr/bin/pdbedit"
	SmbstatusPath  = "/usr/bin/smbstatus"
	SmbcontrolPath = "/usr/bin/smbcontrol"
	TestparmPath   = "/usr/bin/testparm"
	SystemctlPath  = "/usr/bin/systemctl"
)

// Installed reports whether the file server and its tools are there.
func Installed() bool {
	for _, p := range []string{SmbdPath, SmbpasswdPath, PdbeditPath, SmbstatusPath, SmbcontrolPath, TestparmPath} {
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// Length of a password in characters. smbpasswd reads at most 255 bytes.
const (
	MinPassword      = 12
	MaxPassword      = 128
	maxPasswordBytes = 250
)

// Why a password is refused.
const (
	PasswordTooShort = "smb_password_too_short"
	PasswordTooLong  = "smb_password_too_long"
	PasswordInvalid  = "smb_password_invalid"
)

// CheckPassword returns why a password is refused, or "". A line break would
// end the input of smbpasswd early.
func CheckPassword(p secrets.Secret) string {
	s := p.Reveal()
	switch n := utf8.RuneCountInString(s); {
	case !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl):
		return PasswordInvalid
	case n < MinPassword:
		return PasswordTooShort
	case n > MaxPassword || len(s) > maxPasswordBytes:
		return PasswordTooLong
	}
	return ""
}

// Arguments for the password database. Names are valid account names: they
// never start with "-".

// SetPasswordArgs sets the password of an account and adds it if necessary.
// The password comes from stdin (PasswordInput). Samba also enables a disabled
// account then.
func SetPasswordArgs(name string) []string { return []string{"-s", "-a", name} }

// EnableArgs and DisableArgs are for smbpasswd, too.
func EnableArgs(name string) []string  { return []string{"-e", name} }
func DisableArgs(name string) []string { return []string{"-d", name} }

// RemoveArgs is for pdbedit: smbpasswd -x needs the Linux account.
func RemoveArgs(name string) []string { return []string{"-x", "-u", name} }

// PasswordInput is what smbpasswd -s reads: the password twice.
func PasswordInput(p secrets.Secret) secrets.Secret {
	return secrets.NewSecret(p.Reveal() + "\n" + p.Reveal() + "\n")
}

// Users returns the accounts of the password database and whether they are
// enabled. The output has no password hashes (unlike pdbedit -w).
func Users(ctx context.Context, r sysexec.Runner) (map[string]bool, error) {
	out, err := r.Run(ctx, PdbeditPath, "-L", "-v")
	if err != nil {
		return nil, err
	}
	return parseUsers(string(out))
}

func parseUsers(out string) (map[string]bool, error) {
	users := map[string]bool{}
	name := ""
	for line := range strings.Lines(out) {
		key, value, ok := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		switch {
		case !ok:
		case key == "Unix username":
			if name != "" {
				return nil, fmt.Errorf("pdbedit: %q has no flags", name)
			}
			name = value
		case key == "Account Flags":
			flags, isFlags := strings.CutPrefix(value, "[")
			if name == "" || !isFlags {
				return nil, errors.New("pdbedit: flags without an account")
			}
			users[name] = !strings.Contains(flags, "D")
			name = ""
		}
	}
	if name != "" {
		return nil, fmt.Errorf("pdbedit: %q has no flags", name)
	}
	return users, nil
}

// Sessions are the open connections.
type Sessions struct {
	// PIDs of the server processes of a user.
	PIDs map[string][]string
	// Shares is the number of connections of each share.
	Shares map[string]int
}

// ReadSessions asks for the open connections; none if smbd does not run.
func ReadSessions(ctx context.Context, r sysexec.Runner) (Sessions, error) {
	out, err := r.Run(ctx, SmbstatusPath, "--json")
	if err != nil {
		return Sessions{}, err
	}
	return parseSessions(out)
}

func parseSessions(out []byte) (Sessions, error) {
	var raw struct {
		Sessions map[string]struct {
			Username string `json:"username"`
			Server   struct {
				PID string `json:"pid"`
			} `json:"server_id"`
		} `json:"sessions"`
		Tcons map[string]struct {
			Service string `json:"service"`
		} `json:"tcons"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return Sessions{}, fmt.Errorf("smbstatus: %w", err)
	}
	s := Sessions{PIDs: map[string][]string{}, Shares: map[string]int{}}
	for _, v := range raw.Sessions {
		if n, err := strconv.ParseUint(v.Server.PID, 10, 31); err != nil || n < 2 {
			return Sessions{}, errors.New("smbstatus: invalid process number")
		}
		if !slices.Contains(s.PIDs[v.Username], v.Server.PID) {
			s.PIDs[v.Username] = append(s.PIDs[v.Username], v.Server.PID)
		}
	}
	for _, v := range raw.Tcons {
		s.Shares[v.Service]++
	}
	return s, nil
}

// EndSessions closes the connections of a user: a changed password or a
// disabled account only matters for new ones. Another user on the same client
// can be disconnected, too; clients connect again by themselves.
func EndSessions(ctx context.Context, r sysexec.Runner, name string) error {
	s, err := ReadSessions(ctx, r)
	if err != nil {
		return err
	}
	for _, pid := range s.PIDs[name] {
		// Fails if the client has left in the meantime.
		_, _ = r.Run(ctx, SmbcontrolPath, pid, "shutdown")
	}
	if len(s.PIDs[name]) == 0 {
		return nil
	}
	if s, err = ReadSessions(ctx, r); err != nil {
		return err
	}
	if len(s.PIDs[name]) > 0 {
		return errors.New("a connection is still open")
	}
	return nil
}

// CodeNotInstalled: the programs of Samba are not there.
const CodeNotInstalled = "samba_not_installed"

// Problem is something in the configuration that the admin has to solve.
type Problem struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// Blocked is why the password database of Samba is not used: hamstor has not
// set Samba up, or the passwords may be somewhere else.
type Blocked struct {
	Code     string    `json:"code"`
	Message  string    `json:"message,omitempty"`
	Problems []Problem `json:"problems,omitempty"`
}

// Service is the state of smbd.
type Service struct {
	Running bool `json:"running"`
	// Enabled: started at boot.
	Enabled bool `json:"enabled"`
}

// ServiceState asks systemd about smbd.
func ServiceState(ctx context.Context, r sysexec.Runner) (Service, error) {
	out, err := r.Run(ctx, SystemctlPath, "show", "smbd.service", "--property=ActiveState,UnitFileState")
	if err != nil {
		return Service{}, err
	}
	var s Service
	for line := range strings.Lines(string(out)) {
		switch strings.TrimSpace(line) {
		case "ActiveState=active", "ActiveState=reloading":
			s.Running = true
		case "UnitFileState=enabled":
			s.Enabled = true
		}
	}
	return s, nil
}
