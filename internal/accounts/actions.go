// SPDX-License-Identifier: AGPL-3.0-only

package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
	"github.com/hamstor-nas/hamstor/internal/samba"
	"github.com/hamstor-nas/hamstor/internal/secrets"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// Programs.
const (
	UseraddPath  = "/usr/sbin/useradd"
	UsermodPath  = "/usr/sbin/usermod"
	UserdelPath  = "/usr/sbin/userdel"
	GroupaddPath = "/usr/sbin/groupadd"
	GroupdelPath = "/usr/sbin/groupdel"
	GpasswdPath  = "/usr/bin/gpasswd"
)

// commandTimeout bounds one command, planTimeout the checks before.
const (
	commandTimeout = 30 * time.Second
	planTimeout    = 60 * time.Second
)

const maxBody = 64 << 10

// maxMembers limits the changes of one request.
const maxMembers = 200

// Error codes.
const (
	CodeInternal         = "accounts_failed"
	CodeRegistryRead     = "account_registry_unreadable"
	CodeRegistrySave     = "account_registry_save_failed"
	CodeInvalidName      = "invalid_account_name"
	CodeReservedName     = "account_name_reserved"
	CodeNameTaken        = "account_name_taken"
	CodeInvalidDisplay   = "invalid_display_name"
	CodeInvalidNumber    = "invalid_number"
	CodeNumberTaken      = "number_taken"
	CodeNumberCheck      = "number_check_failed"
	CodeNoNumber         = "no_free_number"
	CodeNumberWarning    = "number_not_confirmed"
	CodePreviewOutdated  = "account_preview_outdated"
	CodeUserNotFound     = "user_not_found"
	CodeGroupNotFound    = "group_not_found"
	CodeNotManaged       = "account_not_managed"
	CodeNotAdoptable     = "account_not_adoptable"
	CodeNoChanges        = "account_no_changes"
	CodeUserBusy         = "user_busy"
	CodePrivateGroupUsed = "private_group_in_use"
	CodeGroupIsPrimary   = "group_is_primary"
	CodeLocked           = "account_files_locked"
	CodeCommandFailed    = "account_command_failed"
	CodeTimeout          = "account_command_timeout"
)

// Warnings of a preview.
const (
	// WarnNumberUsed: an account or group had the number before.
	WarnNumberUsed = "number_used_before"
	// WarnNumberFiles: there are files of the number.
	WarnNumberFiles = "number_owns_files"
	// WarnNumberUnknown: datasets that do not tell whether they have files
	// of the number.
	WarnNumberUnknown = "number_not_checked"
)

// Error is a refused or failed request and its JSON answer.
type Error struct {
	status  int
	refused bool

	Code string `json:"error"`
	// Message is the output of a program, or names that are the reason.
	Message string `json:"message,omitempty"`
	// Reason is one of the Reason* values, if hamstor does not change the
	// account.
	Reason string `json:"reason,omitempty"`
	// Applied are the changes of members that were made before the error.
	Applied []string `json:"applied,omitempty"`
	// Problems of the configuration of Samba.
	Problems []samba.Problem `json:"problems,omitempty"`
}

func (e *Error) Error() string {
	msg := e.Code
	for _, s := range []string{e.Reason, e.Message} {
		if s != "" {
			msg += ": " + s
		}
	}
	for _, p := range e.Problems {
		msg += "; " + strings.TrimSpace(p.Code+" "+p.Detail)
	}
	return msg
}

func refuse(status int, code string) *Error { return &Error{status: status, refused: true, Code: code} }

type request struct {
	DryRun      bool   `json:"dry_run"`
	Confirm     bool   `json:"confirm"`
	ConfirmName string `json:"confirm_name"`

	Name        string  `json:"name"`
	DisplayName *string `json:"display_name"`
	// Number is the UID or GID; without it, a free one is used. The client
	// then sends the one from the preview as ExpectedNumber.
	Number         *uint32 `json:"number"`
	ExpectedNumber uint32  `json:"expected_number"`
	// NumberConfirmed accepts the warnings about the number.
	NumberConfirmed bool     `json:"number_confirmed"`
	Add             []string `json:"add"`
	Remove          []string `json:"remove"`
	// Password for network shares; only for that action.
	Password secrets.Secret `json:"password"`
}

