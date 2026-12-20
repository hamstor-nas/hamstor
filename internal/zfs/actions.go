// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/auth"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
)

// Write actions on pools. Every action is a fixed operation in the table
// below: the program path and arguments are fixed in code, the pool name
// is the only variable and must name a pool of the current pool list. The
// state preconditions are checked against a fresh pool status (never the
// stale copy), but zpool stays the final judge; its errors are mapped to
// an error code plus a short message.
//
// The actions (scrub, clear, export, import) return within seconds to a
// minute, so they run synchronously in the request, each with its own
// timeout. A later long-running action would need a job queue.
//
// Destructive actions (export, later destroy) are guarded: they are refused
// for the protected pools (see protect.go), and for all pools while the
// protected set cannot be determined.

// Confirmation levels. "simple": the client confirms with {"confirm":
// true}. "typed": the client also sends the pool name, which must equal
// the target (for destructive actions).
const (
	ConfirmSimple = "simple"
	ConfirmTyped  = "typed"
)

// Action IDs (the last path segment of the action endpoints).
const (
	ActionScrubStart = "scrub-start"
	ActionScrubPause = "scrub-pause"
	ActionScrubStop  = "scrub-stop"
	ActionClear      = "clear"
	ActionExport     = "export"
)

// Error codes of the action endpoints (besides the pool endpoint codes).
const (
	CodeUnknownAction        = "unknown_action"
	CodeConfirmationRequired = "confirmation_required"
	CodeConfirmationMismatch = "confirmation_mismatch"
	CodeActionInProgress     = "action_in_progress"
	CodeScrubRunning         = "scrub_running"
	CodeResilverRunning      = "resilver_running"
	CodeNoScrubRunning       = "no_scrub_running"
	CodeScrubPaused          = "scrub_already_paused"
	CodePoolSuspended        = "pool_suspended"
	CodePoolReadOnly         = "pool_read_only"
	CodeActionFailed         = "zfs_action_failed"
	CodeActionTimeout        = "zfs_action_timeout"
	CodeProtected            = "protected"
	CodeProtectionUnknown    = "protection_unknown"
	CodePoolBusy             = "pool_busy"
)

// ActionTimeout bounds the scrub and clear operations.
const ActionTimeout = DefaultTimeout

// ExportTimeout bounds an export: zpool unmounts every dataset first.
const ExportTimeout = 60 * time.Second

// actionGrace is how long a request waits beyond the operation's timeout
// before it gives up on a zpool process that does not end. The runner
// kills the process at the timeout, but a process stuck in the kernel
// (e.g. `zpool scrub` on a read-only pool waits for a txg sync that never
// comes) cannot be killed.
var actionGrace = 5 * time.Second

// maxActionBody limits the size of an action request.
const maxActionBody = 1 << 10

// maxErrorMessage bounds the zpool message passed to the client.
const maxErrorMessage = 300

// operation is one write action.
type operation struct {
	// audit is the action name in the audit log.
	audit string
	// auditFor, if set, derives the audit action name from the pool's
	// current state (e.g. resuming a paused scrub). audit is used while
	// the state is not read yet.
	auditFor func(p Pool) string
	confirm  string
	// args returns zpool's arguments for the pool.
	args func(pool string) []string
	// check returns "" if the action fits the pool's current state, or
	// the error code of the violated precondition.
	check   func(p Pool) string
	timeout time.Duration
	// readOnlyOK allows the action on a pool imported read-only.
	readOnlyOK bool
	// guarded: refused for protected pools, and for all pools while the
	// protected set is unknown (destructive actions).
	guarded bool
}

