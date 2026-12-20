// SPDX-License-Identifier: AGPL-3.0-only

// Package shares manages SMB shares of ZFS file systems (docs/SHARES.md). It
// writes one file for Samba (config.go) and at most one line in smb.conf
// (smbconf.go).
//
//	GET  /api/shares
//	POST /api/shares/{setup,create,update,delete}
//
// With "dry_run", a POST only returns a preview.
package shares

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/hamstor-nas/hamstor/internal/accounts"
	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/auth"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
	"github.com/hamstor-nas/hamstor/internal/nfs"
	"github.com/hamstor-nas/hamstor/internal/samba"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// Options are the parts of the program the module needs.
type Options struct {
	// Accounts lists the users and groups now.
	Accounts func(context.Context) (accounts.List, error)
	// Filesystems lists the ZFS file systems now.
	Filesystems func(context.Context) ([]zfs.Filesystem, error)
	// Lock keeps accounts and shares from changing at the same time, LockPool
	// the datasets of a pool.
	Lock     func() (unlock func(), ok bool)
	LockPool func(string) (unlock func(), ok bool)
	Audit    *audit.Logger
	Log      *slog.Logger
}

// Service serves the shares.
type Service struct {
	Options
	runner    sysexec.Runner // the timeout is that of the context
	installed func() bool
	// NFS.
	nfsInstalled func() bool
	nfs          nfsPaths
	conf         string // ConfPath
	smbConf      string // SmbConfPath
	now          func() time.Time
	identify     func(*http.Request) (user, ip string)
}

// NewService returns the module.
func NewService(o Options) *Service {
	return &Service{Options: o, runner: sysexec.ExecRunner{}, installed: samba.Installed, nfsInstalled: nfs.Installed, nfs: defaultNFSPaths, conf: ConfPath, smbConf: SmbConfPath, now: time.Now,
		identify: func(r *http.Request) (string, string) {
			sess, _ := auth.SessionFrom(r.Context())
			return sess.Username, auth.PeerIP(r)
		},
	}
}

// Routes registers the endpoints (behind the session middleware, which also
// checks the CSRF token).
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/shares", s.handleList)
	mux.HandleFunc("POST /api/shares/{action}", s.handleAction)
	mux.HandleFunc("GET /api/shares/nfs", s.handleNFSList)
	mux.HandleFunc("POST /api/shares/nfs/{action}", s.handleNFSAction)
}

// States of the setup.
const (
	SetupOK = "ok"
	// SetupNeeded: the file or the line in smb.conf is missing, or the file
	// is from another version.
	SetupNeeded = "needed"
	// SetupManual: the admin has to add the line to smb.conf.
	SetupManual = "manual"
	// SetupModified: the file was changed by hand or cannot be read.
	SetupModified = "modified"
)

// ShareInfo is a share with its state.
type ShareInfo struct {
	Share
	// Mounted: the file system is mounted at the path. Without it, the share
	// is empty or does not work.
	Mounted bool `json:"mounted"`
	// Root is the directory of the share; null if it cannot be read.
	Root *Root `json:"root"`
	// Missing are names that are no longer users or groups of hamstor.
	Missing     []Access `json:"missing"`
	Connections int      `json:"connections"`
}

// Target is a file system and why it cannot be shared, if it cannot.
type Target struct {
	Dataset string `json:"dataset"`
	Path    string `json:"path"`
	Reason  string `json:"reason,omitempty"`
}

// Principal is a user or group that can get access.
type Principal struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Display string `json:"display_name,omitempty"`
	// SMB is the state of a user's access (accounts.SMB*).
	SMB string `json:"smb,omitempty"`
}

// List is the answer of GET /api/shares.
type List struct {
	Installed bool `json:"installed"`
	// Setup is one of the Setup* values; Reason says why it is manual.
	Setup       string         `json:"setup"`
	Reason      string         `json:"reason,omitempty"`
	IncludeLine string         `json:"include_line"`
	Service     *samba.Service `json:"service"` // null if systemd does not say
	Shares      []ShareInfo    `json:"shares"`
	Others      []Foreign      `json:"others"`
	Problems    []Problem      `json:"problems"`
	Targets     []Target       `json:"targets"`
	Principals  []Principal    `json:"principals"`
	// Error is set if the file systems or accounts could not be read.
	Error string `json:"error,omitempty"`
}

