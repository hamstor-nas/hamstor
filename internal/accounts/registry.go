// SPDX-License-Identifier: AGPL-3.0-only

package accounts

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/hamstor-nas/hamstor/internal/atomicfile"
)

// RegistryFile in the state directory lists what hamstor created. It
// is no copy of the system's accounts: an entry counts only while the system
// has an account with the same name, number and mark.
const RegistryFile = "accounts.json"

const registryVersion = 1

type registry struct {
	Version int             `json:"version"`
	Users   []registryUser  `json:"users"`
	Groups  []registryGroup `json:"groups"`
	// Used are numbers of accounts and groups that are gone. Files can still
	// belong to them, so they are not given out again by themselves.
	Used []usedNumber `json:"used_numbers"`
}

type registryUser struct {
	Name string `json:"name"`
	UID  uint32 `json:"uid"`
	// ID is also in the mark of the account.
	ID string `json:"id"`
}

type registryGroup struct {
	Name string `json:"name"`
	GID  uint32 `json:"gid"`
}

type usedNumber struct {
	Number uint32 `json:"number"`
	Name   string `json:"name"`
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return hex.EncodeToString(b)
}

// readRegistry reads the file. Without one the registry is empty; a damaged one
// is an error and stays as it is.
func readRegistry(dir string) (*registry, error) {
	r := &registry{Version: registryVersion}
	data, err := os.ReadFile(filepath.Join(dir, RegistryFile))
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(r); err != nil {
		return nil, fmt.Errorf("%s: %w", RegistryFile, err)
	}
	if r.Version != registryVersion {
		return nil, fmt.Errorf("%s: unknown version %d", RegistryFile, r.Version)
	}
	return r, nil
}

func (r *registry) save(dir string) error {
	// Empty lists, not null.
	r = &registry{r.Version, append([]registryUser{}, r.Users...), append([]registryGroup{}, r.Groups...), append([]usedNumber{}, r.Used...)}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(dir, RegistryFile), append(data, '\n'), 0o600)
}

func (r *registry) clone() *registry {
	return &registry{Version: r.Version, Users: slices.Clone(r.Users), Groups: slices.Clone(r.Groups), Used: slices.Clone(r.Used)}
}

func (r *registry) user(name string) *registryUser {
	i := slices.IndexFunc(r.Users, func(u registryUser) bool { return u.Name == name })
	if i < 0 {
		return nil
	}
	return &r.Users[i]
}

func (r *registry) hasGroup(name string, gid uint32) bool {
	return slices.Contains(r.Groups, registryGroup{Name: name, GID: gid})
}

func (r *registry) usedBy(n uint32) (string, bool) {
	i := slices.IndexFunc(r.Used, func(u usedNumber) bool { return u.Number == n })
	if i < 0 {
		return "", false
	}
	return r.Used[i].Name, true
}

func (r *registry) setUser(u registryUser) {
	r.dropUser(u.Name)
	r.Users = append(r.Users, u)
}

func (r *registry) dropUser(name string) {
	r.Users = slices.DeleteFunc(r.Users, func(u registryUser) bool { return u.Name == name })
}

func (r *registry) setGroup(g registryGroup) {
	r.dropGroup(g.Name)
	r.Groups = append(r.Groups, g)
}

func (r *registry) dropGroup(name string) {
	r.Groups = slices.DeleteFunc(r.Groups, func(g registryGroup) bool { return g.Name == name })
}

func (r *registry) noteUsed(n uint32, name string) {
	r.Used = slices.DeleteFunc(r.Used, func(u usedNumber) bool { return u.Number == n })
	r.Used = append(r.Used, usedNumber{Number: n, Name: name})
}

// reconcile drops entries whose account or group is gone, e.g. after userdel on
// the command line, and remembers their numbers. Otherwise a new account with
// the same name and number would inherit the entry.
func (r *registry) reconcile(s *system) {
	for _, e := range slices.Clone(r.Users) {
		if u := s.user(e.Name); u == nil || u.uid != e.UID {
			r.dropUser(e.Name)
			r.noteUsed(e.UID, e.Name)
		}
	}
	for _, e := range slices.Clone(r.Groups) {
		if g := s.group(e.Name); g == nil || g.gid != e.GID {
			r.dropGroup(e.Name)
			r.noteUsed(e.GID, e.Name)
		}
	}
}
