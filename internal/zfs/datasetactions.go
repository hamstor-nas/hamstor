// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

// Write actions on datasets:
//
//	POST /api/datasets/create   {"parent", "name", "properties"}
//	POST /api/datasets/set      {"dataset", "properties"}; the value "inherit" removes the local value
//	POST /api/datasets/destroy  {"dataset"}; typed confirmation
//
// With "dry_run" the answer is a preview. All checks run again under the lock
// of the pool, on datasets read just then. zfs never gets -r, -R or -f.

// DatasetTimeout bounds each zfs command: changing a mountpoint unmounts and
// mounts every file system below.
const DatasetTimeout = 60 * time.Second

var datasetTimeout = DatasetTimeout // shorter in tests

// maxDatasetBody limits the size of a request: two names and a mountpoint.
const maxDatasetBody = 4 << 10

// Audit actions.
const (
	AuditDatasetCreate  = "zfs.dataset.create"
	AuditDatasetSet     = "zfs.dataset.set"
	AuditDatasetInherit = "zfs.dataset.inherit"
	AuditDatasetDestroy = "zfs.dataset.destroy"
)

// Error codes of the dataset endpoints.
const (
	CodeInvalidDatasetName   = "invalid_dataset_name"
	CodeDatasetNotFound      = "dataset_not_found"
	CodeParentNotFound       = "parent_not_found"
	CodeDatasetExists        = "dataset_exists"
	CodeVolumeNotSupported   = "volume_not_supported"
	CodeInvalidProperty      = "invalid_property"
	CodeInvalidPropertyValue = "invalid_property_value"
	CodeNoChanges            = "no_changes"
	CodeQuotaBelowUsed       = "quota_below_used"
	CodeNoSpace              = "no_space"
	CodeKeyNotLoaded         = "key_not_loaded"
	CodeDatasetIsPoolRoot    = "dataset_is_pool_root"
	CodeDatasetHasChildren   = "dataset_has_children"
	CodeDatasetHasSnapshots  = "dataset_has_snapshots"
	CodeDatasetProtected     = "dataset_protected"
	CodeDatasetBusy          = "dataset_busy"
)

// Warnings of a preview.
const (
	WarnMountpointChange = "mountpoint_change"
	WarnMountpointNone   = "mountpoint_none"
	WarnCanmountOff      = "canmount_off"
	WarnCanmountNoauto   = "canmount_noauto"
	// WarnCanmountOn: zfs does not mount the file system by itself.
	WarnCanmountOn = "canmount_on"
	WarnReadOnly   = "readonly_on"
	// WarnQuotaBelowUsed blocks: ZFS refuses such a quota, and so does the
	// server (CodeQuotaBelowUsed). In the preview it is a warning, so that
	// the UI can show it next to the rest.
	WarnQuotaBelowUsed = "quota_below_used"
)

// confirmation is the part of a request that all actions on datasets and
// snapshots have.
type confirmation struct {
	DryRun      bool   `json:"dry_run"`
	Confirm     bool   `json:"confirm"`
	ConfirmName string `json:"confirm_name"`
}

type datasetRequest struct {
	// Parent and Name (one component) for a new dataset, Dataset otherwise.
	Parent  string `json:"parent"`
	Name    string `json:"name"`
	Dataset string `json:"dataset"`
	// Properties maps a property to its new value or "inherit".
	Properties map[string]string `json:"properties"`

	confirmation
}

// DatasetPreview is the answer to a dry run.
type DatasetPreview struct {
	Dataset string `json:"dataset"`
	Confirm string `json:"confirm"`
	// Commands are the exact command lines, for display.
	Commands []string `json:"commands"`
	Warnings []string `json:"warnings"`
	// Inheriting is the number of datasets below that change too.
	Inheriting int `json:"inheriting"`
}

// DatasetResult is the answer after success. Warning is zfs's message, if it
// printed one.
type DatasetResult struct {
	Dataset  string   `json:"dataset"`
	Commands []string `json:"commands"`
	Result   string   `json:"result"`
	Warning  string   `json:"warning,omitempty"`
}

// DatasetErrorBody is the body of a refused or failed action.
type DatasetErrorBody struct {
	ActionErrorBody
	// Property is the one the error is about, if it is about one.
	Property string `json:"property,omitempty"`
	// Applied are the properties that were changed before the error.
	Applied []string `json:"applied,omitempty"`
}