// newID returns the ID for a mark. It is made up when the account is changed, so
// a preview has only a placeholder.
func (req request) newID() string {
	if req.DryRun {
		return "<id>"
	}
	return newID()
}

// Warning is something to know before confirming.
type Warning struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// Preview is the answer to a dry run.
type Preview struct {
	Name    string `json:"name"`
	Number  uint32 `json:"number"`
	Confirm string `json:"confirm"`
	// Commands are the command lines, for display.
	Commands []string  `json:"commands"`
	Warnings []Warning `json:"warnings"`
	// Files is what belongs to an account or group that is to be deleted.
	Files *OwnedFiles `json:"files,omitempty"`
	// Members of a group that is to be deleted.
	Members []string `json:"members,omitempty"`
	// SMB: the user to be deleted has access to shares, which ends first.
	SMB bool `json:"smb,omitempty"`
	// SMBBlocked: why an entry in Samba is neither looked for nor removed.
	SMBBlocked *samba.Blocked `json:"smb_blocked,omitempty"`
}

// Result is the answer after a change.
type Result struct {
	Name   string `json:"name"`
	Number uint32 `json:"number"`
	// Warning is a code if something did not work that does not matter for
	// the change itself.
	Warning string `json:"warning,omitempty"`
}

// step is one command. The exit code does not decide: some of these programs
// end with 0 without a change, so done looks at the account files afterwards.
type step struct {
	path    string
	args    []string
	audit   string // action, if not that of the request
	details []slog.Attr
	done    func(*system) bool
	label   string // in Error.Applied
	// smb replaces done for Samba's password database.
	smb func(context.Context) bool
	// input goes to stdin. Then the exit code counts, too.
	input *secrets.Secret
	// after runs when the step is done.
	after func(context.Context)
}

// plan is a checked request.
type plan struct {
	preview Preview
	details []slog.Attr
	change  *audit.Change
	steps   []step
	// claim changes the registry before the commands, so that an account of
	// hamstor is never without an entry. It is undone if nothing was done.
	claim func(*registry)
	// settle changes it afterwards.
	settle func(*registry)
	// endSessions closes the open connections of the user to shares.
	endSessions bool
	// warning is for the result, unless something worse happens.
	warning string
}

// action is one of the operations.
type action struct {
	audit string
	typed bool // the name has to be typed
	plan  func(*Service, context.Context, *world, request) (*plan, *Error)
}

var actions = map[string]action{
	"users/create":       {"user.create", false, (*Service).planUserCreate},
	"users/update":       {"user.update", false, (*Service).planUserUpdate},
	"users/delete":       {"user.delete", true, (*Service).planUserDelete},
	"users/adopt":        {"user.adopt", false, (*Service).planUserAdopt},
	"users/smb-password": {"user.smb_password", false, (*Service).planSMBPassword},
	"users/smb-disable":  {"user.smb_disable", false, (*Service).planSMBDisable},
	"users/smb-enable":   {"user.smb_enable", false, (*Service).planSMBEnable},
	"groups/create":      {"group.create", false, (*Service).planGroupCreate},
	"groups/members":     {"group.members", false, (*Service).planGroupMembers},
	"groups/delete":      {"group.delete", true, (*Service).planGroupDelete},
	"groups/adopt":       {"group.adopt", false, (*Service).planGroupAdopt},
}

func (s *Service) handleAction(rw http.ResponseWriter, r *http.Request) {
	act, ok := actions[r.PathValue("object")+"/"+r.PathValue("action")]
	if !ok {
		httpjson.Error(rw, http.StatusNotFound, httpjson.CodeNotFound)
		return
	}
	var req request
	if e := decode(r, &req); e != nil {
		httpjson.Write(rw, e.status, e)
		return
	}
	if !req.Password.IsZero() && r.PathValue("action") != "smb-password" {
		httpjson.Error(rw, http.StatusBadRequest, httpjson.CodeBadRequest)
		return
	}
	user, ip := s.identify(r)
	if req.DryRun {
		ctx, cancel := context.WithTimeout(r.Context(), planTimeout)
		defer cancel()
		w, e := s.read(user)
		var p *plan
		if e == nil {
			p, e = s.check(ctx, act, w, req)
		}
		if e != nil {
			httpjson.Write(rw, e.status, e)
			return
		}
		httpjson.Write(rw, http.StatusOK, p.preview)
		return
	}

	// Only a valid name gets into the log.
	base := audit.Entry{User: user, SourceIP: ip, Action: act.audit, Target: "invalid"}
	if ValidName(req.Name) {
		base.Target = req.Name
	}
	res, e := s.run(background(r), act, user, req, base)
	if e != nil {
		httpjson.Write(rw, e.status, e)
		return
	}
	httpjson.Write(rw, http.StatusOK, res)
}

