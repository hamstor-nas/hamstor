// SPDX-License-Identifier: AGPL-3.0-only

package shares

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamstor-nas/hamstor/internal/atomicfile"
	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
	"github.com/hamstor-nas/hamstor/internal/nfs"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// Warnings of an NFS result: the files are written, but not active.
const (
	WarnNFSNotRunning = "nfs_not_running"
)

// Notices of an NFS preview.
const (
	// NoticePublic: a client is outside of private networks.
	NoticePublic = "nfs_client_public"
	// NoticeAlsoSMB: the dataset is an SMB share, too.
	NoticeAlsoSMB = "nfs_also_smb"
	// NoticeRestart: the setup restarts the server, which ends open
	// connections and starts a grace period.
	NoticeRestart = "nfs_restart"
	// NoticeMask: the setup masks rpcbind and statd.
	NoticeMask = "nfs_helpers_mask"
)

// Why the setup leaves rpcbind and statd alone. Shown with the command to mask
// them by hand.
const (
	// HelperUnit: another unit needs or wants them (Detail: its name).
	HelperUnit = "nfs_helpers_unit"
	// HelperMount: an NFS mount of this machine as a client may use
	// NFSv3, now or in fstab (Detail: the mount point).
	HelperMount = "nfs_helpers_mount"
	// HelperUnknown: this could not be checked.
	HelperUnknown = "nfs_helpers_unknown"
)

// WarnMaskFailed: the setup worked, but rpcbind and statd still run.
const WarnMaskFailed = "nfs_mask_failed"

type nfsRequest struct {
	DryRun      bool   `json:"dry_run"`
	Confirm     bool   `json:"confirm"`
	ConfirmName string `json:"confirm_name"`
	// ConfirmPublicWrite confirms the clients of PublicWrite in the preview.
	ConfirmPublicWrite bool `json:"confirm_public_write"`

	Dataset string   `json:"dataset"`
	Clients []Client `json:"clients"`
}

// NFSPreview is the answer to a dry run.
type NFSPreview struct {
	Dataset string `json:"dataset"`
	Confirm string `json:"confirm"`
	// Exports is the line of the export, or the whole file for the setup;
	// empty if an export is deleted. Config is the settings file (setup).
	Exports string `json:"exports"`
	Config  string `json:"config,omitempty"`
	// Files are the files that are written; Backups the copies made before.
	Files    []string `json:"files"`
	Backups  []string `json:"backups"`
	Commands []string `json:"commands"`
	// Warnings are codes (Notice*), with the addresses for NoticePublic.
	Warnings []Problem `json:"warnings"`
	// PublicWrite are the clients outside of private networks that may
	// write. The request has to confirm them (confirm_public_write).
	PublicWrite []string `json:"public_write"`
}

type nfsPlan struct {
	preview NFSPreview
	exports []Export // the new list
	details []slog.Attr
	change  *audit.Change
	setup   bool
	// mask: the setup masks rpcbind and statd afterwards.
	mask bool
	// old content of the files; nil if there was none.
	oldExports, oldConf []byte
}

type nfsAction struct {
	audit string
	typed bool
	plan  func(*Service, context.Context, nfsRequest, *nfsPlan, []Export, fileState) *Error
}

var nfsActions = map[string]nfsAction{
	"setup":  {"share.nfs.setup", false, (*Service).planNFSSetup},
	"create": {"share.nfs.create", false, (*Service).planExportCreate},
	"update": {"share.nfs.update", false, (*Service).planExportUpdate},
	"delete": {"share.nfs.delete", true, (*Service).planExportDelete},
}

var exportfs = []string{nfs.ExportfsPath, "-r"}

