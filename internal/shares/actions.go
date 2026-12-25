// SPDX-License-Identifier: AGPL-3.0-only

package shares

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/atomicfile"
	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
	"github.com/hamstor-nas/hamstor/internal/samba"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// Error codes.
const (
	CodeInternal        = "shares_failed"
	CodeDatasets        = "share_datasets_unknown"
	CodeNotInstalled    = samba.CodeNotInstalled
	CodeNotSetUp        = "samba_not_set_up"
	CodeModified        = "shares_file_modified"
	CodeManual          = "smb_conf_manual"
	CodeInvalidConfig   = "samba_config_invalid"
	CodeConflict        = "samba_config_conflict"
	CodeNothingToDo     = "samba_already_set_up"
	CodeInvalidName     = "invalid_share_name"
	CodeReservedName    = "share_name_reserved"
	CodeNameTaken       = "share_name_taken"
	CodeInvalidComment  = "invalid_share_comment"
	CodeInvalidAccess   = "invalid_share_access"
	CodeUnknownAccess   = "share_access_unknown"
	CodeShareNotFound   = "share_not_found"
	CodeNotShareable    = "dataset_not_shareable"
	CodeNoChanges       = "share_no_changes"
	CodeWriteFailed     = "share_write_failed"
	CodeRestartFailed   = "samba_restart_failed"
	CodeDatasetNotFound = "dataset_not_found"
)

// Warnings of a result: the configuration is written, but not active yet.
const (
	// WarnNotRunning: smbd does not run.
	WarnNotRunning = "samba_not_running"
	// WarnReload: smbd did not take the message. It reads the file by itself
	// within a minute, but open connections keep their rights.
	WarnReload = "samba_reload_failed"
)

const (
	planTimeout    = 60 * time.Second
	commandTimeout = 30 * time.Second
	maxBody        = 64 << 10
)

// Error is a refused or failed request and its JSON answer.
type Error struct {
	status  int
	refused bool

	Code string `json:"error"`
	// Message is the output of a program, or names that are the reason.
	Message string `json:"message,omitempty"`
	// Reason is a second code: of a target or of smb.conf.
	Reason   string    `json:"reason,omitempty"`
	Problems []Problem `json:"problems,omitempty"`
}

func (e *Error) Error() string {
	msg := e.Code
	for _, s := range []string{e.Reason, e.Message} {
		if s != "" {
			msg += ": " + s
		}
	}
	for _, p := range e.Problems {
		msg += fmt.Sprintf("; %s %s", p.Code, p.Detail)
	}
	return msg
}

func refuse(status int, code string) *Error { return &Error{status: status, refused: true, Code: code} }

type request struct {
	DryRun      bool   `json:"dry_run"`
	Confirm     bool   `json:"confirm"`
	ConfirmName string `json:"confirm_name"`

	Name     string   `json:"name"`
	Dataset  string   `json:"dataset"` // create only
	Comment  string   `json:"comment"`
	ReadOnly bool     `json:"read_only"`
	Access   []Access `json:"access"`
}

// Preview is the answer to a dry run.
type Preview struct {
	Name    string `json:"name"`
	Confirm string `json:"confirm"`
	// Config is the part of the file that is new, or the whole file for the
	// setup; empty if a share is deleted.
	Config string `json:"config"`
	// Line is what is added to smb.conf, Backup the copy made before.
	Line   string `json:"line,omitempty"`
	Backup string `json:"backup,omitempty"`
	// Commands are the command lines, for display.
	Commands []string `json:"commands"`
	// Connections that are open now.
	Connections int `json:"connections"`
}

// Result is the answer after a change.
type Result struct {
	Name    string `json:"name"`
	Warning string `json:"warning,omitempty"`
}

// plan is a checked request.
type plan struct {
	preview Preview
	shares  []Share // the new list
	details []slog.Attr
	change  *audit.Change
	// strict: the effective configuration must be what hamstor wants. Not
	// for deleting, which always takes access away.
	strict bool
	// guests: a share of smb.conf with guest access is in the way, and so is a
	// requirement for encryption that has no effect. Not for changes, so that access can always be taken away.
	guests bool
	// insert is smb.conf with the new line, or "".
	insert string
	// original is smb.conf before.
	original string
	mode     os.FileMode
	commands [][]string
}