// datasetAction is an action on a dataset or a snapshot.
type datasetAction struct {
	audit   string
	confirm string
	// plan checks the request against the datasets now and fills in the
	// commands.
	plan func(a *Actions, ctx context.Context, p *datasetPlan, set *datasetSet) error

	// timeout bounds each command, mapErr turns its error into ours.
	timeout *time.Duration
	mapErr  func(error) *actionError
	// perChange: each command belongs to one of the changes.
	perChange bool
	// verify: zfs can fail although it did the work; see tookEffect.
	verify bool
}

var datasetActions = map[string]datasetAction{
	"create":  {AuditDatasetCreate, ConfirmSimple, (*Actions).planDatasetCreate, &datasetTimeout, mapZfsError, false, true},
	"set":     {AuditDatasetSet, ConfirmSimple, (*Actions).planDatasetSet, &datasetTimeout, mapZfsError, true, true},
	"destroy": {AuditDatasetDestroy, ConfirmTyped, (*Actions).planDatasetDestroy, &datasetTimeout, mapZfsError, false, false},
}

// datasetPlan is a request with what the checks found out.
type datasetPlan struct {
	// name is the full name of the dataset or snapshot.
	name    string
	changes []propChange
	// commands are zfs's arguments.
	commands   [][]string
	warnings   []string
	inheriting int
	// property is the one a check failed for, applied those already changed.
	property string
	applied  []string
	// snapshot is the existing one an action is about.
	snapshot *Snapshot
}

func (p *datasetPlan) pool() string {
	dataset, _, _ := strings.Cut(p.name, "@")
	pool, _, _ := strings.Cut(dataset, "/")
	return pool
}

func (a *Actions) previews(p *datasetPlan) []string {
	out := make([]string, 0, len(p.commands))
	for _, args := range p.commands {
		out = append(out, preview(a.svc.zfsPath, args))
	}
	return out
}

func (p *datasetPlan) warn(code string) { p.warnings = append(p.warnings, code) }

// datasetsNow reads the datasets for a decision; never a stale result.
func (a *Actions) datasetsNow(ctx context.Context) (*datasetSet, error) {
	set, err := a.svc.readDatasets(ctx)
	if err != nil {
		a.log.Warn("reading the ZFS datasets for an action failed", "error", err)
		return nil, &actionError{status: http.StatusInternalServerError, code: CodeCommandFailed}
	}
	return set, nil
}

// checkDataset checks the pool, reads the datasets and plans the action.
func (a *Actions) checkDataset(ctx context.Context, act datasetAction, p *datasetPlan) error {
	set, err := a.writableDatasets(ctx, p.pool())
	if err != nil {
		return err
	}
	return act.plan(a, ctx, p, set)
}

// writableDatasets checks that a pool can be written to and reads the datasets.
func (a *Actions) writableDatasets(ctx context.Context, name string) (*datasetSet, error) {
	pool, err := a.currentPool(ctx, name)
	if err != nil {
		return nil, err
	}
	switch {
	case pool.ReadOnly:
		return nil, reject(http.StatusConflict, CodePoolReadOnly)
	case pool.Health == HealthSuspended:
		return nil, reject(http.StatusConflict, CodePoolSuspended)
	}
	return a.datasetsNow(ctx)
}

// filesystem returns an existing file system of the list.
func filesystem(set *datasetSet, name, missing string) (*Dataset, error) {
	d := set.find(name)
	switch {
	case d == nil:
		return nil, reject(http.StatusNotFound, missing)
	case d.Type != TypeFilesystem:
		return nil, reject(http.StatusConflict, CodeVolumeNotSupported)
	}
	return d, nil
}

func (a *Actions) planDatasetCreate(_ context.Context, p *datasetPlan, set *datasetSet) error {
	parent, err := filesystem(set, parentDataset(p.name), CodeParentNotFound)
	if err != nil {
		return err
	}
	if set.find(p.name) != nil {
		return reject(http.StatusConflict, CodeDatasetExists)
	}
	if !parent.KeyLoaded {
		return reject(http.StatusConflict, CodeKeyNotLoaded)
	}
	mountpoint, canmount := inheritedMountpoint(parent.Mountpoint, p.name), "on"
	for _, c := range p.changes {
		switch {
		case c.name == "mountpoint" && c.value != ValueInherit:
			mountpoint = c.value
		case c.name == "canmount":
			canmount = c.value
		}
	}
	if canmount == "on" {
		if err := a.checkMountpoint(p, mountpoint); err != nil {
			return err
		}
	}
	p.commands = [][]string{createDatasetArgs(p.name, p.changes)}
	return nil
}