// operations is the complete list of write actions on whole pools. Together
// with vdevOperations, the import, the creation, datasetActions and
// snapshotActions nothing else is ever run.
var operations = map[string]operation{
	ActionScrubStart: {
		audit: "zfs.scrub.start", confirm: ConfirmSimple, timeout: ActionTimeout,
		auditFor: func(p Pool) string {
			if scrubActive(p.Scan) && p.Scan.Paused {
				return "zfs.scrub.resume"
			}
			return "zfs.scrub.start"
		},
		args:  func(pool string) []string { return []string{"scrub", pool} },
		check: checkScrubStart,
	},
	ActionScrubPause: {
		audit: "zfs.scrub.pause", confirm: ConfirmSimple, timeout: ActionTimeout,
		args:  func(pool string) []string { return []string{"scrub", "-p", pool} },
		check: checkScrubPause,
	},
	ActionScrubStop: {
		audit: "zfs.scrub.stop", confirm: ConfirmSimple, timeout: ActionTimeout,
		args:  func(pool string) []string { return []string{"scrub", "-s", pool} },
		check: checkScrubStop,
	},
	ActionClear: {
		audit: "zfs.clear", confirm: ConfirmSimple, timeout: ActionTimeout,
		args:  func(pool string) []string { return []string{"clear", pool} },
		check: func(Pool) string { return "" },
	},
	// No force option (-f): if zpool refuses because the pool is busy,
	// the user stops what uses it. Allowed during a scrub and on a
	// read-only pool.
	ActionExport: {
		audit: "zfs.pool.export", confirm: ConfirmTyped, timeout: ExportTimeout,
		args:       func(pool string) []string { return []string{"export", pool} },
		check:      func(Pool) string { return "" },
		readOnlyOK: true, guarded: true,
	},
}

// A scan in an unknown state does not block an action: zpool decides.
func scrubActive(s Scan) bool {
	return s.State == ScanStateScanning && (s.Function == ScanScrub || s.Function == ScanErrorScrub)
}

// checkScrubStart: a new scrub or resuming a paused one; not while a
// scrub runs or a resilver is in progress.
func checkScrubStart(p Pool) string {
	switch {
	case p.Scan.State == ScanStateScanning && p.Scan.Function == ScanResilver:
		return CodeResilverRunning
	case scrubActive(p.Scan) && !p.Scan.Paused:
		return CodeScrubRunning
	}
	return ""
}

// checkScrubPause: only while a scrub runs and is not paused.
func checkScrubPause(p Pool) string {
	switch {
	case p.Scan.State == ScanStateUnknown:
		return ""
	case p.Scan.State == ScanStateScanning && p.Scan.Function == ScanScrub:
		if p.Scan.Paused {
			return CodeScrubPaused
		}
		return ""
	}
	return CodeNoScrubRunning
}

// checkScrubStop: only while a scrub runs or is paused.
func checkScrubStop(p Pool) string {
	if p.Scan.State == ScanStateUnknown || p.Scan.State == ScanStateScanning && p.Scan.Function == ScanScrub {
		return ""
	}
	return CodeNoScrubRunning
}

// shellQuote quotes a word for display in the command preview. Pool names
// contain no quotes (ValidPoolName), so single quotes suffice.
func shellQuote(s string) string {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '_' || c == '-' || c == '.' || c == ':' || c == '/' || c == '=' || c == ',' || c == '@') {
			return "'" + s + "'"
		}
	}
	return s
}

// preview is the command line for display. It is never used to run the
// command.
func preview(path string, args []string) string {
	words := make([]string, 0, len(args)+1)
	words = append(words, path)
	for _, a := range args {
		words = append(words, shellQuote(a))
	}
	return strings.Join(words, " ")
}

// ActionInfo is the answer of GET /api/pools/{name}/actions/{action}.
type ActionInfo struct {
	Action  string `json:"action"`
	Pool    string `json:"pool"`
	Confirm string `json:"confirm"`
	// Command is the exact command line that would run, for display.
	Command string `json:"command"`
	// Allowed is false if a precondition fails; Reason is then its code
	// and Message may explain it (e.g. the protected mount targets).
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	// Shares on this pool that an export takes away.
	Shares []string `json:"shares,omitempty"`
}

