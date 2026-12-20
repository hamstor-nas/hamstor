// SPDX-License-Identifier: AGPL-3.0-only

package accounts

import (
	"cmp"
	"slices"
)

// Who an account or group belongs to.
const (
	// KindManaged: created by hamstor; name, number and mark match.
	KindManaged = "managed"
	// KindUnconfirmed: an account with a mark or an entry in the registry
	// that do not match, e.g. after the package was purged. It can be taken
	// over.
	KindUnconfirmed = "unconfirmed"
	// KindOther: not from hamstor.
	KindOther = "other"
)

// Why hamstor does not change an account or group.
const (
	// ReasonAdmin: in the login group, added on the command line.
	ReasonAdmin = "admin"
	// ReasonSystemGroup: in a group that is not from hamstor. Many such
	// groups (sudo, docker, disk) give root rights.
	ReasonSystemGroup = "system_group"
	ReasonShell       = "shell"
	// ReasonNumber: out of the range, or shared with another one.
	ReasonNumber       = "number"
	ReasonPrimaryGroup = "primary_group"
	ReasonName         = "name"
	ReasonOwnAccount   = "own_account"
	// ReasonRegistry: the registry cannot be read.
	ReasonRegistry = "registry"
	// ReasonPrimaryUse: the group is the primary group of an account.
	ReasonPrimaryUse = "primary_use"
)

// NologinShell is the shell of all accounts hamstor creates.
const NologinShell = "/usr/sbin/nologin"

// Account is a normal account (not one of the system) as the API shows it.
type Account struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	UID         uint32 `json:"uid"`
	Kind        string `json:"kind"`
	// Editable: hamstor changes or deletes it. Adoptable: it can be taken
	// over. If neither, Reason says why, unless it is from somebody else.
	Editable  bool   `json:"editable"`
	Adoptable bool   `json:"adoptable"`
	Reason    string `json:"reason,omitempty"`
	// Groups are the names of its other groups; Foreign those of them that
	// are not from hamstor.
	Groups  []string `json:"groups"`
	Foreign []string `json:"foreign_groups,omitempty"`
	// SMB is the access to network shares (SMB*), for accounts of hamstor.
	SMB string `json:"smb,omitempty"`
}

// Group is a normal group as the API shows it. The group of an account with
// the same name is not listed.
type Group struct {
	Name      string   `json:"name"`
	GID       uint32   `json:"gid"`
	Kind      string   `json:"kind"`
	Editable  bool     `json:"editable"`
	Adoptable bool     `json:"adoptable"`
	Reason    string   `json:"reason,omitempty"`
	Members   []string `json:"members"`
}

// world is everything a decision is based on, read fresh for every request.
type world struct {
	sys *system
	// reg is reconciled with sys. With regErr it is empty.
	reg    *registry
	regErr error
	// adminNames and adminGIDs are the login groups.
	adminNames []string
	adminGIDs  []uint32
	// self is the signed-in user.
	self string
}

// privateGroup returns the account's own group: the primary one, with its name.
func (w *world) privateGroup(u *passwdUser) *groupEntry {
	if g := w.sys.group(u.name); g != nil && g.gid == u.gid {
		return g
	}
	return nil
}

func (w *world) isAdminGroup(g *groupEntry) bool {
	return slices.Contains(w.adminNames, g.name) || slices.Contains(w.adminGIDs, g.gid)
}

func normalNumber(n uint32) bool { return n >= MinNumber && n != nobody }

func (w *world) listedUser(u *passwdUser) bool { return normalNumber(u.uid) }