// checkMountpoint checks where a file system is about to be mounted, as for a
// new pool: not over parts of the system or over existing files.
func (a *Actions) checkMountpoint(p *datasetPlan, mountpoint string) error {
	if !strings.HasPrefix(mountpoint, "/") {
		return nil // "none" or "legacy": not mounted
	}
	code := CodeInvalidMountpoint
	if ValidMountpoint(mountpoint) {
		code = a.mountState(mountpoint)
	}
	if code == "" {
		return nil
	}
	p.property = "mountpoint"
	return &actionError{status: http.StatusConflict, code: code, message: mountpoint, refused: true}
}

func (a *Actions) planDatasetSet(ctx context.Context, p *datasetPlan, set *datasetSet) error {
	d, err := filesystem(set, p.name, CodeDatasetNotFound)
	if err != nil {
		return err
	}
	guarded := ""
	shared := "" // the property that would take the files away from a share
	mountpoint, canmount := d.Mountpoint, d.prop("canmount").Value
	for i := range p.changes {
		c := &p.changes[i]
		c.old = d.prop(c.name).Value
		switch c.name {
		case "mountpoint":
			guarded = c.name
			mountpoint = c.value
			if c.value == ValueInherit {
				// The root dataset of a pool has the default /<pool>.
				mountpoint = "/" + p.name
				if parent := set.find(parentDataset(p.name)); parent != nil {
					mountpoint = inheritedMountpoint(parent.Mountpoint, p.name)
				}
			}
			if mountpoint == d.Mountpoint {
				break
			}
			shared = c.name
			if mountpoint == "none" {
				p.warn(WarnMountpointNone)
			} else {
				p.warn(WarnMountpointChange)
			}
		case "canmount":
			guarded = c.name
			canmount = c.value
			if shared == "" && (c.value == "off" || c.value == "noauto") && c.old == "on" {
				shared = c.name
			}
			switch c.value {
			case "off":
				p.warn(WarnCanmountOff)
			case "noauto":
				p.warn(WarnCanmountNoauto)
			}
		case "readonly":
			guarded = c.name
			if c.value == "on" {
				p.warn(WarnReadOnly)
			}
		case "quota", "refquota":
			used := d.Used
			if c.name == "refquota" {
				used = d.Referenced
			}
			if n := sizeValue(c.value); n > 0 && used != nil && n < *used {
				p.property = c.name
				p.warn(WarnQuotaBelowUsed)
			}
		}
	}
	if guarded != "" {
		// Also for datasets below: they can inherit the change.
		if err := a.checkDatasetGuard(ctx, p.name, true); err != nil {
			p.property = guarded
			return err
		}
	}
	if shared != "" {
		// canmount is never inherited.
		if err := a.checkShared(set, p.name, shared == "mountpoint"); err != nil {
			p.property = shared
			return err
		}
	}
	// Only a mountpoint that replaces "none" or "legacy" mounts it.
	if canmount == "on" && d.prop("canmount").Value != "on" && !d.Mounted && strings.HasPrefix(d.Mountpoint, "/") && strings.HasPrefix(mountpoint, "/") {
		p.warn(WarnCanmountOn)
	}
	if moved := mountpoint != d.Mountpoint; canmount == "on" && (moved || !d.Mounted && d.prop("canmount").Value != "on") {
		err := a.checkMountpoint(p, mountpoint)
		var ae *actionError
		// The place of an existing mountpoint is not for us to judge, only
		// whether files are in the way.
		if errors.As(err, &ae) && (moved || ae.code != CodeInvalidMountpoint) {
			return err
		}
	}
	p.inheriting = set.inheritors(p.name, p.changes)
	orderChanges(p.changes)
	for _, c := range p.changes {
		p.commands = append(p.commands, changeArgs(p.name, c))
	}
	return nil
}