func decode(r *http.Request, req *request) *Error {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return refuse(http.StatusUnsupportedMediaType, httpjson.CodeBadRequest)
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if dec.Decode(req) != nil {
		return refuse(http.StatusBadRequest, httpjson.CodeBadRequest)
	}
	return nil
}

// check plans a request with what the system says now. It only reads.
func (s *Service) check(ctx context.Context, act action, w *world, req request) (*plan, *Error) {
	if w.regErr != nil {
		return nil, &Error{status: http.StatusConflict, refused: true, Code: CodeRegistryRead}
	}
	p, e := act.plan(s, ctx, w, req)
	if e != nil {
		return nil, e
	}
	p.preview.Confirm = zfs.ConfirmSimple
	if act.typed {
		p.preview.Confirm = zfs.ConfirmTyped
	}
	if p.preview.Warnings == nil {
		p.preview.Warnings = []Warning{}
	}
	p.preview.Commands = []string{}
	for _, st := range p.steps {
		p.preview.Commands = append(p.preview.Commands, zfs.Preview(st.path, st.args))
	}
	return p, nil
}

// run checks everything again under the lock, runs the commands and writes the
// audit log: one entry per request, or one per change of a member.
func (s *Service) run(base context.Context, act action, user string, req request, entry audit.Entry) (*Result, *Error) {
	record := func(e *Error) {
		if e != nil {
			entry.Err, entry.Refused = e, e.refused
		}
		s.Audit.Record(entry)
	}
	fail := func(e *Error) (*Result, *Error) {
		record(e)
		return nil, e
	}
	if !s.lock.TryLock() {
		return fail(refuse(http.StatusConflict, zfs.CodeActionInProgress))
	}
	defer s.lock.Unlock()

	w, e := s.read(user)
	if e != nil {
		return fail(e)
	}
	ctx, cancel := context.WithTimeout(base, planTimeout)
	defer cancel()
	p, e := s.check(ctx, act, w, req)
	if e != nil {
		return fail(e)
	}
	entry.Details, entry.Change = p.details, p.change
	switch {
	case !req.Confirm || act.typed && req.ConfirmName == "":
		return fail(refuse(http.StatusBadRequest, zfs.CodeConfirmationRequired))
	case act.typed && req.ConfirmName != req.Name:
		return fail(refuse(http.StatusBadRequest, zfs.CodeConfirmationMismatch))
	case len(p.preview.Warnings) > 0 && !req.NumberConfirmed:
		return fail(refuse(http.StatusConflict, CodeNumberWarning))
	}

	reg := w.reg.clone()
	if p.claim != nil {
		p.claim(reg)
		if err := reg.save(s.StateDir); err != nil {
			s.Log.Error("saving the list of accounts failed", "error", err)
			return fail(&Error{status: http.StatusInternalServerError, Code: CodeRegistrySave})
		}
	}
	// Whether the request has an entry of its own, or only its steps have one.
	n := len(p.steps)
	whole := n == 0 || p.steps[n-1].audit == ""
	var applied []string
	for _, st := range p.steps {
		e := s.step(base, st)
		if st.audit != "" {
			one := entry
			one.Action, one.Details, one.Change = st.audit, st.details, nil
			if e != nil {
				one.Err, one.Refused = e, e.refused
			}
			s.Audit.Record(one)
		}
		if e == nil {
			if st.label != "" {
				applied = append(applied, st.label)
			}
			if st.after != nil {
				st.after(base)
			}
			continue
		}
		s.Log.Warn("changing an account failed", "action", act.audit, "target", entry.Target, "error", e.Error())
		if p.claim != nil {
			if err := w.reg.save(s.StateDir); err != nil {
				s.Log.Error("saving the list of accounts failed", "error", err)
			}
		}
		e.Applied = applied
		if whole {
			record(e)
		}
		return nil, e
	}
	res := &Result{Name: p.preview.Name, Number: p.preview.Number, Warning: p.warning}
	if p.settle != nil {
		p.settle(reg)
		if err := reg.save(s.StateDir); err != nil {
			// Nothing is lost: the next change finds that the account is
			// gone (reconcile).
			s.Log.Error("saving the list of accounts failed", "error", err)
			res.Warning = CodeRegistrySave
		}
	}
	if whole {
		record(nil)
	}
	if p.endSessions {
		ctx, cancel := context.WithTimeout(base, commandTimeout)
		defer cancel()
		if err := samba.EndSessions(ctx, s.runner, p.preview.Name); err != nil {
			s.Log.Warn("closing the connections of a user failed", "target", p.preview.Name, "error", err)
			res.Warning = WarnSMBSessions
		}
	}
	return res, nil
}