type action struct {
	audit string
	typed bool
	plan  func(*Service, context.Context, request, *plan, []Share, fileState) *Error
}

var actions = map[string]action{
	"setup":  {"share.setup", false, (*Service).planSetup},
	"create": {"share.create", false, (*Service).planCreate},
	"update": {"share.update", false, (*Service).planUpdate},
	"delete": {"share.delete", true, (*Service).planDelete},
}

func (s *Service) handleAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("action")
	act, ok := actions[id]
	if !ok {
		httpjson.Error(w, http.StatusNotFound, httpjson.CodeNotFound)
		return
	}
	var req request
	if e := decode(r, &req); e != nil {
		httpjson.Write(w, e.status, e)
		return
	}
	if req.DryRun {
		ctx, cancel := context.WithTimeout(r.Context(), planTimeout)
		defer cancel()
		p, e := s.check(ctx, act, req)
		if e != nil {
			httpjson.Write(w, e.status, e)
			return
		}
		if open, err := samba.ReadSessions(ctx, s.runner); err == nil {
			p.preview.Connections = open.Shares[req.Name]
		}
		httpjson.Write(w, http.StatusOK, p.preview)
		return
	}

	user, ip := s.identify(r)
	// Only a valid name gets into the log.
	entry := audit.Entry{User: user, SourceIP: ip, Action: act.audit, Target: "invalid"}
	switch {
	case id == "setup":
		entry.Target = "samba"
	case ValidName(req.Name):
		entry.Target = req.Name
	}
	res, e := s.run(context.WithoutCancel(r.Context()), act, req, &entry)
	if e != nil {
		entry.Err, entry.Refused = e, e.refused
		if !e.refused {
			s.Log.Warn("changing the shares failed", "action", act.audit, "target", entry.Target, "error", e.Error())
		}
	}
	s.Audit.Record(entry)
	if e != nil {
		httpjson.Write(w, e.status, e)
		return
	}
	httpjson.Write(w, http.StatusOK, res)
}