func (s *Service) handleNFSAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("action")
	act, ok := nfsActions[id]
	if !ok {
		httpjson.Error(w, http.StatusNotFound, httpjson.CodeNotFound)
		return
	}
	var req nfsRequest
	if e := decode(r, &req); e != nil {
		httpjson.Write(w, e.status, e)
		return
	}
	if req.DryRun {
		ctx, cancel := context.WithTimeout(r.Context(), planTimeout)
		defer cancel()
		p, e := s.checkNFS(ctx, act, req)
		if e != nil {
			httpjson.Write(w, e.status, e)
			return
		}
		httpjson.Write(w, http.StatusOK, p.preview)
		return
	}
	user, ip := s.identify(r)
	entry := audit.Entry{User: user, SourceIP: ip, Action: act.audit, Target: "invalid"}
	switch {
	case id == "setup":
		entry.Target = "nfs"
	case zfs.ValidDatasetName(req.Dataset):
		entry.Target = req.Dataset
	}
	res, e := s.runNFS(context.WithoutCancel(r.Context()), act, req, &entry)
	if e != nil {
		entry.Err, entry.Refused = e, e.refused
		if !e.refused {
			// Without the message: it can name clients.
			s.Log.Warn("changing the NFS exports failed", "action", act.audit, "target", entry.Target, "error", e.Code)
		}
	}
	s.Audit.Record(entry)
	if e != nil {
		httpjson.Write(w, e.status, e)
		return
	}
	httpjson.Write(w, http.StatusOK, res)
}

// checkNFS plans a request with what is there now. It changes nothing.
func (s *Service) checkNFS(ctx context.Context, act nfsAction, req nfsRequest) (*nfsPlan, *Error) {
	if !s.nfsInstalled() {
		return nil, refuse(http.StatusConflict, CodeNFSNotInstalled)
	}
	exports, state, err := readExports(s.nfs.exports)
	if err != nil {
		s.Log.Error("cannot read the list of exports", "error", err)
	}
	if err != nil || state == fileModified {
		return nil, refuse(http.StatusConflict, CodeNFSModified)
	}
	p := &nfsPlan{preview: NFSPreview{Dataset: req.Dataset, Confirm: zfs.ConfirmSimple, Files: []string{}, Backups: []string{}, Commands: []string{}, Warnings: []Problem{}, PublicWrite: []string{}}}
	if act.typed {
		p.preview.Confirm = zfs.ConfirmTyped
	}
	if e := act.plan(s, ctx, req, p, exports, state); e != nil {
		return nil, e
	}
	cmd := exportfs
	if p.setup {
		cmd = []string{nfs.SystemctlPath, "restart", nfs.Unit}
	}
	p.preview.Commands = []string{zfs.Preview(cmd[0], cmd[1:])}
	if p.mask {
		p.preview.Commands = append(p.preview.Commands, zfs.Preview(nfs.MaskHelpers[0], nfs.MaskHelpers[1:]))
	}
	return p, nil
}

// conflicts refuses if the configuration of the admin is in the way, or if
// another export has the same path.
func (s *Service) conflicts(ctx context.Context, p string) *Error {
	others, err := nfs.ReadEntries(s.nfs.mainExports, s.nfs.exportsDir, s.nfs.exports)
	if err != nil {
		s.Log.Warn("cannot read the other exports", "error", err)
		return &Error{status: http.StatusInternalServerError, Code: CodeNFSOthers}
	}
	if problems := s.nfsProblems(ctx, others, true); len(problems) > 0 {
		return &Error{status: http.StatusConflict, refused: true, Code: CodeNFSConflict, Problems: problems}
	}
	for _, o := range others {
		if p != "" && filepath.Clean(o.Path) == p {
			e := refuse(http.StatusConflict, CodeExportTaken)
			e.Message = o.File
			return e
		}
	}
	return nil
}