// step runs one command and looks at the result.
func (s *Service) step(base context.Context, st step) *Error {
	ctx, cancel := context.WithTimeout(base, commandTimeout)
	defer cancel()
	var err error
	if st.input != nil {
		_, err = s.runner.RunInput(ctx, *st.input, st.path, st.args...)
	} else {
		_, err = s.runner.Run(ctx, st.path, st.args...)
	}
	if st.smb != nil {
		// Not with ctx: the time can be used up.
		check, cancel := context.WithTimeout(base, commandTimeout)
		defer cancel()
		switch {
		case st.smb(check) && (st.input == nil || err == nil):
			return nil
		case ctx.Err() != nil:
			return &Error{status: http.StatusGatewayTimeout, Code: CodeTimeout}
		}
		return &Error{status: http.StatusInternalServerError, Code: CodeSMBFailed, Message: samba.Message(err)}
	}
	sys, rerr := readSystem(s.etc)
	if rerr == nil && st.done(sys) {
		return nil
	}
	if err == nil {
		// It reported success, but nothing has changed.
		return &Error{status: http.StatusInternalServerError, Code: CodeCommandFailed}
	}
	if ctx.Err() != nil {
		return &Error{status: http.StatusGatewayTimeout, Code: CodeTimeout}
	}
	return mapError(err)
}

// mapError turns the exit code of a program into an answer. The numbers are
// those of shadow-utils 4.17.
func mapError(err error) *Error {
	e := &Error{status: http.StatusInternalServerError, Code: CodeCommandFailed}
	var ce *sysexec.CommandError
	if !errors.As(err, &ce) {
		return e
	}
	e.Message = strings.ToValidUTF8(strings.Join(strings.Fields(ce.Stderr), " "), "?")
	conflict := func(code string) *Error {
		e.status, e.Code = http.StatusConflict, code
		return e
	}
	switch ce.ExitCode {
	case 1, 10:
		if strings.Contains(ce.Stderr, "cannot lock") {
			return conflict(CodeLocked)
		}
	case 4:
		return conflict(CodeNumberTaken)
	case 8:
		if strings.HasPrefix(ce.Command, UserdelPath) {
			return conflict(CodeUserBusy)
		}
		return conflict(CodeGroupIsPrimary)
	case 9:
		return conflict(CodeNameTaken)
	}
	return e
}

// newNumber finds or checks the number of a new account or group.
func (s *Service) newNumber(ctx context.Context, w *world, req request) (uint32, []Warning, *Error) {
	var warnings []Warning
	warn := func(code string, names []string) {
		if len(names) > maxOwners {
			names = append(slices.Clone(names[:maxOwners]), "…")
		}
		warnings = append(warnings, Warning{Code: code, Detail: strings.Join(names, ", ")})
	}
	if req.Number == nil {
		n, use, e := s.pickNumber(ctx, w)
		if e != nil {
			return 0, nil, e
		}
		if req.ExpectedNumber != 0 && req.ExpectedNumber != n {
			return 0, nil, refuse(http.StatusConflict, CodePreviewOutdated)
		}
		if len(use.unknown) > 0 {
			warn(WarnNumberUnknown, use.unknown)
		}
		return n, warnings, nil
	}
	n := *req.Number
	if n < MinNumber || n > MaxNumber {
		return 0, nil, refuse(http.StatusBadRequest, CodeInvalidNumber)
	}
	taken, err := s.names.numberTaken(n)
	if err != nil {
		return 0, nil, s.internal("looking up a number failed", err)
	}
	if taken || w.sys.numberUsed(n) {
		return 0, nil, refuse(http.StatusConflict, CodeNumberTaken)
	}
	if name, used := w.reg.usedBy(n); used {
		warn(WarnNumberUsed, []string{name})
	}
	uses, err := s.numberUses(ctx, []uint32{n})
	switch {
	case err != nil:
		s.Log.Warn("checking with zfs who owns files failed", "error", err)
		return 0, nil, &Error{status: http.StatusInternalServerError, Code: CodeNumberCheck}
	case len(uses[n].datasets) > 0:
		warn(WarnNumberFiles, uses[n].datasets)
	case len(uses[n].unknown) > 0:
		warn(WarnNumberUnknown, uses[n].unknown)
	}
	return n, warnings, nil
}