// Why a file system cannot be shared.
const (
	ReasonProtected  = "protected"
	ReasonKey        = "key_not_loaded"
	ReasonNotMounted = "not_mounted"
	ReasonPath       = "path"
	ReasonShared     = "already_shared"
)

// targets says for every file system whether it can be shared.
func targets(list []zfs.Filesystem, shares []Share) []Target {
	out := []Target{}
	for _, f := range list {
		t := Target{Dataset: f.Name, Path: f.Mountpoint}
		switch {
		case f.Protected:
			t.Reason = ReasonProtected
		case !f.KeyLoaded:
			t.Reason = ReasonKey
		case !f.Mounted:
			t.Reason = ReasonNotMounted
		case !validPath(f.Mountpoint):
			t.Reason = ReasonPath
		case systemPath(f.Mountpoint):
			t.Reason = ReasonProtected
		default:
			for _, s := range shares {
				if s.Path == f.Mountpoint {
					t.Reason = ReasonShared
				}
			}
		}
		out = append(out, t)
	}
	return out
}

const listTimeout = 30 * time.Second

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), listTimeout)
	defer cancel()
	l := List{Installed: s.installed(), IncludeLine: includeLine(s.conf), Setup: SetupNeeded,
		Shares: []ShareInfo{}, Others: []Foreign{}, Problems: []Problem{}, Targets: []Target{}, Principals: []Principal{}}

	shares, state, err := readConf(s.conf)
	if err != nil {
		s.Log.Error("cannot read the list of shares", "error", err)
	}
	all, err := s.Accounts(ctx)
	if err != nil {
		s.Log.Error("cannot read the accounts for the shares", "error", err)
		l.Error = CodeInternal
	}
	if all.Error != "" {
		l.Error = all.Error
	}
	who := newPeople(all)
	for _, u := range all.Users {
		if u.Kind == accounts.KindManaged {
			l.Principals = append(l.Principals, Principal{TypeUser, u.Name, u.DisplayName, u.SMB})
		}
	}
	for _, g := range all.Groups {
		if g.Kind == accounts.KindManaged {
			l.Principals = append(l.Principals, Principal{Type: TypeGroup, Name: g.Name})
		}
	}
	file, err := s.Filesystems(ctx)
	if err != nil {
		s.Log.Warn("cannot read the file systems for the shares", "error", err)
		l.Error = CodeDatasets
	}
	l.Targets = targets(file, shares)
	var open samba.Sessions
	if l.Installed {
		if open, err = samba.ReadSessions(ctx, s.runner); err != nil {
			s.Log.Warn("cannot read the open connections of Samba", "error", err)
		}
		if st, err := samba.ServiceState(ctx, s.runner); err == nil {
			l.Service = &st
		}
		s.setupState(ctx, &l, shares, state)
	}
	for _, sh := range sorted(shares) {
		i := ShareInfo{Share: sh, Missing: []Access{}, Connections: open.Shares[sh.Name]}
		for _, f := range file {
			i.Mounted = i.Mounted || f.Mounted && f.Mountpoint == sh.Path
		}
		for _, a := range sh.Access {
			if l.Error == "" && !who.has(a) {
				i.Missing = append(i.Missing, a)
			}
		}
		if i.Mounted {
			if i.Root, err = readRoot(sh, who); err != nil {
				s.Log.Warn("cannot read the directory of a share", "share", sh.Name, "error", err)
			}
		}
		l.Shares = append(l.Shares, i)
	}
	httpjson.Write(w, http.StatusOK, l)
}