func decode(r *http.Request, req any) *Error {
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

// check plans a request with what is there now, and lets testparm check the
// complete result. It changes nothing.
func (s *Service) check(ctx context.Context, act action, req request) (*plan, *Error) {
	if !s.installed() {
		return nil, refuse(http.StatusConflict, CodeNotInstalled)
	}
	shares, state, err := readConf(s.conf)
	if err != nil {
		s.Log.Error("cannot read the list of shares", "error", err)
	}
	if err != nil || state == fileModified {
		return nil, refuse(http.StatusConflict, CodeModified)
	}
	p := &plan{strict: true, preview: Preview{Name: req.Name, Confirm: zfs.ConfirmSimple, Commands: []string{}}}
	if act.typed {
		p.preview.Confirm = zfs.ConfirmTyped
	}
	if e := act.plan(s, ctx, req, p, shares, state); e != nil {
		return nil, e
	}
	if e := s.validate(ctx, p, shares); e != nil {
		return nil, e
	}
	for _, c := range p.commands {
		p.preview.Commands = append(p.preview.Commands, zfs.Preview(c[0], c[1:]))
	}
	return p, nil
}

// smbConfNow reads smb.conf; for everything but the setup it must have the
// line.
func (s *Service) smbConfNow() (smbConf, *Error) {
	c, err := readSmbConf(s.smbConf, s.conf)
	if err != nil {
		s.Log.Error("cannot read smb.conf", "error", err)
		return c, &Error{status: http.StatusInternalServerError, Code: CodeInternal}
	}
	return c, nil
}

// validate runs testparm on copies of smb.conf and the new file.
func (s *Service) validate(ctx context.Context, p *plan, old []Share) *Error {
	c, e := s.smbConfNow()
	if e != nil {
		return e
	}
	fail := func(err error) *Error {
		s.Log.Error("checking the Samba configuration failed", "error", err)
		return &Error{status: http.StatusInternalServerError, Code: CodeInternal}
	}
	dir, err := os.MkdirTemp("", "hamstor-samba-")
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(dir)
	test := func(name, text string) (*samba.Conf, *Error) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			return nil, fail(err)
		}
		conf, err := samba.Check(ctx, s.runner, path)
		if err != nil {
			return conf, &Error{status: http.StatusConflict, refused: true, Code: CodeInvalidConfig,
				Message: strings.ReplaceAll(samba.Message(err), dir, "/etc/samba")}
		}
		return conf, nil
	}
	base, e := test("base.conf", c.replaceInclude(s.conf, ""))
	if p.strict && base != nil {
		// Before the error: an incomplete member of a domain has both.
		if prob := checkBase(base); prob != nil {
			return &Error{status: http.StatusConflict, refused: true, Code: CodeConflict, Problems: []Problem{*prob}}
		}
	}
	if e != nil {
		return e
	}
	for _, sh := range p.shares {
		if findShare(old, sh.Name) == nil && base.Share(sh.Name) != nil {
			return refuse(http.StatusConflict, CodeNameTaken)
		}
	}
	file := filepath.Join(dir, "hamstor.conf")
	if err := os.WriteFile(file, render(p.shares), 0o600); err != nil {
		return fail(err)
	}
	if p.insert != "" {
		c.text = p.insert
	}
	eff, e := test("smb.conf", c.replaceInclude(s.conf, file))
	if e != nil || !p.strict {
		return e
	}
	problems := verify(eff, p.shares)
	if requiresEncryption(base) && !requiresEncryption(eff) {
		problems = append(problems, Problem{Code: ProblemEncrypt})
	}
	if !p.guests {
		problems = slices.DeleteFunc(problems, func(p Problem) bool { return p.Code == ProblemGuest || p.Code == ProblemEncrypt })
	}
	if len(problems) > 0 {
		return &Error{status: http.StatusConflict, refused: true, Code: CodeConflict, Problems: problems}
	}
	return nil
}

func (s *Service) planSetup(_ context.Context, _ request, p *plan, shares []Share, state fileState) *Error {
	c, e := s.smbConfNow()
	if e != nil {
		return e
	}
	if c.included && state == fileOK {
		return refuse(http.StatusConflict, CodeNothingToDo)
	}
	if !c.included {
		if c.manual != "" {
			e := refuse(http.StatusConflict, CodeManual)
			e.Reason, e.Message = c.manual, includeLine(s.conf)
			return e
		}
		p.original, p.insert, p.mode = c.text, c.withInclude(s.conf), c.mode
		p.preview.Line = includeLine(s.conf)
		p.preview.Backup = s.backupName()
		p.details = append(p.details, slog.String("backup", p.preview.Backup))
	}
	p.shares, p.guests = shares, true
	p.preview.Name = "samba"
	p.preview.Config = string(render(shares))
	// The port and the NetBIOS setting only change with a restart.
	// try-restart restarts nmbd only if it is running already, so that it
	// reads the new settings; hamstor never enables, disables or stops it.
	p.commands = [][]string{
		{samba.SystemctlPath, "restart", "smbd.service"},
		{samba.SystemctlPath, "try-restart", "nmbd.service"},
	}
	return nil
}

func (s *Service) backupName() string {
	return s.smbConf + ".hamstor-" + s.now().UTC().Format("20060102-150405")
}

// ready checks that Samba uses the file.
func (s *Service) ready(state fileState) *Error {
	c, e := s.smbConfNow()
	if e != nil {
		return e
	}
	if !c.included || state != fileOK {
		return refuse(http.StatusConflict, CodeNotSetUp)
	}
	return nil
}

// people reads the users and groups that can get access.
func (s *Service) people(ctx context.Context) (people, *Error) {
	l, err := s.Accounts(ctx)
	if err != nil || l.Error != "" {
		s.Log.Error("cannot read the accounts for the shares", "error", err, "code", l.Error)
		return people{}, &Error{status: http.StatusInternalServerError, Code: CodeInternal}
	}
	return newPeople(l), nil
}