// ActionResult is the answer of a successful POST.
type ActionResult struct {
	Action  string `json:"action"`
	Pool    string `json:"pool"`
	Command string `json:"command"`
	Result  string `json:"result"`
}

// ActionErrorBody is the body of a failed action. Message is zpool's
// short English message, if any.
type ActionErrorBody struct {
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
}

type actionRequest struct {
	Confirm     bool   `json:"confirm"`
	ConfirmName string `json:"confirm_name"`
}

// actionError is a refused or failed action: HTTP status, error code and
// an optional message from zpool. refused marks a rejection by a check
// (request, confirmation, lock, precondition, or zpool refusing for a known
// state reason): audit result "refused", no application log entry. Other
// errors are unexpected failures: audit result "error" and a WARN in the
// application log.
type actionError struct {
	status  int
	code    string
	message string
	refused bool
}

func (e *actionError) Error() string {
	if e.message == "" {
		return e.code
	}
	return e.code + ": " + e.message
}

func reject(status int, code string) *actionError {
	return &actionError{status: status, code: code, refused: true}
}

// Actions serves the pool write actions.
type Actions struct {
	svc   *Service
	audit *audit.Logger
	log   *slog.Logger
	// identify returns the user and source IP of a request.
	identify func(*http.Request) (user, ip string)

	mu   sync.Mutex
	busy map[string]bool // pools with a running action

	imp importer

	// shares lists the network shares; see SetShares.
	shares func() ([]Share, error)

	// disks lists the disks of the system for the device actions (the
	// drives module); see SetDisks.
	disks DiskLister
	// eval resolves device links (filepath.EvalSymlinks).
	eval func(string) (string, error)

	// For creating a pool: the directory with the compatibility files, the
	// check of a mountpoint against the file system, and what makes the
	// live data show the new pool at once (see SetRefresh).
	compatDir  string
	mountState func(string) string
	refresh    func()
}

// SetRefresh sets what is called after a pool was created.
func (a *Actions) SetRefresh(f func()) { a.refresh = f }

// NewActions returns the write actions on the pools of svc. auditLog
// records every attempt; log is the application log; importSearchPaths are
// the directories the import scan searches (validated by the config).
func NewActions(svc *Service, auditLog *audit.Logger, log *slog.Logger, importSearchPaths []string) *Actions {
	return &Actions{
		imp:   importer{paths: append([]string(nil), importSearchPaths...)},
		svc:   svc,
		audit: auditLog,
		log:   log,
		identify: func(r *http.Request) (string, string) {
			sess, _ := auth.SessionFrom(r.Context())
			return sess.Username, auth.PeerIP(r)
		},
		busy: map[string]bool{},
		eval: filepath.EvalSymlinks,

		compatDir:  CompatibilityDir,
		mountState: func(p string) string { return mountpointState(p, mountAllowed) },
		refresh:    func() {},
	}
}

// Routes registers GET (preview) and POST (run) for
// /api/pools/{name}/actions/{action} and the import endpoints. The mux
// must sit behind the session middleware, which also checks the CSRF
// token.
func (a *Actions) Routes(mux *http.ServeMux) {
	a.importRoutes(mux)
	a.vdevRoutes(mux)
	a.createRoutes(mux)
	a.datasetRoutes(mux)
	a.snapshotRoutes(mux)
	mux.HandleFunc("/api/pools/{name}/actions/{action}", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			a.HandlePreview(w, r)
		case http.MethodPost:
			a.HandleRun(w, r)
		default:
			w.Header().Set("Allow", "GET, HEAD, POST")
			httpjson.Error(w, http.StatusMethodNotAllowed, httpjson.CodeMethodNotAllowed)
		}
	})
}

// target validates the action and pool name of a request.
func target(w http.ResponseWriter, r *http.Request) (operation, string, bool) {
	op, ok := operations[r.PathValue("action")]
	if !ok {
		httpjson.Error(w, http.StatusNotFound, CodeUnknownAction)
		return operation{}, "", false
	}
	name := r.PathValue("name")
	if !ValidPoolName(name) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidPoolName)
		return operation{}, "", false
	}
	return op, name, true
}