// setupState works out whether Samba uses the file, and what is in the way.
func (s *Service) setupState(ctx context.Context, l *List, shares []Share, state fileState) {
	c, err := readSmbConf(s.smbConf, s.conf)
	if err != nil {
		s.Log.Error("cannot read smb.conf", "error", err)
		l.Setup, l.Reason = SetupManual, ManualFile
		return
	}
	switch {
	case state == fileModified:
		l.Setup = SetupModified
	case !c.included && c.manual != "":
		l.Setup, l.Reason = SetupManual, c.manual
	case c.included && state == fileOK:
		l.Setup = SetupOK
	}
	if c.manual == ManualMissing {
		return
	}
	base, err := s.checkText(ctx, c.replaceInclude(s.conf, ""))
	if base != nil {
		if p := checkBase(base); p != nil {
			l.Problems = append(l.Problems, *p)
			err = nil // it says more than testparm
		}
	}
	eff := base
	if c.included && err == nil {
		eff, err = samba.Check(ctx, s.runner, s.smbConf)
	}
	if err != nil {
		l.Problems = append(l.Problems, Problem{Code: ProblemInvalid, Detail: samba.Message(err)})
		return
	}
	l.Others = foreign(eff, shares)
	if l.Setup == SetupOK {
		l.Problems = append(l.Problems, verify(eff, shares)...)
	}
	if requiresEncryption(base) && (!c.included || !requiresEncryption(eff)) {
		l.Problems = append(l.Problems, Problem{Code: ProblemEncrypt})
	}
}

// PasswordsBlocked says why the password database of Samba must not be used, or
// nil: Samba has to use the file of hamstor, and its own database. A file that
// is from another version or was changed by hand does not matter for that.
func (s *Service) PasswordsBlocked(ctx context.Context) *samba.Blocked {
	if !s.installed() {
		return &samba.Blocked{Code: CodeNotInstalled}
	}
	c, err := readSmbConf(s.smbConf, s.conf)
	if err != nil {
		s.Log.Error("cannot read smb.conf", "error", err)
		return &samba.Blocked{Code: CodeInternal}
	}
	if c.manual == ManualMissing {
		return &samba.Blocked{Code: CodeNotSetUp}
	}
	// Without our line first: what it replaces counts, too.
	if b := blockedBy(s.checkText(ctx, c.replaceInclude(s.conf, ""))); b != nil {
		return b
	}
	if _, err := os.Stat(s.conf); !c.included || err != nil {
		return &samba.Blocked{Code: CodeNotSetUp}
	}
	return blockedBy(samba.Check(ctx, s.runner, s.smbConf))
}

func blockedBy(c *samba.Conf, err error) *samba.Blocked {
	if c != nil {
		if p := checkBase(c); p != nil {
			return &samba.Blocked{Code: CodeConflict, Problems: []Problem{*p}}
		}
	}
	if err != nil {
		return &samba.Blocked{Code: CodeInvalidConfig, Message: samba.Message(err)}
	}
	return nil
}

// checkText runs testparm on a copy of smb.conf (samba.Check).
func (s *Service) checkText(ctx context.Context, text string) (*samba.Conf, error) {
	f, err := os.CreateTemp("", "hamstor-samba-") // mode 0600
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	return samba.Check(ctx, s.runner, f.Name())
}

// Shares lists the SMB shares and NFS exports for the datasets module.
func (s *Service) Shares() ([]zfs.Share, error) {
	list, _, err := readConf(s.conf)
	if err != nil {
		return nil, err
	}
	exports, _, err := readExports(s.nfs.exports)
	if err != nil {
		return nil, err
	}
	var out []zfs.Share
	for _, sh := range list {
		out = append(out, zfs.Share{Name: sh.Name, Dataset: sh.Dataset, Path: sh.Path})
	}
	for _, e := range exports {
		out = append(out, zfs.Share{Name: "NFS " + e.Path, Dataset: e.Dataset, Path: e.Path})
	}
	return out, nil
}

// Using names the shares that give access to a user or group of this name.
func (s *Service) Using(kind, name string) ([]string, error) {
	list, _, err := readConf(s.conf)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, sh := range sorted(list) {
		for _, a := range sh.Access {
			if a.Name == name && (kind == "" || a.Type == kind) {
				out = append(out, sh.Name)
				break
			}
		}
	}
	return out, nil
}