// account evaluates one account.
func (w *world) account(u *passwdUser) Account {
	a := Account{Name: u.name, DisplayName: u.display, UID: u.uid, Kind: KindOther, Groups: []string{}}
	own := w.privateGroup(u)
	admin := slices.Contains(w.adminGIDs, u.gid)
	for i := range w.sys.groups {
		g := &w.sys.groups[i]
		if g == own || g.gid != u.gid && !slices.Contains(g.members, u.name) {
			continue
		}
		a.Groups = append(a.Groups, g.name)
		admin = admin || w.isAdminGroup(g)
		if w.groupKind(g) != KindManaged {
			a.Foreign = append(a.Foreign, g.name)
		}
	}
	slices.Sort(a.Groups)
	slices.Sort(a.Foreign)

	entry := w.reg.user(u.name)
	switch {
	case entry != nil && entry.UID == u.uid && entry.ID == u.mark:
		a.Kind = KindManaged
	case entry != nil || u.mark != "":
		a.Kind = KindUnconfirmed
	}
	if admin {
		a.Reason = ReasonAdmin // also shown for accounts of others
	}
	if a.Kind == KindOther {
		a.Foreign = nil
		return a
	}
	switch {
	case admin:
	case u.name == w.self:
		a.Reason = ReasonOwnAccount
	case w.regErr != nil:
		a.Reason = ReasonRegistry
	case !ValidName(u.name) || reservedName(u.name, w.adminNames):
		a.Reason = ReasonName
	case u.uid < MinNumber || u.uid > MaxNumber || w.sharedUID(u):
		a.Reason = ReasonNumber
	case own == nil:
		a.Reason = ReasonPrimaryGroup
	case u.shell != NologinShell:
		a.Reason = ReasonShell
	case len(a.Foreign) > 0:
		a.Reason = ReasonSystemGroup
	}
	a.Editable = a.Kind == KindManaged && a.Reason == ""
	a.Adoptable = a.Kind == KindUnconfirmed && a.Reason == ""
	return a
}

func (w *world) sharedUID(u *passwdUser) bool {
	return slices.ContainsFunc(w.sys.users, func(o passwdUser) bool { return o.uid == u.uid && o.name != u.name })
}

func (w *world) sharedGID(g *groupEntry) bool {
	return slices.ContainsFunc(w.sys.groups, func(o groupEntry) bool { return o.gid == g.gid && o.name != g.name })
}

// groupKind says whether a group is from hamstor. Groups have no field for a
// mark, so name and number have to do. The login groups and those with a
// number of the system never are.
func (w *world) groupKind(g *groupEntry) string {
	if w.reg.hasGroup(g.name, g.gid) && w.groupProblem(g) == "" {
		return KindManaged
	}
	return KindOther
}

// groupProblem says why a group cannot belong to hamstor.
func (w *world) groupProblem(g *groupEntry) string {
	switch {
	case w.isAdminGroup(g):
		return ReasonAdmin
	case g.gid < MinNumber || g.gid > MaxNumber || w.sharedGID(g):
		return ReasonNumber
	case !ValidName(g.name) || reservedName(g.name, w.adminNames):
		return ReasonName
	}
	return ""
}

func (w *world) groupInfo(g *groupEntry) Group {
	out := Group{Name: g.name, GID: g.gid, Kind: w.groupKind(g), Members: slices.Clone(g.members)}
	if out.Members == nil {
		out.Members = []string{}
	}
	slices.Sort(out.Members)
	out.Reason = w.groupProblem(g)
	switch {
	case w.regErr != nil:
		out.Reason = ReasonRegistry
	case out.Kind == KindManaged:
		out.Editable = true
	case out.Reason == "" && len(w.sys.primaryOf(g.gid)) > 0:
		out.Reason = ReasonPrimaryUse
	case out.Reason == "":
		out.Adoptable = true
	}
	return out
}

// listedGroup leaves out the system's groups and the own groups of accounts.
func (w *world) listedGroup(g *groupEntry) bool {
	if !normalNumber(g.gid) {
		return false
	}
	u := w.sys.user(g.name)
	return u == nil || u.gid != g.gid
}

func kindOrder(kind string) int {
	return slices.Index([]string{KindManaged, KindUnconfirmed, KindOther}, kind)
}

func (w *world) accounts() []Account {
	out := []Account{}
	for i := range w.sys.users {
		if u := &w.sys.users[i]; w.listedUser(u) {
			out = append(out, w.account(u))
		}
	}
	slices.SortFunc(out, func(a, b Account) int {
		return cmp.Or(kindOrder(a.Kind)-kindOrder(b.Kind), cmp.Compare(a.Name, b.Name))
	})
	return out
}

func (w *world) groups() []Group {
	out := []Group{}
	for i := range w.sys.groups {
		if g := &w.sys.groups[i]; w.listedGroup(g) {
			out = append(out, w.groupInfo(g))
		}
	}
	slices.SortFunc(out, func(a, b Group) int {
		return cmp.Or(kindOrder(a.Kind)-kindOrder(b.Kind), cmp.Compare(a.Name, b.Name))
	})
	return out
}