func (a *Actions) planDatasetDestroy(ctx context.Context, p *datasetPlan, set *datasetSet) error {
	if _, err := filesystem(set, p.name, CodeDatasetNotFound); err != nil {
		return err
	}
	if parentDataset(p.name) == "" {
		return reject(http.StatusConflict, CodeDatasetIsPoolRoot)
	}
	if err := a.checkDatasetGuard(ctx, p.name, false); err != nil {
		return err
	}
	if err := a.checkShared(set, p.name, false); err != nil {
		return err
	}
	if below := set.below(p.name); len(below) > 0 {
		return &actionError{status: http.StatusConflict, code: CodeDatasetHasChildren, message: someNames(below), refused: true}
	}
	if err := a.snapshotsKnown(set); err != nil {
		return err
	}
	if snaps := set.snapshots[p.name]; len(snaps) > 0 {
		return &actionError{status: http.StatusConflict, code: CodeDatasetHasSnapshots, message: someNames(snapshotNames(snaps)), refused: true}
	}
	p.commands = [][]string{{"destroy", p.name}}
	return nil
}

// snapshotsKnown refuses an action if the snapshots could not be read.
func (a *Actions) snapshotsKnown(set *datasetSet) error {
	if set.snapshotErr == nil {
		return nil
	}
	a.log.Warn("reading the ZFS snapshots for an action failed", "error", set.snapshotErr)
	return &actionError{status: http.StatusInternalServerError, code: CodeCommandFailed}
}

// someNames lists at most five names and how many there are.
func someNames(names []string) string {
	const most = 5
	if len(names) <= most {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s, … (%d)", strings.Join(names[:most], ", "), len(names))
}

// checkDatasetGuard refuses an action on a dataset that holds a part of the
// running system (ProtectedTargets), or if that cannot be determined. With
// below, also if a dataset below it does.
func (a *Actions) checkDatasetGuard(ctx context.Context, name string, below bool) error {
	prot, err := a.svc.Protection(ctx)
	if err != nil {
		a.log.Warn("protected datasets unknown; refusing the action", "error", err)
		return &actionError{status: http.StatusConflict, code: CodeProtectionUnknown, refused: true, message: shortMessage(err.Error())}
	}
	for ds, targets := range prot.Datasets {
		if ds == name || below && strings.HasPrefix(ds, name+"/") {
			return &actionError{status: http.StatusConflict, code: CodeDatasetProtected, refused: true,
				message: ds + ": " + strings.Join(targets, ", ")}
		}
	}
	return nil
}

func (a *Actions) datasetRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/datasets/{action}", a.HandleDatasetAction)
}

// HandleDatasetAction serves the three endpoints. A request that is not valid
// JSON or has no valid name is not audited (there is no target), nor is a dry
// run.
func (a *Actions) HandleDatasetAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("action")
	act, ok := datasetActions[id]
	if !ok {
		httpjson.Error(w, http.StatusNotFound, CodeUnknownAction)
		return
	}
	var req datasetRequest
	if err := decodeBody(r, &req, maxDatasetBody); err != nil {
		writeActionError(w, err)
		return
	}
	p := &datasetPlan{name: req.Dataset, warnings: []string{}}
	if id == "create" {
		p.name = req.Parent + "/" + req.Name
		if !ValidDatasetComponent(req.Name) || req.Dataset != "" {
			p.name = ""
		}
	}
	if !ValidDatasetName(p.name) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidDatasetName)
		return
	}

	a.serveDataset(w, r, act, p, req.confirmation, func() error { return checkDatasetRequest(id, req, p) },
		func() any {
			return DatasetPreview{Dataset: p.name, Confirm: act.confirm, Commands: a.previews(p), Warnings: p.warnings, Inheriting: p.inheriting}
		}, func(warning string) any {
			return DatasetResult{Dataset: p.name, Commands: a.previews(p), Result: audit.ResultSuccess, Warning: warning}
		})
}

