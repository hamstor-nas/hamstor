// SPDX-License-Identifier: AGPL-3.0-only

package accounts

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/hamstor-nas/hamstor/internal/samba"
)

// Access to network shares: an account gets a password in Samba's own database.
// It is not the password of the Linux account, which has none. Only accounts
// of hamstor get one. The database is only read or changed if Samba is set up by
// hamstor (Options.SMBBlocked): otherwise it may belong to a domain or a
// directory server.

// States of the access (Account.SMB); empty if it is not known.
const (
	SMBNone     = "none" // no password yet
	SMBEnabled  = "enabled"
	SMBDisabled = "disabled"
)

// Error codes.
const (
	CodeSMBUnknown    = "smb_state_unknown"
	CodeSMBNoPassword = "smb_password_not_set"
	CodeSMBFailed     = "smb_command_failed"
	CodeUsedByShare   = "used_by_share"
	CodeSharesUnknown = "shares_unknown"
)

// Warnings of a result.
const (
	// WarnSMBSessions: the change is done, but a connection could not be
	// closed.
	WarnSMBSessions = "smb_sessions_open"
	// WarnSMBUntouched: the user is deleted, but an entry in Samba, if there
	// is one, is still there.
	WarnSMBUntouched = "smb_entry_untouched"
)

const auditSMBRemove = "user.smb_remove"

// smbUsers reads the accounts Samba knows. Only after SMBBlocked.
func (s *Service) smbUsers(ctx context.Context) (map[string]bool, *Error) {
	users, err := samba.Users(ctx, s.runner)
	if err != nil {
		s.Log.Error("reading the password database of Samba failed", "error", err)
		return nil, &Error{status: http.StatusInternalServerError, Code: CodeSMBUnknown, Message: samba.Message(err)}
	}
	return users, nil
}

func smbState(users map[string]bool, name string) string {
	enabled, ok := users[name]
	switch {
	case !ok:
		return SMBNone
	case enabled:
		return SMBEnabled
	}
	return SMBDisabled
}

// smbStep is a command on Samba's password database. What counts is the state
// afterwards; for a password, the exit code, too.
func (s *Service) smbStep(name, path string, args []string, want string) step {
	return step{path: path, args: args, smb: func(ctx context.Context) bool {
		users, e := s.smbUsers(ctx)
		return e == nil && smbState(users, name) == want
	}}
}

// smbUser returns a user whose access is changed. Taking the access away is
// also possible if the account itself is no longer changed.
func (s *Service) smbUser(ctx context.Context, w *world, req request, revoke bool) (*passwdUser, string, *Error) {
	u, e := w.managedUser(req.Name)
	if e != nil && revoke && e.Code == CodeNotManaged {
		if u = w.sys.user(req.Name); w.account(u).Kind == KindManaged {
			e = nil
		}
	}
	if e != nil {
		return nil, "", e
	}
	if b := s.SMBBlocked(ctx); b != nil {
		e := refuse(http.StatusConflict, b.Code)
		e.Message, e.Problems = b.Message, b.Problems
		return nil, "", e
	}
	users, e := s.smbUsers(ctx)
	if e != nil {
		return nil, "", e
	}
	return u, smbState(users, u.name), nil
}

func (s *Service) smbPlan(u *passwdUser, steps ...step) *plan {
	return &plan{preview: Preview{Name: u.name, Number: u.uid}, details: []slog.Attr{slog.String("uid", number(u.uid))}, steps: steps}
}

func (s *Service) planSMBPassword(ctx context.Context, w *world, req request) (*plan, *Error) {
	u, state, e := s.smbUser(ctx, w, req, false)
	if e != nil {
		return nil, e
	}
	if !req.DryRun {
		if code := samba.CheckPassword(req.Password); code != "" {
			return nil, refuse(http.StatusBadRequest, code)
		}
	}
	input := samba.PasswordInput(req.Password)
	set := s.smbStep(u.name, samba.SmbpasswdPath, samba.SetPasswordArgs(u.name), SMBEnabled)
	set.input = &input
	p := s.smbPlan(u, set)
	if state == SMBDisabled {
		// smbpasswd enables the account with a new password.
		p.steps = append(p.steps, s.smbStep(u.name, samba.SmbpasswdPath, samba.DisableArgs(u.name), SMBDisabled))
	}
	p.endSessions = state != SMBNone
	return p, nil
}

func (s *Service) planSMBDisable(ctx context.Context, w *world, req request) (*plan, *Error) {
	u, state, e := s.smbUser(ctx, w, req, true)
	switch {
	case e != nil:
		return nil, e
	case state == SMBNone:
		return nil, refuse(http.StatusConflict, CodeSMBNoPassword)
	case state == SMBDisabled:
		return nil, refuse(http.StatusConflict, CodeNoChanges)
	}
	p := s.smbPlan(u, s.smbStep(u.name, samba.SmbpasswdPath, samba.DisableArgs(u.name), SMBDisabled))
	p.endSessions = true
	return p, nil
}

func (s *Service) planSMBEnable(ctx context.Context, w *world, req request) (*plan, *Error) {
	u, state, e := s.smbUser(ctx, w, req, false)
	switch {
	case e != nil:
		return nil, e
	case state == SMBNone:
		return nil, refuse(http.StatusConflict, CodeSMBNoPassword)
	case state == SMBEnabled:
		return nil, refuse(http.StatusConflict, CodeNoChanges)
	}
	return s.smbPlan(u, s.smbStep(u.name, samba.SmbpasswdPath, samba.EnableArgs(u.name), SMBEnabled)), nil
}

// smbRemoval is the step that removes an entry of Samba, if there is one: before
// an account is deleted, and before one is created whose name was used before.
// Otherwise a new user of that name would have the old password. If Samba is not
// set up by hamstor, there is no step and the reason.
func (s *Service) smbRemoval(ctx context.Context, name string) ([]step, *samba.Blocked, *Error) {
	if b := s.SMBBlocked(ctx); b != nil {
		return nil, b, nil
	}
	users, e := s.smbUsers(ctx)
	if e != nil || smbState(users, name) == SMBNone {
		return nil, nil, e
	}
	st := s.smbStep(name, samba.PdbeditPath, samba.RemoveArgs(name), SMBNone)
	st.audit, st.label = auditSMBRemove, "smb_access"
	// userdel refuses an account with an open connection.
	st.after = func(ctx context.Context) {
		if err := samba.EndSessions(ctx, s.runner, name); err != nil {
			s.Log.Warn("closing the connections of a user failed", "target", name, "error", err)
		}
	}
	return []step{st}, nil, nil
}

// notShared refuses a name that appears in the access rights of a share: the
// next user with it would get them.
func (s *Service) notShared(kind, name string) *Error {
	if s.Shares == nil {
		return nil
	}
	names, err := s.Shares(kind, name)
	if err != nil {
		s.Log.Warn("cannot read the shares", "error", err)
		return refuse(http.StatusConflict, CodeSharesUnknown)
	}
	if len(names) == 0 {
		return nil
	}
	e := refuse(http.StatusConflict, CodeUsedByShare)
	e.Message = strings.Join(names, ", ")
	return e
}