// checkFields checks what create and update have in common.
func (s *Service) checkFields(ctx context.Context, req request) *Error {
	if !ValidComment(req.Comment) {
		return refuse(http.StatusBadRequest, CodeInvalidComment)
	}
	if !validAccess(req.Access) {
		return refuse(http.StatusBadRequest, CodeInvalidAccess)
	}
	who, e := s.people(ctx)
	if e != nil {
		return e
	}
	for _, a := range req.Access {
		if !who.has(a) {
			e := refuse(http.StatusConflict, CodeUnknownAccess)
			e.Message = a.Name
			return e
		}
	}
	return nil
}

var reload = []string{samba.SmbcontrolPath, "smbd", "reload-config"}

func (s *Service) planCreate(ctx context.Context, req request, p *plan, shares []Share, state fileState) *Error {
	switch {
	case !ValidName(req.Name):
		return refuse(http.StatusBadRequest, CodeInvalidName)
	case reservedName(req.Name):
		return refuse(http.StatusConflict, CodeReservedName)
	case findShare(shares, req.Name) != nil:
		return refuse(http.StatusConflict, CodeNameTaken)
	}
	if e := s.checkFields(ctx, req); e != nil {
		return e
	}
	if e := s.ready(state); e != nil {
		return e
	}
	list, err := s.Filesystems(ctx)
	if err != nil {
		s.Log.Warn("cannot read the file systems for the shares", "error", err)
		return &Error{status: http.StatusInternalServerError, Code: CodeDatasets}
	}
	i := slices.IndexFunc(list, func(f zfs.Filesystem) bool { return f.Name == req.Dataset })
	if i < 0 {
		return refuse(http.StatusNotFound, CodeDatasetNotFound)
	}
	if t := targets(list, shares)[i]; t.Reason != "" {
		e := refuse(http.StatusConflict, CodeNotShareable)
		e.Reason = t.Reason
		return e
	}
	sh := Share{Name: req.Name, Dataset: req.Dataset, Path: list[i].Mountpoint, Comment: req.Comment, ReadOnly: req.ReadOnly, Access: sortedAccess(req.Access)}
	p.guests = true
	p.shares = append(slices.Clone(shares), sh)
	p.preview.Config = sh.section()
	p.details = []slog.Attr{slog.String("dataset", sh.Dataset)}
	p.change = &audit.Change{New: sh.fields()}
	p.commands = [][]string{reload}
	return nil
}

// fields are what the audit log shows of a share.
func (s Share) fields() map[string]any {
	names := func(write bool) any {
		var out []string
		for _, a := range sortedAccess(s.Access) {
			if a.Write == write {
				out = append(out, a.Type+":"+a.Name)
			}
		}
		return out
	}
	var comment any
	if s.Comment != "" {
		comment = s.Comment
	}
	return map[string]any{"comment": comment, "read_only": s.ReadOnly, "read": names(false), "write": names(true)}
}

func (s *Service) planUpdate(ctx context.Context, req request, p *plan, shares []Share, state fileState) *Error {
	if !ValidName(req.Name) || req.Dataset != "" {
		return refuse(http.StatusBadRequest, CodeInvalidName)
	}
	old := findShare(shares, req.Name)
	if old == nil {
		return refuse(http.StatusNotFound, CodeShareNotFound)
	}
	if e := s.checkFields(ctx, req); e != nil {
		return e
	}
	if e := s.ready(state); e != nil {
		return e
	}
	sh := *old
	sh.Comment, sh.ReadOnly, sh.Access = req.Comment, req.ReadOnly, sortedAccess(req.Access)
	if sh.section() == old.section() {
		return refuse(http.StatusConflict, CodeNoChanges)
	}
	p.change = &audit.Change{Old: old.fields(), New: sh.fields()}
	p.shares = slices.Clone(shares)
	*findShare(p.shares, req.Name) = sh
	p.preview.Config = sh.section()
	// Who lost rights is disconnected from the share; everybody else stays.
	p.commands = [][]string{reload, {samba.SmbcontrolPath, "smbd", "close-denied-share", sh.Name}}
	return nil
}