// serveDataset runs an action, or only checks it for a preview, and answers
// the request. check checks what does not depend on the system.
func (a *Actions) serveDataset(w http.ResponseWriter, r *http.Request, act datasetAction, p *datasetPlan, conf confirmation,
	check func() error, preview func() any, result func(warning string) any) {
	if conf.DryRun {
		err := check()
		if err == nil {
			err = a.checkDataset(r.Context(), act, p)
		}
		if err != nil {
			writeDatasetError(w, err, p)
			return
		}
		httpjson.Write(w, http.StatusOK, preview())
		return
	}

	user, ip := a.identify(r)
	record := func(action string, changes []propChange, warning string, err error) {
		var ae *actionError
		details := changeDetails(action, changes)
		if warning != "" {
			details = append(details, slog.String("warning", warning))
		}
		a.audit.Record(audit.Entry{User: user, SourceIP: ip, Action: action, Target: p.name, Details: details,
			Err: err, Refused: errors.As(err, &ae) && ae.refused})
	}
	warning, err := a.runDataset(r, act, p, conf, check, record)
	if err != nil {
		writeDatasetError(w, err, p)
		return
	}
	httpjson.Write(w, http.StatusOK, result(warning))
}

// checkDatasetRequest checks what does not depend on the system.
func checkDatasetRequest(id string, req datasetRequest, p *datasetPlan) error {
	if id == "destroy" {
		if len(req.Properties) > 0 {
			return reject(http.StatusBadRequest, httpjson.CodeBadRequest)
		}
		return nil
	}
	var code string
	p.changes, code, p.property = checkChanges(req.Properties)
	if code == "" && id == "set" && len(p.changes) == 0 {
		code = CodeNoChanges
	}
	if code != "" {
		return reject(http.StatusBadRequest, code)
	}
	return nil
}

// changeDetails are the audit fields: the new values and, if known, the old
// ones. Only values that passed their check get here.
func changeDetails(action string, changes []propChange) []slog.Attr {
	var d []slog.Attr
	for _, c := range changes {
		d = append(d, slog.String(c.name, c.value))
		if c.old != "" && action != AuditDatasetCreate {
			d = append(d, slog.String("old_"+c.name, c.old))
		}
	}
	return d
}

// runDataset checks the request and runs the commands. Every command gets one
// audit entry; a request that is refused before the first one gets one, too.
func (a *Actions) runDataset(r *http.Request, act datasetAction, p *datasetPlan, conf confirmation, check func() error,
	record func(string, []propChange, string, error)) (string, error) {
	refuse := func(err error) (string, error) {
		action := act.audit
		if act.perChange && len(p.changes) > 0 && allInherit(p.changes) {
			action = AuditDatasetInherit
		}
		record(action, p.changes, "", err)
		return "", err
	}
	if err := check(); err != nil {
		return refuse(err)
	}
	if err := checkConfirmation(act.confirm, actionRequest{Confirm: conf.Confirm, ConfirmName: conf.ConfirmName}, p.name); err != nil {
		return refuse(err)
	}
	pool := p.pool()
	if !a.lock(pool) {
		return refuse(reject(http.StatusConflict, CodeActionInProgress))
	}
	lock := &handover{unlock: func() { a.unlock(pool) }}
	defer lock.release()

	// The client may go away; the commands still run to their end.
	base := context.WithoutCancel(r.Context())
	ctx, cancel := context.WithTimeout(base, 2*DefaultTimeout)
	defer cancel()
	if err := a.checkDataset(ctx, act, p); err != nil {
		return refuse(err)
	}
	for _, w := range p.warnings {
		if w == WarnQuotaBelowUsed {
			return refuse(reject(http.StatusConflict, CodeQuotaBelowUsed))
		}
	}
	p.property = ""

	defer a.refresh()
	var warnings []string
	for i, args := range p.commands {
		action, changes := act.audit, p.changes
		if act.perChange {
			changes = p.changes[i : i+1]
			if allInherit(changes) {
				action = AuditDatasetInherit
			}
		}
		runCtx, stderr := sysexec.CaptureStderr(base)
		lock.running()
		_, err := a.executeProgram(runCtx, a.svc.zfsPath, action, slog.String("dataset", p.name), args, *act.timeout, act.mapErr, lock.ended)
		warning := ""
		if err == nil {
			warning = cleanMessage(stderr())
		} else if act.verify && a.tookEffect(base, err, p, changes) {
			// zfs also fails if the file system could not be mounted.
			var ae *actionError
			errors.As(err, &ae)
			warning, err = ae.message, nil
		}
		record(action, changes, warning, err)
		if err != nil {
			if act.perChange {
				p.property = changes[0].name
			}
			return "", err
		}
		if warning != "" {
			warnings = append(warnings, warning)
		}
		if act.perChange {
			p.applied = append(p.applied, changes[0].name)
		}
	}
	return strings.Join(warnings, "\n"), nil
}