func (s *Service) planNFSSetup(ctx context.Context, _ nfsRequest, p *nfsPlan, exports []Export, state fileState) *Error {
	svc, _, err := nfs.ServiceState(ctx, s.runner)
	var running *nfs.Service
	if err == nil {
		running = &svc
	}
	switch s.nfsSetupState(state, running) {
	case SetupModified:
		return refuse(http.StatusConflict, CodeNFSModified)
	case SetupOK:
		return refuse(http.StatusConflict, CodeNFSNothingToDo)
	}
	if e := s.conflicts(ctx, ""); e != nil {
		return e
	}
	var e *Error
	if p.oldExports, e = s.readOwn(s.nfs.exports); e != nil {
		return e
	}
	if p.oldConf, e = s.readOwn(s.nfs.conf); e != nil {
		return e
	}
	p.setup, p.exports = true, exports
	p.preview.Dataset = "nfs"
	p.preview.Exports = string(renderExports(exports))
	p.preview.Config = string(renderNFSConf())
	p.preview.Files = []string{s.nfs.exports, s.nfs.conf}
	for _, f := range []struct {
		name string
		old  []byte
		new  []byte
	}{{s.nfs.exports, p.oldExports, renderExports(exports)}, {s.nfs.conf, p.oldConf, renderNFSConf()}} {
		if f.old != nil && string(f.old) != string(f.new) {
			p.preview.Backups = append(p.preview.Backups, s.backupOf(f.name))
		}
	}
	p.preview.Warnings = append(p.preview.Warnings, Problem{Code: NoticeRestart})
	masked, used := s.helperUsers(ctx)
	switch {
	case masked:
		p.details = append(p.details, slog.String("helpers", "masked before"))
	case len(used) > 0:
		p.preview.Warnings = append(p.preview.Warnings, used...)
		p.details = append(p.details, slog.String("helpers", "kept"))
	default:
		p.mask = true
		p.preview.Warnings = append(p.preview.Warnings, Problem{Code: NoticeMask})
	}
	return nil
}

// helperUsers says whether rpcbind and statd are masked already, and what on
// this machine may still need them. In doubt they are needed.
func (s *Service) helperUsers(ctx context.Context) (bool, []Problem) {
	st, err := nfs.ReadHelpers(ctx, s.runner)
	if err != nil {
		s.Log.Warn("cannot read which units use rpcbind and statd", "error", err)
		return false, []Problem{{Code: HelperUnknown}}
	}
	if st.Masked {
		return true, nil
	}
	out := []Problem{}
	for _, u := range st.Users {
		out = append(out, Problem{Code: HelperUnit, Detail: u})
	}
	mounts, err := nfs.OldMounts(s.nfs.mounts, s.nfs.fstab)
	if err != nil {
		s.Log.Warn("cannot read the NFS mounts of this machine", "error", err)
		return false, append(out, Problem{Code: HelperUnknown})
	}
	for _, m := range mounts {
		out = append(out, Problem{Code: HelperMount, Detail: m})
	}
	return false, out
}

func (s *Service) backupOf(name string) string {
	// Not read by the server: only *.conf and *.exports are.
	return name + ".hamstor-" + s.now().UTC().Format("20060102-150405")
}

// readOwn reads a file of hamstor; nil if there is none.
func (s *Service) readOwn(name string) ([]byte, *Error) {
	data, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		s.Log.Error("cannot read a file of the NFS server", "file", name, "error", err)
		return nil, &Error{status: http.StatusInternalServerError, Code: CodeInternal}
	}
	return data, nil
}

// nfsReady checks that the server uses the settings of hamstor.
func (s *Service) nfsReady(ctx context.Context, state fileState) *Error {
	svc, _, err := nfs.ServiceState(ctx, s.runner)
	var running *nfs.Service
	if err == nil {
		running = &svc
	}
	if s.nfsSetupState(state, running) != SetupOK {
		return refuse(http.StatusConflict, CodeNFSNotSetUp)
	}
	return nil
}

// target finds the file system to export, and checks that it can be.
func (s *Service) target(ctx context.Context, dataset string, exports []Export) (zfs.Filesystem, *Error) {
	list, err := s.Filesystems(ctx)
	if err != nil {
		s.Log.Warn("cannot read the file systems for the exports", "error", err)
		return zfs.Filesystem{}, &Error{status: http.StatusInternalServerError, Code: CodeDatasets}
	}
	i := slices.IndexFunc(list, func(f zfs.Filesystem) bool { return f.Name == dataset })
	if i < 0 {
		return zfs.Filesystem{}, refuse(http.StatusNotFound, CodeDatasetNotFound)
	}
	if t := exportTargets(list, exports)[i]; t.Reason != "" {
		e := refuse(http.StatusConflict, CodeNotShareable)
		e.Reason = t.Reason
		return zfs.Filesystem{}, e
	}
	return list[i], nil
}