func (s *Service) planDelete(_ context.Context, req request, p *plan, shares []Share, state fileState) *Error {
	if !ValidName(req.Name) {
		return refuse(http.StatusBadRequest, CodeInvalidName)
	}
	old := findShare(shares, req.Name)
	if old == nil {
		return refuse(http.StatusNotFound, CodeShareNotFound)
	}
	p.strict = false
	p.details = []slog.Attr{slog.String("dataset", old.Dataset)}
	p.change = &audit.Change{Old: old.fields()}
	p.shares = slices.DeleteFunc(slices.Clone(shares), func(x Share) bool { return x.Name == old.Name })
	p.commands = [][]string{reload, {samba.SmbcontrolPath, "smbd", "close-share", old.Name}}
	return nil
}

// run checks everything again under the locks, writes the files and tells
// Samba.
func (s *Service) run(base context.Context, act action, req request, entry *audit.Entry) (*Result, *Error) {
	switch {
	case !req.Confirm || act.typed && req.ConfirmName == "":
		return nil, refuse(http.StatusBadRequest, zfs.CodeConfirmationRequired)
	case act.typed && req.ConfirmName != req.Name:
		return nil, refuse(http.StatusBadRequest, zfs.CodeConfirmationMismatch)
	}
	unlock, ok := s.Lock()
	if !ok {
		return nil, refuse(http.StatusConflict, zfs.CodeActionInProgress)
	}
	defer unlock()
	if pool, _, _ := strings.Cut(req.Dataset, "/"); pool != "" && zfs.ValidPoolName(pool) {
		unlock, ok := s.LockPool(pool)
		if !ok {
			return nil, refuse(http.StatusConflict, zfs.CodeActionInProgress)
		}
		defer unlock()
	}
	ctx, cancel := context.WithTimeout(base, planTimeout)
	defer cancel()
	p, e := s.check(ctx, act, req)
	if e != nil {
		return nil, e
	}
	entry.Details, entry.Change = p.details, p.change

	if err := s.write(p); err != nil {
		s.Log.Error("writing the Samba configuration failed", "error", err)
		return nil, &Error{status: http.StatusInternalServerError, Code: CodeWriteFailed, Message: err.Error()}
	}
	res := &Result{Name: p.preview.Name}
	if act.audit == "share.setup" {
		return s.restart(base, p, res)
	}
	st, err := samba.ServiceState(ctx, s.runner)
	if err == nil && !st.Running {
		res.Warning = WarnNotRunning
		return res, nil
	}
	for _, c := range p.commands {
		if err := s.command(base, c); err != nil {
			s.Log.Warn("Samba did not take over a change of the shares", "error", err)
			res.Warning = WarnReload
		}
	}
	return res, nil
}

func (s *Service) command(base context.Context, c []string) error {
	ctx, cancel := context.WithTimeout(base, commandTimeout)
	defer cancel()
	_, err := s.runner.Run(ctx, c[0], c[1:]...)
	return err
}

// write writes the file and, for the setup, the line in smb.conf. The file
// comes first: the line must not point to nothing.
func (s *Service) write(p *plan) error {
	if p.insert != "" {
		old, err := os.ReadFile(s.smbConf)
		if err != nil {
			return err
		}
		if string(old) != p.original {
			return errors.New("smb.conf was changed at the same time")
		}
		if err := atomicfile.Write(p.preview.Backup, old, p.mode); err != nil {
			return err
		}
	}
	// No secrets in it; everybody can read smb.conf, too.
	if err := atomicfile.Write(s.conf, render(p.shares), 0o644); err != nil {
		return err
	}
	if p.insert != "" {
		return atomicfile.Write(s.smbConf, []byte(p.insert), p.mode)
	}
	return nil
}

func (s *Service) restart(base context.Context, p *plan, res *Result) (*Result, *Error) {
	if err := s.command(base, p.commands[0]); err != nil {
		return nil, &Error{status: http.StatusInternalServerError, Code: CodeRestartFailed, Message: samba.Message(err)}
	}
	// nmbd need not be installed.
	if err := s.command(base, p.commands[1]); err != nil {
		s.Log.Info("restarting nmbd failed", "error", err)
	}
	return res, nil
}