// checkPool returns the code of a precondition that holds for every
// action, or "". Write actions on a read-only pool are refused: zpool
// would wait in the kernel for a txg sync that never happens.
func checkPool(op operation, p Pool) string {
	if p.ReadOnly && !op.readOnlyOK {
		return CodePoolReadOnly
	}
	return op.check(p)
}

// checkGuard refuses a guarded action on a protected pool, and on every
// pool while the protected set is unknown. The error is a refusal; for a
// real attempt (logUnknown) the application log gets a WARN when the set
// is unknown, the preview logs nothing.
func (a *Actions) checkGuard(ctx context.Context, guarded bool, name string, logUnknown bool) *actionError {
	if !guarded {
		return nil
	}
	prot, err := a.svc.Protection(ctx)
	if err != nil {
		if logUnknown {
			a.log.Warn("protected pools unknown; refusing destructive pool actions for all pools", "error", err)
		}
		return &actionError{status: http.StatusConflict, code: CodeProtectionUnknown, refused: true,
			message: shortMessage(err.Error())}
	}
	if t := prot.Targets(name); len(t) > 0 {
		return &actionError{status: http.StatusConflict, code: CodeProtected, refused: true,
			message: "holds " + strings.Join(t, ", ")}
	}
	return nil
}

// HandlePreview serves GET /api/pools/{name}/actions/{action}: the
// confirmation level, the command line and whether the preconditions hold
// now. It changes nothing.
func (a *Actions) HandlePreview(w http.ResponseWriter, r *http.Request) {
	op, name, ok := target(w, r)
	if !ok {
		return
	}
	p, err := a.currentPool(r.Context(), name)
	if err != nil {
		writeActionError(w, err)
		return
	}
	info := ActionInfo{
		Action: r.PathValue("action"), Pool: name, Confirm: op.confirm,
		Command: preview(a.svc.zpoolPath, op.args(name)),
	}
	info.Reason = checkPool(op, p)
	if info.Reason == "" {
		if ae := a.checkGuard(r.Context(), op.guarded, name, false); ae != nil {
			info.Reason, info.Message = ae.code, ae.message
		}
	}
	info.Allowed = info.Reason == ""
	if info.Action == ActionExport {
		info.Shares = a.sharesOfPool(name)
	}
	httpjson.Write(w, http.StatusOK, info)
}

// HandleRun serves POST /api/pools/{name}/actions/{action}. Every attempt
// with a valid action and pool name is recorded in the audit log.
func (a *Actions) HandleRun(w http.ResponseWriter, r *http.Request) {
	op, name, ok := target(w, r)
	if !ok {
		return
	}
	id := r.PathValue("action")
	user, ip := a.identify(r)
	command := preview(a.svc.zpoolPath, op.args(name))

	action, err := a.run(r, op, name)
	var ae *actionError
	refused := errors.As(err, &ae) && ae.refused
	a.audit.Record(audit.Entry{User: user, SourceIP: ip, Action: action, Target: name, Err: err, Refused: refused})
	if err != nil {
		writeActionError(w, err)
		return
	}
	httpjson.Write(w, http.StatusOK, ActionResult{Action: id, Pool: name, Command: command, Result: audit.ResultSuccess})
}

