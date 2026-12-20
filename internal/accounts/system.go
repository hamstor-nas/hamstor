// SPDX-License-Identifier: AGPL-3.0-only

package accounts

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// passwdUser is a line of /etc/passwd.
type passwdUser struct {
	name     string
	uid, gid uint32
	display  string
	mark     string // ID of the mark, or empty
	shell    string
}

// groupEntry is a line of /etc/group.
type groupEntry struct {
	name    string
	gid     uint32
	members []string
}

// system is what the local account files say now. The tools change these
// files only, so accounts from LDAP and the like are not in it.
type system struct {
	users  []passwdUser
	groups []groupEntry
}

func (s *system) user(name string) *passwdUser {
	i := slices.IndexFunc(s.users, func(u passwdUser) bool { return u.name == name })
	if i < 0 {
		return nil
	}
	return &s.users[i]
}

func (s *system) group(name string) *groupEntry {
	i := slices.IndexFunc(s.groups, func(g groupEntry) bool { return g.name == name })
	if i < 0 {
		return nil
	}
	return &s.groups[i]
}

// primaryOf returns the accounts whose primary group has the number.
func (s *system) primaryOf(gid uint32) []string {
	var names []string
	for _, u := range s.users {
		if u.gid == gid {
			names = append(names, u.name)
		}
	}
	return names
}

func (s *system) numberUsed(n uint32) bool {
	return slices.ContainsFunc(s.users, func(u passwdUser) bool { return u.uid == n || u.gid == n }) ||
		slices.ContainsFunc(s.groups, func(g groupEntry) bool { return g.gid == n })
}

// readSystem reads passwd and group in dir (/etc). Lines that are no accounts
// are left out, but a file without root is an error: nothing may be decided
// from half a file.
func readSystem(dir string) (*system, error) {
	s := &system{}
	passwd, err := readPasswd(dir)
	if err != nil {
		return nil, err
	}
	s.users = passwd
	data, err := os.ReadFile(filepath.Join(dir, "group"))
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(string(data)) {
		f := strings.Split(strings.TrimRight(line, "\n"), ":")
		if len(f) != 4 || f[0] == "" {
			continue
		}
		gid, err := strconv.ParseUint(f[2], 10, 32)
		if err != nil {
			continue
		}
		g := groupEntry{name: f[0], gid: uint32(gid)}
		for m := range strings.SplitSeq(f[3], ",") {
			if m != "" {
				g.members = append(g.members, m)
			}
		}
		s.groups = append(s.groups, g)
	}
	if !slices.ContainsFunc(s.groups, func(g groupEntry) bool { return g.gid == 0 }) {
		return nil, errors.New("the group file has no group root")
	}
	return s, nil
}

func readPasswd(dir string) ([]passwdUser, error) {
	data, err := os.ReadFile(filepath.Join(dir, "passwd"))
	if err != nil {
		return nil, err
	}
	var users []passwdUser
	for line := range strings.Lines(string(data)) {
		f := strings.Split(strings.TrimRight(line, "\n"), ":")
		if len(f) != 7 || f[0] == "" {
			continue
		}
		uid, err1 := strconv.ParseUint(f[2], 10, 32)
		gid, err2 := strconv.ParseUint(f[3], 10, 32)
		if err1 != nil || err2 != nil {
			continue
		}
		u := passwdUser{name: f[0], uid: uint32(uid), gid: uint32(gid), shell: f[6]}
		u.display, u.mark = parseComment(f[4])
		users = append(users, u)
	}
	if !slices.ContainsFunc(users, func(u passwdUser) bool { return u.uid == 0 }) {
		return nil, errors.New("the passwd file has no root account")
	}
	return users, nil
}

// names asks all account databases (NSS), also LDAP and the like.
type names interface {
	// taken reports whether a user or group has the name.
	taken(name string) (bool, error)
	// numberTaken reports whether it is the number of a user or group.
	numberTaken(n uint32) (bool, error)
	// gid returns the number of a group.
	gid(name string) (uint32, bool)
}

type systemNames struct{}

func (systemNames) taken(name string) (bool, error) {
	if _, err := user.Lookup(name); err == nil {
		return true, nil
	} else if !errors.As(err, new(user.UnknownUserError)) {
		return false, fmt.Errorf("look up user: %w", err)
	}
	_, err := user.LookupGroup(name)
	if err != nil && !errors.As(err, new(user.UnknownGroupError)) {
		return false, fmt.Errorf("look up group: %w", err)
	}
	return err == nil, nil
}

func (systemNames) numberTaken(n uint32) (bool, error) {
	id := strconv.FormatUint(uint64(n), 10)
	if _, err := user.LookupId(id); err == nil {
		return true, nil
	} else if !errors.As(err, new(user.UnknownUserIdError)) {
		return false, fmt.Errorf("look up user ID: %w", err)
	}
	_, err := user.LookupGroupId(id)
	if err != nil && !errors.As(err, new(user.UnknownGroupIdError)) {
		return false, fmt.Errorf("look up group ID: %w", err)
	}
	return err == nil, nil
}

func (systemNames) gid(name string) (uint32, bool) {
	g, err := user.LookupGroup(name)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseUint(g.Gid, 10, 32)
	return uint32(n), err == nil
}

// Marked reports whether the account carries the mark of hamstor. Such
// accounts must never be able to sign in to the web interface, whatever groups
// they are in. If that cannot be read, the caller has to refuse the sign-in.
func Marked(name string) (bool, error) { return marked("/etc", name) }

func marked(dir, name string) (bool, error) {
	users, err := readPasswd(dir)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(users, func(u passwdUser) bool { return u.name == name && u.mark != "" }), nil
}