// clients checks the clients of a request.
func clientsOf(req nfsRequest) ([]Client, *Error) {
	list, reason, detail := checkClients(req.Clients)
	if reason != "" {
		e := refuse(http.StatusBadRequest, CodeInvalidClient)
		e.Reason, e.Message = reason, detail
		return nil, e
	}
	return list, nil
}

// warn adds the warnings about an export to the preview.
func (s *Service) warn(p *nfsPlan, e Export) {
	var public []string
	for _, c := range e.Clients {
		if Public(netipPrefix(c.Address)) {
			public = append(public, c.Address)
			if c.Write {
				p.preview.PublicWrite = append(p.preview.PublicWrite, c.Address)
			}
		}
	}
	if len(public) > 0 {
		p.preview.Warnings = append(p.preview.Warnings, Problem{Code: NoticePublic, Detail: strings.Join(public, ", ")})
	}
	smb, _, _ := readConf(s.conf)
	var names []string
	for _, sh := range sorted(smb) {
		if sh.Dataset == e.Dataset {
			names = append(names, sh.Name)
		}
	}
	if len(names) > 0 {
		p.preview.Warnings = append(p.preview.Warnings, Problem{Code: NoticeAlsoSMB, Detail: strings.Join(names, ", ")})
	}
}

// fields are what the audit log shows of an export. The addresses are
// configuration, like the users of an SMB share.
func (e Export) fields() map[string]any {
	names := func(write bool) any {
		var out []string
		for _, c := range e.Clients {
			if c.Write == write {
				out = append(out, c.Address)
			}
		}
		return out
	}
	return map[string]any{"path": e.Path, "read": names(false), "write": names(true)}
}

func (s *Service) planExportCreate(ctx context.Context, req nfsRequest, p *nfsPlan, exports []Export, state fileState) *Error {
	if !zfs.ValidDatasetName(req.Dataset) {
		return refuse(http.StatusBadRequest, CodeDatasetNotFound)
	}
	clients, e := clientsOf(req)
	if e != nil {
		return e
	}
	if e := s.nfsReady(ctx, state); e != nil {
		return e
	}
	f, e := s.target(ctx, req.Dataset, exports)
	if e != nil {
		return e
	}
	if e := s.conflicts(ctx, f.Mountpoint); e != nil {
		return e
	}
	x := Export{Dataset: req.Dataset, Path: f.Mountpoint, Clients: clients}
	p.exports = append(slices.Clone(exports), x)
	p.preview.Exports = x.line()
	p.preview.Files = []string{s.nfs.exports}
	p.change = &audit.Change{New: x.fields()}
	s.warn(p, x)
	return nil
}

func (s *Service) planExportUpdate(ctx context.Context, req nfsRequest, p *nfsPlan, exports []Export, state fileState) *Error {
	old := findExport(exports, req.Dataset)
	if old == nil {
		return refuse(http.StatusNotFound, CodeExportNotFound)
	}
	clients, e := clientsOf(req)
	if e != nil {
		return e
	}
	if e := s.nfsReady(ctx, state); e != nil {
		return e
	}
	if e := s.conflicts(ctx, old.Path); e != nil {
		return e
	}
	x := *old
	x.Clients = clients
	if x.line() == old.line() {
		return refuse(http.StatusConflict, CodeExportNoChanges)
	}
	p.exports = slices.Clone(exports)
	*findExport(p.exports, req.Dataset) = x
	p.preview.Exports = x.line()
	p.preview.Files = []string{s.nfs.exports}
	p.change = &audit.Change{Old: old.fields(), New: x.fields()}
	s.warn(p, x)
	return nil
}