// run checks the request and runs the operation. It returns the audit
// action name (derived from the current state where the operation says so).
func (a *Actions) run(r *http.Request, op operation, name string) (string, error) {
	action := op.audit
	var req actionRequest
	if err := decodeAction(r, &req); err != nil {
		return action, err
	}
	if err := checkConfirmation(op.confirm, req, name); err != nil {
		return action, err
	}

	if !a.lock(name) {
		return action, reject(http.StatusConflict, CodeActionInProgress)
	}
	unlock := func() { a.unlock(name) }

	// The client may go away; the command still runs to its end (bounded
	// by the timeout) so that the audit entry tells what happened.
	base := context.WithoutCancel(r.Context())
	readCtx, cancelRead := context.WithTimeout(base, DefaultTimeout)
	defer cancelRead()
	p, err := a.currentPool(readCtx, name)
	if err != nil {
		unlock()
		return action, err
	}
	if op.auditFor != nil {
		action = op.auditFor(p)
	}
	if code := checkPool(op, p); code != "" {
		unlock()
		return action, reject(http.StatusConflict, code)
	}
	if ae := a.checkGuard(readCtx, op.guarded, name, true); ae != nil {
		unlock()
		return action, ae
	}
	cancelRead()
	_, err = a.execute(base, action, name, op.args(name), op.timeout, asActionError, unlock)
	return action, err
}

// decodeAction checks the content type and decodes the JSON body into v.
func decodeAction(r *http.Request, v any) error { return decodeBody(r, v, maxActionBody) }

func decodeBody(r *http.Request, v any, limit int64) error {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return reject(http.StatusUnsupportedMediaType, httpjson.CodeBadRequest)
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return reject(http.StatusBadRequest, httpjson.CodeBadRequest)
	}
	return nil
}

// execute runs zpool with args, bounded by timeout. unlock releases the
// locks of the action; it runs when zpool has ended. A zpool process that
// does not end (stuck in the kernel) gets 504 after timeout plus
// actionGrace, and the locks stay until it ends, so that no second action
// is started meanwhile. mapErr turns a zpool error into an actionError; its
// text is what gets logged. The result is zpool's standard output.
func (a *Actions) execute(base context.Context, action, target string, args []string, timeout time.Duration,
	mapErr func(error) *actionError, unlock func()) ([]byte, error) {
	return a.executeProgram(base, a.svc.zpoolPath, action, slog.String("pool", target), args, timeout, mapErr, unlock)
}

// executeProgram is execute for zpool or zfs; target names the object in the
// application log.
func (a *Actions) executeProgram(base context.Context, program, action string, target slog.Attr, args []string, timeout time.Duration,
	mapErr func(error) *actionError, unlock func()) ([]byte, error) {
	name := filepath.Base(program)
	ctx, cancel := context.WithTimeout(base, timeout)
	done := make(chan error, 1)
	var out []byte // written before done is signaled
	go func() {
		defer cancel()
		var err error
		out, err = a.svc.runner.Run(ctx, program, args...)
		if err != nil && ctx.Err() != nil {
			err = &actionError{status: http.StatusGatewayTimeout, code: CodeActionTimeout,
				message: fmt.Sprintf("%s did not finish within %s", name, timeout)}
		}
		done <- err
	}()

	timer := time.NewTimer(timeout + actionGrace)
	defer timer.Stop()
	select {
	case err := <-done:
		defer unlock()
		if err != nil {
			ae := mapErr(err)
			if !ae.refused {
				a.log.Warn("pool action failed", "action", action, target, "error", ae.Error())
			}
			return nil, ae
		}
		return out, nil
	case <-timer.C:
		a.log.Warn("pool action did not end in time; the pool stays locked until the command ends",
			"action", action, target, "timeout", timeout.String())
		go func() {
			err := <-done
			if err != nil {
				a.log.Warn("pool action ended after its timeout", "action", action, target, "error", mapErr(err).Error())
			} else {
				a.log.Info("pool action ended after its timeout", "action", action, target, "result", audit.ResultSuccess)
			}
			unlock()
		}()
		return nil, &actionError{status: http.StatusGatewayTimeout, code: CodeActionTimeout,
			message: fmt.Sprintf("%s did not end within %s and may still be running", name, timeout)}
	}
}

// asActionError maps a runner error (or an actionError) to an actionError.
func asActionError(err error) *actionError {
	var ae *actionError
	if errors.As(err, &ae) {
		return ae
	}
	return mapZpoolError(err)
}