func allInherit(changes []propChange) bool {
	for _, c := range changes {
		if c.value != ValueInherit {
			return false
		}
	}
	return true
}

// tookEffect reports whether a failed zfs command did its work nevertheless:
// the new dataset exists, or the property has its new value. Only for errors
// that are not known refusals; false if it cannot be read.
func (a *Actions) tookEffect(base context.Context, err error, p *datasetPlan, changes []propChange) bool {
	var ae *actionError
	if !errors.As(err, &ae) || ae.code != CodeActionFailed && ae.code != CodeDatasetBusy {
		return false
	}
	ctx, cancel := context.WithTimeout(base, 2*DefaultTimeout)
	defer cancel()
	set, rerr := a.svc.readDatasets(ctx)
	if rerr != nil {
		return false
	}
	d := set.find(p.name)
	if d == nil || p.commands[0][0] == "create" {
		return d != nil
	}
	now := d.prop(changes[0].name)
	if changes[0].value == ValueInherit {
		return now.Source != SourceLocal
	}
	return now.Source == SourceLocal && now.Value == changes[0].value
}

// handover holds the lock of a pool for several commands in a row. If one of
// them is given up, it releases the lock only when that command ends.
type handover struct {
	mu     sync.Mutex
	busy   bool // a command runs
	left   bool // the request is over
	unlock func()
}

func (h *handover) running() {
	h.mu.Lock()
	h.busy = true
	h.mu.Unlock()
}

// stuck reports whether a command that was given up still runs.
func (h *handover) stuck() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.busy
}

// ended is called when a command has ended.
func (h *handover) ended() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.busy = false
	if h.left {
		h.unlock()
	}
}

// release ends the request.
func (h *handover) release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.left = true
	if !h.busy {
		h.unlock()
	}
}

func writeDatasetError(w http.ResponseWriter, err error, p *datasetPlan) {
	var ae *actionError
	if !errors.As(err, &ae) {
		writeActionError(w, err)
		return
	}
	httpjson.Write(w, ae.status, DatasetErrorBody{ActionErrorBody: ActionErrorBody{Error: ae.code, Message: ae.message},
		Property: p.property, Applied: p.applied})
}

// zfsErrors maps messages of zfs (libzfs, C locale; all but "suspended" seen
// with OpenZFS 2.3.9) to error codes.
var zfsErrors = []errorMatch{
	{"dataset already exists", http.StatusConflict, CodeDatasetExists},
	{"dataset does not exist", http.StatusNotFound, CodeDatasetNotFound},
	{"parent does not exist", http.StatusNotFound, CodeParentNotFound},
	{"filesystem has children", http.StatusConflict, CodeDatasetHasChildren},
	{"size is less than current used or reserved space", http.StatusConflict, CodeQuotaBelowUsed},
	{"size is greater than available space", http.StatusConflict, CodeNoSpace},
	{"out of space", http.StatusConflict, CodeNoSpace},
	{"is busy", http.StatusConflict, CodeDatasetBusy},
	{"currently suspended", http.StatusConflict, CodePoolSuspended},
	{"pool is read-only", http.StatusConflict, CodePoolReadOnly},
	{"parent is not a filesystem", http.StatusConflict, CodeVolumeNotSupported},
	{"key is not loaded", http.StatusConflict, CodeKeyNotLoaded},
}

// mapZfsError turns a failed zfs call into an action error with a short
// message (the first line of zfs's error output).
func mapZfsError(err error) *actionError {
	var ae *actionError
	if errors.As(err, &ae) {
		return ae
	}
	var ce *CommandError
	if !errors.As(err, &ce) {
		return &actionError{status: http.StatusInternalServerError, code: CodeActionFailed, message: shortMessage(err.Error())}
	}
	msg := commandReason(err)
	if ae := matchError(ce, zfsErrors, msg); ae != nil {
		return ae
	}
	return &actionError{status: http.StatusInternalServerError, code: CodeActionFailed, message: msg}
}

// matchError returns the refusal for the first entry that fits, or nil.
func matchError(ce *CommandError, errors []errorMatch, msg string) *actionError {
	lower := strings.ToLower(ce.Stderr)
	for _, m := range errors {
		if strings.Contains(lower, m.match) {
			return &actionError{status: m.status, code: m.code, message: msg, refused: true}
		}
	}
	return nil
}