// newName checks the name of a new account or group.
func (s *Service) newName(w *world, name string) *Error {
	switch {
	case !ValidName(name):
		return refuse(http.StatusBadRequest, CodeInvalidName)
	case reservedName(name, w.adminNames):
		return refuse(http.StatusConflict, CodeReservedName)
	case w.sys.user(name) != nil || w.sys.group(name) != nil:
		return refuse(http.StatusConflict, CodeNameTaken)
	}
	taken, err := s.names.taken(name)
	if err != nil {
		return s.internal("looking up a name failed", err)
	}
	if taken {
		return refuse(http.StatusConflict, CodeNameTaken)
	}
	return nil
}

func number(n uint32) string { return strconv.FormatUint(uint64(n), 10) }

func (s *Service) planUserCreate(ctx context.Context, w *world, req request) (*plan, *Error) {
	if e := s.newName(w, req.Name); e != nil {
		return nil, e
	}
	display := ""
	if req.DisplayName != nil {
		display = *req.DisplayName
	}
	if !ValidDisplayName(display) {
		return nil, refuse(http.StatusBadRequest, CodeInvalidDisplay)
	}
	n, warnings, e := s.newNumber(ctx, w, req)
	if e != nil {
		return nil, e
	}
	if e := s.notShared("", req.Name); e != nil {
		return nil, e
	}
	old, blocked, e := s.smbRemoval(ctx, req.Name)
	if e != nil {
		return nil, e
	}
	id := req.newID()
	return &plan{
		preview: Preview{Name: req.Name, Number: n, Warnings: warnings, SMBBlocked: blocked},
		details: []slog.Attr{slog.String("uid", number(n))},
		change:  &audit.Change{New: map[string]any{"display_name": orNone(display)}},
		claim:   func(r *registry) { r.setUser(registryUser{Name: req.Name, UID: n, ID: id}) },
		steps: append(old, step{
			path: UseraddPath,
			// Without home directory, without a mailbox and without
			// ranges of subordinate IDs (for containers).
			args: []string{"-M", "-U", "-u", number(n), "-d", "/nonexistent", "-s", NologinShell,
				"-K", "SUB_UID_COUNT=0", "-K", "SUB_GID_COUNT=0", "-c", comment(display, id), req.Name},
			done: func(sys *system) bool {
				u := sys.user(req.Name)
				return u != nil && u.uid == n && u.mark == id
			},
		}),
	}, nil
}