// checkConfirmation checks the confirmation for the level.
func checkConfirmation(level string, req actionRequest, name string) error {
	if !req.Confirm {
		return reject(http.StatusBadRequest, CodeConfirmationRequired)
	}
	if level == ConfirmTyped {
		if req.ConfirmName == "" {
			return reject(http.StatusBadRequest, CodeConfirmationRequired)
		}
		if req.ConfirmName != name {
			return reject(http.StatusBadRequest, CodeConfirmationMismatch)
		}
	}
	return nil
}

func (a *Actions) lock(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy[name] {
		return false
	}
	a.busy[name] = true
	return true
}

func (a *Actions) unlock(name string) {
	a.mu.Lock()
	delete(a.busy, name)
	a.mu.Unlock()
}

// currentPool reads the pool state now. A stale result is never used.
func (a *Actions) currentPool(ctx context.Context, name string) (Pool, error) {
	p, _, err := a.currentStatus(ctx, name)
	return p, err
}

// currentStatus is currentPool plus the status of all pools.
func (a *Actions) currentStatus(ctx context.Context, name string) (Pool, Status, error) {
	st, err := a.poolsNow(ctx)
	if err != nil {
		return Pool{}, st, err
	}
	for _, p := range st.Pools {
		if p.Name == name {
			return p, st, nil
		}
	}
	return Pool{}, st, reject(http.StatusNotFound, CodePoolNotFound)
}

// zpoolErrors maps messages of zpool (libzfs, C locale) to error codes.
var zpoolErrors = []struct {
	match  string
	status int
	code   string
}{
	{"currently scrubbing", http.StatusConflict, CodeScrubRunning},
	{"currently resilvering", http.StatusConflict, CodeResilverRunning},
	{"there is no active scrub", http.StatusConflict, CodeNoScrubRunning},
	{"scrub is paused", http.StatusConflict, CodeScrubPaused},
	{"scrub already paused", http.StatusConflict, CodeScrubPaused},
	{"no such pool available", http.StatusNotFound, CodeImportNotFound},
	{"no such pool", http.StatusNotFound, CodePoolNotFound},
	{"currently suspended", http.StatusConflict, CodePoolSuspended},
	{"is busy", http.StatusConflict, CodePoolBusy},
	{"a pool with that name already exists", http.StatusConflict, CodePoolNameConflict},
	{"in use from another system", http.StatusConflict, CodeForceRequired},
}

// mapZpoolError turns a failed zpool call into an action error with a
// short message (the first line of zpool's error output).
func mapZpoolError(err error) *actionError {
	var ce *CommandError
	if !errors.As(err, &ce) {
		return &actionError{status: http.StatusInternalServerError, code: CodeActionFailed, message: shortMessage(err.Error())}
	}
	msg := shortMessage(ce.Stderr)
	if msg == "" {
		msg = shortMessage(fmt.Sprint(ce.Err))
	}
	lower := strings.ToLower(ce.Stderr)
	for _, m := range zpoolErrors {
		if strings.Contains(lower, m.match) {
			// zpool refused for a known reason of the pool state.
			return &actionError{status: m.status, code: m.code, message: msg, refused: true}
		}
	}
	return &actionError{status: http.StatusInternalServerError, code: CodeActionFailed, message: msg}
}

// shortMessage returns the first non-empty line, cleaned and shortened.
func shortMessage(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if len(line) > maxErrorMessage {
				line = strings.ToValidUTF8(line[:maxErrorMessage], "") + "…"
			}
			return cleanText(line)
		}
	}
	return ""
}

func writeActionError(w http.ResponseWriter, err error) {
	var ae *actionError
	if !errors.As(err, &ae) {
		httpjson.Error(w, http.StatusInternalServerError, CodeActionFailed)
		return
	}
	httpjson.Write(w, ae.status, ActionErrorBody{Error: ae.code, Message: ae.message})
}
