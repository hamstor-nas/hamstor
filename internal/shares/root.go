// SPDX-License-Identifier: AGPL-3.0-only

package shares

import (
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path"
	"slices"
	"strconv"
	"syscall"

	"github.com/hamstor-nas/hamstor/internal/accounts"
)

// Root is the directory of a share. Samba only lets through what the rights of
// the files allow; hamstor shows that and does not change it.
type Root struct {
	Owner string `json:"owner"`
	Group string `json:"group"`
	Mode  string `json:"mode"` // octal
	// ACL: the directory has an access list. What it allows is not worked
	// out.
	ACL bool `json:"acl"`
	// Blocked are users and groups whose access in the share is more than the
	// rights of the directory allow.
	Blocked []Access `json:"blocked"`
	// Commands would give the only group with write access its rights.
	Commands []string `json:"commands"`
}

// identity is whom a check is about.
type identity struct {
	uid  uint32 // noUser for a group
	gids []uint32
}

const noUser = ^uint32(0)

const (
	needRead  = 5 // r-x
	needWrite = 7 // rwx
)

// allowed reports whether the mode gives an identity the rights in need.
func allowed(st *syscall.Stat_t, who identity, need uint32) bool {
	bits := st.Mode & 7
	switch {
	case who.uid == st.Uid:
		bits = st.Mode >> 6 & 7
	case slices.Contains(who.gids, st.Gid):
		bits = st.Mode >> 3 & 7
	}
	return bits&need == need
}

// statDir returns the directory itself, not where a link leads.
func statDir(p string) (*syscall.Stat_t, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.IsDir() {
		return nil, fs.ErrInvalid
	}
	return st, nil
}

// readRoot looks at the directory of a share.
func readRoot(s Share, people people) (*Root, error) {
	st, err := statDir(s.Path)
	if err != nil {
		return nil, err
	}
	r := &Root{Owner: ownerName(st.Uid), Group: groupName(st.Gid), Mode: fmt.Sprintf("%04o", st.Mode&0o7777), Blocked: []Access{}, Commands: []string{}}
	if n, err := syscall.Getxattr(s.Path, "system.posix_acl_access", nil); err == nil && n > 0 {
		r.ACL = true
		return r, nil
	}
	writers := 0
	var group string
	for _, a := range s.Access {
		if a.Write && !s.ReadOnly {
			writers++
			if a.Type == TypeGroup {
				group = a.Name
			}
		}
		who, ok := people.identity(a)
		if !ok {
			continue
		}
		need := uint32(needRead)
		if a.Write && !s.ReadOnly {
			need = needWrite
		}
		good := allowed(st, who, need)
		for p := path.Dir(s.Path); good && p != "/"; p = path.Dir(p) {
			up, err := statDir(p)
			good = err == nil && allowed(up, who, 1)
		}
		if !good {
			r.Blocked = append(r.Blocked, Access{Type: a.Type, Name: a.Name, Write: a.Write && !s.ReadOnly})
		}
	}
	if len(r.Blocked) > 0 && writers == 1 && group != "" && slices.ContainsFunc(r.Blocked, func(a Access) bool { return a.Name == group && a.Type == TypeGroup }) {
		// Names and path have no character with a meaning for the shell.
		mode := "2770"
		if len(s.Access) > 1 {
			mode = "2775" // the others read, too
		}
		r.Commands = []string{"chown root:" + group + " " + s.Path, "chmod " + mode + " " + s.Path}
	}
	return r, nil
}

// people are the users and groups that can get access.
type people struct {
	users  map[string]accounts.Account
	groups map[string]accounts.Group
}

func newPeople(l accounts.List) people {
	p := people{map[string]accounts.Account{}, map[string]accounts.Group{}}
	for _, u := range l.Users {
		if u.Kind == accounts.KindManaged {
			p.users[u.Name] = u
		}
	}
	for _, g := range l.Groups {
		if g.Kind == accounts.KindManaged {
			p.groups[g.Name] = g
		}
	}
	return p
}

func (p people) has(a Access) bool {
	_, ok := p.identity(a)
	return ok
}

func (p people) identity(a Access) (identity, bool) {
	if a.Type == TypeGroup {
		g, ok := p.groups[a.Name]
		return identity{noUser, []uint32{g.GID}}, ok
	}
	u, ok := p.users[a.Name]
	if !ok {
		return identity{}, false
	}
	who := identity{uid: u.UID, gids: []uint32{u.UID}} // its own group has the same number
	for _, name := range u.Groups {
		if g, ok := p.groups[name]; ok {
			who.gids = append(who.gids, g.GID)
		}
	}
	return who, true
}

func ownerName(uid uint32) string {
	n := strconv.FormatUint(uint64(uid), 10)
	if u, err := user.LookupId(n); err == nil {
		return u.Username
	}
	return n
}

func groupName(gid uint32) string {
	n := strconv.FormatUint(uint64(gid), 10)
	if g, err := user.LookupGroupId(n); err == nil {
		return g.Name
	}
	return n
}