func orNone(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// managedUser returns an account that may be changed.
func (w *world) managedUser(name string) (*passwdUser, *Error) {
	if !ValidName(name) {
		return nil, refuse(http.StatusBadRequest, CodeInvalidName)
	}
	u := w.sys.user(name)
	if u == nil || !w.listedUser(u) {
		return nil, refuse(http.StatusNotFound, CodeUserNotFound)
	}
	if a := w.account(u); !a.Editable {
		return nil, notManaged(CodeNotManaged, a.Reason, a.Foreign)
	}
	return u, nil
}

func (w *world) managedGroup(name string) (*groupEntry, *Error) {
	if !ValidName(name) {
		return nil, refuse(http.StatusBadRequest, CodeInvalidName)
	}
	g := w.sys.group(name)
	if g == nil || !w.listedGroup(g) {
		return nil, refuse(http.StatusNotFound, CodeGroupNotFound)
	}
	if i := w.groupInfo(g); !i.Editable {
		return nil, notManaged(CodeNotManaged, i.Reason, nil)
	}
	return g, nil
}

func notManaged(code, reason string, foreign []string) *Error {
	e := refuse(http.StatusConflict, code)
	e.Reason = reason
	if reason == ReasonSystemGroup {
		e.Message = strings.Join(foreign, ", ")
	}
	return e
}

func (s *Service) planUserUpdate(_ context.Context, w *world, req request) (*plan, *Error) {
	u, e := w.managedUser(req.Name)
	if e != nil {
		return nil, e
	}
	if req.DisplayName == nil || !ValidDisplayName(*req.DisplayName) {
		return nil, refuse(http.StatusBadRequest, CodeInvalidDisplay)
	}
	display := *req.DisplayName
	if display == u.display {
		return nil, refuse(http.StatusConflict, CodeNoChanges)
	}
	return &plan{
		preview: Preview{Name: u.name, Number: u.uid},
		change:  &audit.Change{Old: map[string]any{"display_name": orNone(u.display)}, New: map[string]any{"display_name": orNone(display)}},
		steps: []step{{
			path: UsermodPath, args: []string{"-c", comment(display, u.mark), u.name},
			done: func(sys *system) bool {
				now := sys.user(u.name)
				return now != nil && now.uid == u.uid && now.display == display && now.mark == u.mark
			},
		}},
	}, nil
}

func (s *Service) planUserDelete(ctx context.Context, w *world, req request) (*plan, *Error) {
	u, e := w.managedUser(req.Name)
	if e != nil {
		return nil, e
	}
	// userdel leaves the group if somebody else uses it, and still reports
	// success.
	own := w.privateGroup(u)
	others := slices.Concat(own.members, w.sys.primaryOf(own.gid))
	others = slices.DeleteFunc(others, func(n string) bool { return n == u.name })
	if len(others) > 0 {
		slices.Sort(others)
		e := refuse(http.StatusConflict, CodePrivateGroupUsed)
		e.Message = strings.Join(slices.Compact(others), ", ")
		return nil, e
	}
	if e := s.notShared("user", u.name); e != nil {
		return nil, e
	}
	// The entry of Samba goes first. If that fails, nothing is deleted.
	entry, blocked, e := s.smbRemoval(ctx, u.name)
	if e != nil {
		return nil, e
	}
	p := &plan{
		preview: Preview{Name: u.name, Number: u.uid, SMB: len(entry) > 0, SMBBlocked: blocked},
		details: []slog.Attr{slog.String("uid", number(u.uid))},
		change:  &audit.Change{Old: map[string]any{"display_name": orNone(u.display)}},
		settle: func(r *registry) {
			r.dropUser(u.name)
			r.noteUsed(u.uid, u.name)
			if own.gid != u.uid {
				r.noteUsed(own.gid, u.name)
			}
		},
		steps: append(entry, step{
			path: UserdelPath, args: []string{u.name}, // never -r or -f: files stay
			done: func(sys *system) bool { return sys.user(u.name) == nil },
		}),
	}
	if blocked != nil {
		p.details = append(p.details, slog.String("smb_entry", "not touched: "+blocked.Code))
		if blocked.Code != samba.CodeNotInstalled {
			p.warning = WarnSMBUntouched
		}
	}

	if req.DryRun {
		o := s.owned(ctx, "user", u.uid)
		p.preview.Files = &o
	}
	return p, nil
}

func (s *Service) planUserAdopt(_ context.Context, w *world, req request) (*plan, *Error) {
	if !ValidName(req.Name) {
		return nil, refuse(http.StatusBadRequest, CodeInvalidName)
	}
	u := w.sys.user(req.Name)
	if u == nil || !w.listedUser(u) {
		return nil, refuse(http.StatusNotFound, CodeUserNotFound)
	}
	if a := w.account(u); !a.Adoptable {
		return nil, notManaged(CodeNotAdoptable, a.Reason, a.Foreign)
	}
	id := u.mark
	p := &plan{preview: Preview{Name: u.name, Number: u.uid}, details: []slog.Attr{slog.String("uid", number(u.uid))}}
	if id == "" {
		id = req.newID()
		p.steps = []step{{
			path: UsermodPath, args: []string{"-c", comment(u.display, id), u.name},
			done: func(sys *system) bool {
				now := sys.user(u.name)
				return now != nil && now.uid == u.uid && now.mark == id
			},
		}}
	}
	p.claim = func(r *registry) { r.setUser(registryUser{Name: u.name, UID: u.uid, ID: id}) }
	return p, nil
}

func (s *Service) planGroupCreate(ctx context.Context, w *world, req request) (*plan, *Error) {
	if e := s.newName(w, req.Name); e != nil {
		return nil, e
	}
	n, warnings, e := s.newNumber(ctx, w, req)
	if e != nil {
		return nil, e
	}
	if e := s.notShared("", req.Name); e != nil {
		return nil, e
	}
	entry := registryGroup{Name: req.Name, GID: n}
	return &plan{
		preview: Preview{Name: req.Name, Number: n, Warnings: warnings},
		details: []slog.Attr{slog.String("gid", number(n))},
		claim:   func(r *registry) { r.setGroup(entry) },
		steps: []step{{
			path: GroupaddPath, args: []string{"-g", number(n), req.Name},
			done: func(sys *system) bool {
				g := sys.group(req.Name)
				return g != nil && g.gid == n
			},
		}},
	}, nil
}

func (s *Service) planGroupMembers(_ context.Context, w *world, req request) (*plan, *Error) {
	g, e := w.managedGroup(req.Name)
	if e != nil {
		return nil, e
	}
	if len(req.Add)+len(req.Remove) == 0 {
		return nil, refuse(http.StatusConflict, CodeNoChanges)
	}
	if len(req.Add)+len(req.Remove) > maxMembers {
		return nil, refuse(http.StatusBadRequest, httpjson.CodeBadRequest)
	}
	p := &plan{preview: Preview{Name: g.name, Number: g.gid}}
	seen := map[string]bool{}
	for i, name := range slices.Concat(req.Remove, req.Add) {
		u, e := w.managedUser(name)
		if e != nil {
			if e.Message == "" && ValidName(name) {
				e.Message = name
			}
			return nil, e
		}
		add := i >= len(req.Remove)
		if seen[name] || slices.Contains(g.members, name) == add {
			return nil, refuse(http.StatusConflict, CodePreviewOutdated)
		}
		seen[name] = true
		st := step{path: GpasswdPath, args: []string{"-d", u.name, g.name}, audit: "group.member.remove",
			details: []slog.Attr{slog.String("member", u.name)}, label: u.name}
		if add {
			st.args[0], st.audit = "-a", "group.member.add"
		}
		st.done = func(sys *system) bool {
			now := sys.group(g.name)
			return now != nil && now.gid == g.gid && slices.Contains(now.members, name) == add
		}
		p.steps = append(p.steps, st)
	}
	return p, nil
}

func (s *Service) planGroupDelete(ctx context.Context, w *world, req request) (*plan, *Error) {
	g, e := w.managedGroup(req.Name)
	if e != nil {
		return nil, e
	}
	if users := w.sys.primaryOf(g.gid); len(users) > 0 {
		e := refuse(http.StatusConflict, CodeGroupIsPrimary)
		e.Message = strings.Join(users, ", ")
		return nil, e
	}
	if e := s.notShared("group", g.name); e != nil {
		return nil, e
	}
	p := &plan{
		preview: Preview{Name: g.name, Number: g.gid, Members: slices.Sorted(slices.Values(g.members))},
		details: []slog.Attr{slog.String("gid", number(g.gid))},
		change:  &audit.Change{Old: map[string]any{"members": slices.Sorted(slices.Values(g.members))}},
		settle: func(r *registry) {
			r.dropGroup(g.name)
			r.noteUsed(g.gid, g.name)
		},
		steps: []step{{
			path: GroupdelPath, args: []string{g.name},
			done: func(sys *system) bool { return sys.group(g.name) == nil },
		}},
	}
	if req.DryRun {
		o := s.owned(ctx, "group", g.gid)
		p.preview.Files = &o
	}
	return p, nil
}

func (s *Service) planGroupAdopt(_ context.Context, w *world, req request) (*plan, *Error) {
	if !ValidName(req.Name) {
		return nil, refuse(http.StatusBadRequest, CodeInvalidName)
	}
	g := w.sys.group(req.Name)
	if g == nil || !w.listedGroup(g) {
		return nil, refuse(http.StatusNotFound, CodeGroupNotFound)
	}
	if i := w.groupInfo(g); !i.Adoptable {
		return nil, notManaged(CodeNotAdoptable, i.Reason, nil)
	}
	return &plan{
		preview: Preview{Name: g.name, Number: g.gid, Members: slices.Sorted(slices.Values(g.members))},
		details: []slog.Attr{slog.String("gid", number(g.gid))},
		claim:   func(r *registry) { r.setGroup(registryGroup{Name: g.name, GID: g.gid}) },
	}, nil
}