// planExportDelete takes access away, which must always be possible: neither
// the setup nor a conflict stops it.
func (s *Service) planExportDelete(_ context.Context, req nfsRequest, p *nfsPlan, exports []Export, _ fileState) *Error {
	old := findExport(exports, req.Dataset)
	if old == nil {
		return refuse(http.StatusNotFound, CodeExportNotFound)
	}
	p.exports = slices.DeleteFunc(slices.Clone(exports), func(x Export) bool { return x.Dataset == old.Dataset })
	p.preview.Files = []string{s.nfs.exports}
	p.change = &audit.Change{Old: old.fields()}
	return nil
}

// runNFS checks everything again under the locks, writes the files and tells
// the server. If the server does not take them, the old files come back.
func (s *Service) runNFS(base context.Context, act nfsAction, req nfsRequest, entry *audit.Entry) (*Result, *Error) {
	switch {
	case !req.Confirm || act.typed && req.ConfirmName == "":
		return nil, refuse(http.StatusBadRequest, zfs.CodeConfirmationRequired)
	case act.typed && req.ConfirmName != req.Dataset:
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
	p, e := s.checkNFS(ctx, act, req)
	if e != nil {
		return nil, e
	}
	// Anyone in such a network can write as any user but root: the client
	// sends the numbers. Checked on the plan, so also for an update.
	if len(p.preview.PublicWrite) > 0 && !req.ConfirmPublicWrite {
		return nil, refuse(http.StatusBadRequest, CodePublicWrite)
	}
	entry.Details, entry.Change = p.details, p.change
	if p.setup {
		return s.runNFSSetup(base, p, entry)
	}
	old, e := s.readOwn(s.nfs.exports)
	if e != nil {
		return nil, e
	}
	if err := s.writeOwn(s.nfs.exports, renderExports(p.exports)); err != nil {
		s.Log.Error("writing the NFS exports failed", "error", err)
		return nil, &Error{status: http.StatusInternalServerError, Code: CodeWriteFailed, Message: err.Error()}
	}
	res := &Result{Name: req.Dataset}
	if err := s.command(base, exportfs); err != nil {
		return nil, s.rollback(base, []own{{s.nfs.exports, old}}, exportfs, &Error{status: http.StatusConflict, Code: CodeExportFailed, Message: nfs.Message(err)})
	}
	if missing := s.notExported(p.exports); missing != "" {
		return nil, s.rollback(base, []own{{s.nfs.exports, old}}, exportfs, &Error{status: http.StatusInternalServerError, Code: CodeExportFailed, Message: missing})
	}
	if st, _, err := nfs.ServiceState(ctx, s.runner); err == nil && !st.Running {
		res.Warning = WarnNFSNotRunning
	}
	return res, nil
}

func (s *Service) runNFSSetup(base context.Context, p *nfsPlan, entry *audit.Entry) (*Result, *Error) {
	for _, b := range p.preview.Backups {
		old := p.oldExports
		if strings.HasPrefix(b, s.nfs.conf) {
			old = p.oldConf
		}
		if err := atomicfile.Write(b, old, 0o644); err != nil {
			s.Log.Error("writing a backup failed", "error", err)
			return nil, &Error{status: http.StatusInternalServerError, Code: CodeWriteFailed, Message: err.Error()}
		}
		entry.Details = append(entry.Details, slog.String("backup", b))
	}
	// The exports first: the server reads them when it starts.
	err := s.writeOwn(s.nfs.exports, renderExports(p.exports))
	if err == nil {
		err = s.writeOwn(s.nfs.conf, renderNFSConf())
	}
	if err != nil {
		s.Log.Error("writing the NFS configuration failed", "error", err)
		return nil, s.restore(p.own(s), &Error{status: http.StatusInternalServerError, Code: CodeWriteFailed, Message: err.Error()})
	}
	restart := []string{nfs.SystemctlPath, "restart", nfs.Unit}
	if err := s.command(base, restart); err != nil {
		return nil, s.rollback(base, p.own(s), restart, &Error{status: http.StatusInternalServerError, Code: CodeNFSRestart, Message: nfs.Message(err)})
	}
	if v, err := nfs.ReadVersions(s.nfs.procDir); err != nil || v.Old || !v.V4 {
		return nil, s.rollback(base, p.own(s), restart, &Error{status: http.StatusInternalServerError, Code: CodeNFSRestart})
	}
	res := &Result{Name: "nfs"}
	if p.mask {
		// The setup itself worked: a failure here is a warning.
		err := s.command(base, nfs.MaskHelpers)
		if err == nil {
			ctx, cancel := context.WithTimeout(base, commandTimeout)
			_, running, rerr := nfs.ServiceState(ctx, s.runner)
			cancel()
			if rerr != nil || len(running) > 0 {
				err = errors.New("still running")
			}
		}
		if err != nil {
			s.Log.Error("masking rpcbind and statd failed", "error", nfs.Message(err))
			res.Warning = WarnMaskFailed
			entry.Details = append(entry.Details, slog.String("helpers", "mask failed"))
		} else {
			entry.Details = append(entry.Details, slog.String("helpers", "masked"))
		}
	}
	return res, nil
}

func (p *nfsPlan) own(s *Service) []own {
	return []own{{s.nfs.exports, p.oldExports}, {s.nfs.conf, p.oldConf}}
}

// writeOwn writes a file of hamstor; its directory may be missing.
func (s *Service) writeOwn(name string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	// No secrets in it; /etc/exports can be read by everybody, too.
	return atomicfile.Write(name, data, 0o644)
}

// own is a file of hamstor and its content before; nil if there was none.
type own struct {
	name string
	old  []byte
}

// restore puts back the old content of the files, or removes them.
func (s *Service) restore(files []own, e *Error) *Error {
	var errs []error
	for _, f := range files {
		if f.old == nil {
			if err := os.Remove(f.name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		errs = append(errs, s.writeOwn(f.name, f.old))
	}
	if err := errors.Join(errs...); err != nil {
		s.Log.Error("restoring the NFS configuration failed", "error", err)
		return &Error{status: http.StatusInternalServerError, Code: CodeNFSRollback, Reason: e.Code, Message: e.Message}
	}
	return e
}

// rollback restores the files and runs cmd again, so that the server uses the
// old ones. If exportfs fails again, the old files have the same error (e.g.
// one in /etc/exports): it goes on with the rest, as before. If the server
// does not start again, that is worse than before.
func (s *Service) rollback(base context.Context, files []own, cmd []string, e *Error) *Error {
	if r := s.restore(files, e); r != e {
		return r
	}
	if err := s.command(base, cmd); err != nil {
		// Not the message: it can name clients.
		s.Log.Error("the NFS server did not take the old configuration again", "command", cmd[0])
		if cmd[0] != nfs.ExportfsPath {
			return &Error{status: http.StatusInternalServerError, Code: CodeNFSRollback, Reason: e.Code, Message: e.Message}
		}
	}
	return e
}

// notExported compares the exports with what exportfs wrote to etab; it names
// the first one that is missing or has other rights.
func (s *Service) notExported(list []Export) string {
	data, err := os.ReadFile(s.nfs.etab)
	if err != nil {
		return "etab: " + err.Error()
	}
	have := map[string]string{} // path and client: options
	for line := range strings.Lines(string(data)) {
		p, rest, ok := strings.Cut(strings.TrimRight(line, "\n"), "\t")
		client, opts, ok2 := strings.Cut(rest, "(")
		if ok && ok2 {
			have[p+" "+client] = strings.TrimSuffix(opts, ")")
		}
	}
	for _, e := range list {
		for _, c := range e.Clients {
			opts, ok := have[e.Path+" "+c.Address]
			want := "ro"
			if c.Write {
				want = "rw"
			}
			if !ok || lastRight(opts) != want || !slices.Contains(strings.Split(opts, ","), "root_squash") {
				return e.Path
			}
		}
	}
	return ""
}

// lastRight is the rw or ro that counts: exportfs repeats them.
func lastRight(opts string) string {
	right := ""
	for o := range strings.SplitSeq(opts, ",") {
		if o == "rw" || o == "ro" {
			right = o
		}
	}
	return right
}
