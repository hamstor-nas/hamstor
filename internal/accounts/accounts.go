// SPDX-License-Identifier: AGPL-3.0-only

// Package accounts manages users and groups for the files of the NAS
// (docs/USERS.md): accounts without a password, shell and home directory. It
// changes only what hamstor created itself; everything else is shown, or not
// even that.
//
//	GET  /api/accounts
//	POST /api/accounts/users/{create,update,delete,adopt,smb-password,smb-disable,smb-enable}
//	POST /api/accounts/groups/{create,members,delete,adopt}
//
// With "dry_run", a POST only returns a preview.
package accounts

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/auth"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
	"github.com/hamstor-nas/hamstor/internal/samba"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

// Options are the parts of the program the module needs.
type Options struct {
	// StateDir is the state directory; accounts.json is kept there.
	StateDir string
	// AdminGroup is auth.admin_group; its members can sign in.
	AdminGroup string
	// ZFS reports whether ZFS is available.
	ZFS func() bool
	// Shares names the shares that give access to a user or group ("user",
	// "group", or "" for both) of a name.
	Shares func(kind, name string) ([]string, error)
	// SMBBlocked says why Samba's password database must not be used, or nil.
	SMBBlocked func(context.Context) *samba.Blocked
	Audit      *audit.Logger
	Log        *slog.Logger
}

// Service serves the users and groups.
type Service struct {
	Options
	// runner has no timeout of its own: that of the context counts.
	runner    sysexec.InputRunner
	names     names
	etc       string // directory of passwd and group
	mountinfo string
	identify  func(*http.Request) (user, ip string)
	// lock is held by a change, for all accounts together.
	lock sync.Mutex
}

// NewService returns the module.
func NewService(o Options) *Service {
	return &Service{
		Options: o, runner: sysexec.ExecRunner{}, names: systemNames{}, etc: "/etc", mountinfo: "/proc/self/mountinfo",
		identify: func(r *http.Request) (string, string) {
			sess, _ := auth.SessionFrom(r.Context())
			return sess.Username, auth.PeerIP(r)
		},
	}
}

// Routes registers the endpoints (behind the session middleware, which also
// checks the CSRF token).
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/accounts", s.handleList)
	mux.HandleFunc("POST /api/accounts/{object}/{action}", s.handleAction)
}

// List is the answer of GET /api/accounts.
type List struct {
	Users  []Account `json:"users"`
	Groups []Group   `json:"groups"`
	// Error is set if the registry cannot be read: nothing can be changed.
	Error string `json:"error,omitempty"`
	// SMBBlocked is why nobody can get a password for shares; the state of the
	// users is not known then. SMBError is set if Samba does not tell who
	// has access.
	SMBBlocked *samba.Blocked `json:"smb_blocked"`
	SMBError   string         `json:"smb_error,omitempty"`
}

// TryLock keeps the accounts from changing, for changes that depend on them.
func (s *Service) TryLock() (unlock func(), ok bool) {
	if !s.lock.TryLock() {
		return nil, false
	}
	return s.lock.Unlock, true
}

// smbTimeout bounds the question to Samba for the list.
const smbTimeout = 10 * time.Second

// List returns the users and groups as they are now. self is the signed-in user.
func (s *Service) List(ctx context.Context, self string) (List, error) {
	w, e := s.read(self)
	if e != nil {
		return List{}, e
	}
	l := List{Users: w.accounts(), Groups: w.groups()}
	if w.regErr != nil {
		l.Error = CodeRegistryRead
	}
	ctx, cancel := context.WithTimeout(ctx, smbTimeout)
	defer cancel()
	if l.SMBBlocked = s.SMBBlocked(ctx); l.SMBBlocked != nil {
		return l, nil
	}
	users, e := s.smbUsers(ctx)
	if e != nil {
		l.SMBError = e.Code
		return l, nil
	}
	for i := range l.Users {
		if l.Users[i].Kind == KindManaged {
			l.Users[i].SMB = smbState(users, l.Users[i].Name)
		}
	}
	return l, nil
}

func (s *Service) handleList(rw http.ResponseWriter, r *http.Request) {
	user, _ := s.identify(r)
	l, err := s.List(r.Context(), user)
	if err != nil {
		httpjson.Error(rw, http.StatusInternalServerError, CodeInternal)
		return
	}
	httpjson.Write(rw, http.StatusOK, l)
}

// read reads the account files and the registry now.
func (s *Service) read(self string) (*world, *Error) {
	sys, err := readSystem(s.etc)
	if err != nil {
		return nil, s.internal("reading the accounts failed", err)
	}
	w := &world{sys: sys, self: self, adminNames: []string{PackageGroup}}
	if s.AdminGroup != PackageGroup {
		w.adminNames = append(w.adminNames, s.AdminGroup)
	}
	for _, name := range w.adminNames {
		if g := sys.group(name); g != nil {
			w.adminGIDs = append(w.adminGIDs, g.gid)
		}
		if gid, ok := s.names.gid(name); ok && !slices.Contains(w.adminGIDs, gid) {
			w.adminGIDs = append(w.adminGIDs, gid)
		}
	}
	w.reg, w.regErr = readRegistry(s.StateDir)
	if w.regErr != nil {
		s.Log.Error("cannot read the list of the accounts created by hamstor; no account can be changed", "error", w.regErr)
		w.reg = &registry{Version: registryVersion}
	}
	w.reg.reconcile(sys)
	return w, nil
}

// internal logs an unexpected error and returns the answer for it.
func (s *Service) internal(msg string, err error) *Error {
	s.Log.Error(msg, "error", err)
	return &Error{status: http.StatusInternalServerError, Code: CodeInternal}
}

// LoginBlocked reports whether an account must not sign in to the web
// interface: those of hamstor never may. If that cannot be read, nobody may.
func LoginBlocked(log *slog.Logger) func(username string) bool {
	return func(username string) bool {
		m, err := Marked(username)
		if err != nil {
			log.Error("cannot check whether the account is one of hamstor, access denied", "error", err)
		}
		return m || err != nil
	}
}

// background returns a context that does not end with the request: commands run
// to their end also if the client goes away.
func background(r *http.Request) context.Context { return context.WithoutCancel(r.Context()) }
