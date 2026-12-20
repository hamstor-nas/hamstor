// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/driveid"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
)

// Device actions: offline, online and replace of a device (leaf vdev) of a
// pool. The device is addressed by its vdev GUID, which must be in a fresh
// `zpool status`. The new device of a replace is chosen from the list of
// the drives module by an opaque ID; the path for the command comes from
// that list, read again right before the command. No text from the client
// reaches a command.
//
// Logs: audit and application log carry vdev GUIDs and kernel device names
// only, never by-id paths or serial numbers. zpool's messages are cleaned
// accordingly (scrubDevices).

// Device action IDs.
const (
	ActionOffline = "offline"
	ActionOnline  = "online"
	ActionReplace = "replace"
)

// ReplaceTimeout bounds `zpool replace`, which partitions the new disk and
// waits for udev; the resilver itself runs in the background.
const ReplaceTimeout = 60 * time.Second

// Error codes of the device actions.
const (
	CodeVdevNotFound       = "vdev_not_found"
	CodeVdevNotDevice      = "vdev_not_a_device"
	CodeVdevSpare          = "vdev_is_spare"
	CodeVdevOffline        = "vdev_already_offline"
	CodeVdevOnline         = "vdev_already_online"
	CodeVdevReplacing      = "vdev_replacing"
	CodeNoReplicas         = "no_valid_replicas"
	CodeDeviceRequired     = "device_required"
	CodeDeviceNotFound     = "device_not_found"
	CodeDeviceNotEligible  = "device_not_eligible"
	CodeDeviceTooSmall     = "device_too_small"
	CodeDeviceInUse        = "device_in_use"
	CodeDeviceNotClean     = "device_not_clean"
	CodeDevicesUnavailable = "device_list_failed"
)

// Disk is a whole disk of the system, as the drives module reports it.
type Disk struct {
	// Name is the kernel name (sda, nvme0n1).
	Name   string
	Model  string
	Serial string
	Size   uint64
	// Type is "hdd", "ssd", "nvme" or "unknown"; "ssd" and "nvme" only if
	// that is certain (pool creation sets autotrim by it).
	Type string
	USB  bool
	// LogicalSector is the logical sector size in bytes, 0 if unknown.
	LogicalSector uint64
	// Members are the (resolved) paths of the disk and everything on it.
	Members []string
	// ID is an opaque, stable ID derived from ByID ("" without one).
	ID string
	// ByID is the stable /dev/disk/by-id path of the whole disk.
	ByID string
	// Reason is "" if the disk can be used as a new device, otherwise the
	// code why not; Detail may add to it (e.g. the filesystem type).
	Reason string
	Detail string
	// Wipeable: the reason is old data only, and the drive may be wiped.
	Wipeable bool
	// MissingBytes is how much the disk is too small (ReasonTooSmall).
	MissingBytes uint64
}

// ReasonTooSmall is the reason of a disk that is otherwise clean but
// smaller than the device to be replaced needs.
const ReasonTooSmall = "too_small"

// markTooSmall marks clean disks below the size zpool requires for
// replacing old. That size (rep_dev_size) is never larger than the old
// device, so an equal or larger disk is never blocked; whether a disk that
// passes really fits (after partitioning) is up to zpool.
func markTooSmall(disks []Disk, old Vdev) []Disk {
	out := append([]Disk(nil), disks...)
	for i := range out {
		d := &out[i]
		if d.Reason == "" && old.MinReplaceSize != nil && d.Size < *old.MinReplaceSize {
			d.Reason, d.MissingBytes = ReasonTooSmall, *old.MinReplaceSize-d.Size
		}
	}
	return out
}

// DiskLister reads the disks now. st is the fresh state of all pools.
type DiskLister func(ctx context.Context, st Status) ([]Disk, error)

// SetDisks sets the source of disks for creating a pool and replacing a
// device. Without one, both are refused.
func (a *Actions) SetDisks(l DiskLister) { a.disks = l }

// vdevOperation is one device action.
type vdevOperation struct {
	audit   string
	confirm string
	timeout time.Duration
	// guarded: refused on protected pools (see protect.go).
	guarded bool
	check   func(t vdevTarget) string
}

// vdevOperations is the complete list of device actions. The arguments are
// built in vdevArgs.
var vdevOperations = map[string]vdevOperation{
	ActionOffline: {audit: "zfs.vdev.offline", confirm: ConfirmSimple, timeout: ActionTimeout,
		check: func(t vdevTarget) string {
			if t.vdev.State == HealthOffline {
				return CodeVdevOffline
			}
			return ""
		}},
	ActionOnline: {audit: "zfs.vdev.online", confirm: ConfirmSimple, timeout: ActionTimeout,
		check: func(t vdevTarget) string {
			if t.vdev.State == HealthOnline {
				return CodeVdevOnline
			}
			return ""
		}},
	// Guarded: a new disk in a pool the system boots from would get no
	// boot partitions and no boot loader.
	ActionReplace: {audit: "zfs.vdev.replace", confirm: ConfirmTyped, timeout: ReplaceTimeout, guarded: true,
		check: func(t vdevTarget) string {
			if t.parent == "replacing" {
				return CodeVdevReplacing
			}
			return ""
		}},
}

// vdevArgs returns zpool's arguments. newPath is only used for replace.
func vdevArgs(action, pool, guid string, temporary bool, newPath string) []string {
	switch action {
	case ActionOffline:
		if temporary {
			return []string{"offline", "-t", pool, guid}
		}
		return []string{"offline", pool, guid}
	case ActionOnline:
		return []string{"online", pool, guid}
	default:
		return []string{"replace", pool, guid, newPath}
	}
}

// vdevTarget is a vdev found in a pool.
type vdevTarget struct {
	vdev   Vdev
	class  string
	parent string // type of the parent vdev, "" at the top level
}

// findVdev looks a GUID up in the vdev tree. A spare in use is listed twice
// (in its data vdev and as a spare); the data vdev comes first.
func findVdev(p Pool, guid string) (vdevTarget, bool) {
	var walk func(list []Vdev, class, parent string) (vdevTarget, bool)
	walk = func(list []Vdev, class, parent string) (vdevTarget, bool) {
		for _, v := range list {
			if v.GUID == guid {
				return vdevTarget{vdev: v, class: class, parent: parent}, true
			}
			if t, ok := walk(v.Children, class, v.Type); ok {
				return t, true
			}
		}
		return vdevTarget{}, false
	}
	for _, g := range p.VdevGroups {
		if t, ok := walk(g.Vdevs, g.Class, ""); ok {
			return t, true
		}
	}
	return vdevTarget{}, false
}

// checkVdev returns the code of a violated precondition, or "".
func checkVdev(op vdevOperation, p Pool, t vdevTarget) string {
	switch {
	case p.ReadOnly:
		return CodePoolReadOnly
	case len(t.vdev.Children) > 0 || t.vdev.Type != "disk" && t.vdev.Type != "file":
		return CodeVdevNotDevice
	case t.class == ClassSpare:
		return CodeVdevSpare
	}
	return op.check(t)
}

// kernelDevice is the kernel name of a vdev's device for the logs: the
// resolved name (sdb1, dm-0), "file" for a file vdev, "unknown" for a
// missing device.
func (a *Actions) kernelDevice(v Vdev) string {
	if v.Type == "file" {
		return "file"
	}
	if strings.HasPrefix(v.Path, "/dev/") {
		if r, err := a.eval(v.Path); err == nil && kernelNamePattern.MatchString(path.Base(r)) {
			return path.Base(r)
		}
	}
	return "unknown"
}

var kernelNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// VdevActionInfo is the preview of a device action.
type VdevActionInfo struct {
	ActionInfo
	GUID      string `json:"guid"`
	Temporary bool   `json:"temporary"`
}

// VdevActionResult is the answer of a successful device action.
type VdevActionResult struct {
	ActionResult
	GUID string `json:"guid"`
	// Warning is zpool's message for a command that succeeded with a
	// warning (a device that was brought online but is still faulted).
	Warning string `json:"warning,omitempty"`
}

// OldDevice describes the device to be replaced. Model, serial and size
// are those of its disk, if the disk is present.
type OldDevice struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	State  string `json:"state"`
	Device string `json:"device"`
	Model  string `json:"model"`
	Serial string `json:"serial"`
	Size   uint64 `json:"size"`
}

// Candidate is a disk in the list of possible new devices.
type Candidate struct {
	ID       string `json:"id"`
	Device   string `json:"device"`
	Model    string `json:"model"`
	Serial   string `json:"serial"`
	Size     uint64 `json:"size"`
	Eligible bool   `json:"eligible"`
	Reason   string `json:"reason,omitempty"`
	Detail   string `json:"detail,omitempty"`
	// MissingBytes is set with the reason too_small.
	MissingBytes uint64 `json:"missing_bytes,omitempty"`
}

// CandidateList is the answer of GET .../vdevs/{guid}/candidates. Allowed
// is false if the device cannot be replaced at all (Reason, Message).
type CandidateList struct {
	Pool       string      `json:"pool"`
	GUID       string      `json:"guid"`
	Allowed    bool        `json:"allowed"`
	Reason     string      `json:"reason,omitempty"`
	Message    string      `json:"message,omitempty"`
	Old        OldDevice   `json:"old"`
	Candidates []Candidate `json:"candidates"`
}

type vdevRequest struct {
	Confirm     bool   `json:"confirm"`
	ConfirmName string `json:"confirm_name"`
	Temporary   bool   `json:"temporary"`
	// NewDevice is the ID of a candidate (replace only). It is only
	// compared with the IDs of a fresh list.
	NewDevice string `json:"new_device"`
}

// valid reports whether the options fit the action.
func (r vdevRequest) valid(action string) bool {
	return (!r.Temporary || action == ActionOffline) && (r.NewDevice == "" || action == ActionReplace)
}

func (a *Actions) vdevRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/pools/{name}/vdevs/{guid}/candidates", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			httpjson.Error(w, http.StatusMethodNotAllowed, httpjson.CodeMethodNotAllowed)
			return
		}
		a.HandleCandidates(w, r)
	})
	mux.HandleFunc("/api/pools/{name}/vdevs/{guid}/actions/{action}", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			a.HandleVdevPreview(w, r)
		case http.MethodPost:
			a.HandleVdevRun(w, r)
		default:
			w.Header().Set("Allow", "GET, HEAD, POST")
			httpjson.Error(w, http.StatusMethodNotAllowed, httpjson.CodeMethodNotAllowed)
		}
	})
}

// vdevPath validates the pool name and GUID of a request.
func vdevPath(w http.ResponseWriter, r *http.Request) (name, guid string, ok bool) {
	name, guid = r.PathValue("name"), r.PathValue("guid")
	if !ValidPoolName(name) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidPoolName)
		return "", "", false
	}
	if !ValidGUID(guid) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidGUID)
		return "", "", false
	}
	return name, guid, true
}

// vdevState reads the pool now and finds the device in it.
func (a *Actions) vdevState(ctx context.Context, name, guid string) (Pool, Status, vdevTarget, error) {
	p, st, err := a.currentStatus(ctx, name)
	if err != nil {
		return p, st, vdevTarget{}, err
	}
	t, ok := findVdev(p, guid)
	if !ok {
		return p, st, t, reject(http.StatusNotFound, CodeVdevNotFound)
	}
	return p, st, t, nil
}

// readDisks reads the disks now. A failure is never "no disk in use".
func (a *Actions) readDisks(ctx context.Context, st Status) ([]Disk, error) {
	if a.disks == nil {
		return nil, &actionError{status: http.StatusInternalServerError, code: CodeDevicesUnavailable}
	}
	disks, err := a.disks(ctx, st)
	if err != nil {
		a.log.Warn("reading the disks failed", "error", scrubDevices(err.Error()))
		return nil, &actionError{status: http.StatusInternalServerError, code: CodeDevicesUnavailable}
	}
	return disks, nil
}

// listDisks reads the disks now, as candidates for replacing old.
func (a *Actions) listDisks(ctx context.Context, st Status, old Vdev) ([]Disk, error) {
	disks, err := a.readDisks(ctx, st)
	if err != nil {
		return nil, err
	}
	return markTooSmall(disks, old), nil
}

// newDisk finds the chosen disk in a fresh list and checks that it can be
// used.
func (a *Actions) newDisk(ctx context.Context, st Status, old Vdev, id string) (Disk, error) {
	if id == "" {
		return Disk{}, reject(http.StatusBadRequest, CodeDeviceRequired)
	}
	disks, err := a.listDisks(ctx, st, old)
	if err != nil {
		return Disk{}, err
	}
	for _, d := range disks {
		if d.ID != id {
			continue
		}
		if d.Reason != "" || d.ByID == "" {
			return d, &actionError{status: http.StatusConflict, code: CodeDeviceNotEligible, message: d.Reason, refused: true}
		}
		return d, nil
	}
	return Disk{}, reject(http.StatusNotFound, CodeDeviceNotFound)
}

// HandleCandidates serves GET /api/pools/{name}/vdevs/{guid}/candidates:
// the device to be replaced and all disks with the reason why a disk
// cannot be used.
func (a *Actions) HandleCandidates(w http.ResponseWriter, r *http.Request) {
	name, guid, ok := vdevPath(w, r)
	if !ok {
		return
	}
	p, st, t, err := a.vdevState(r.Context(), name, guid)
	if err != nil {
		writeActionError(w, err)
		return
	}
	op := vdevOperations[ActionReplace]
	res := CandidateList{Pool: name, GUID: guid, Reason: checkVdev(op, p, t), Candidates: []Candidate{},
		Old: OldDevice{Name: t.vdev.Name, Type: t.vdev.Type, State: t.vdev.State, Device: a.kernelDevice(t.vdev)}}
	if res.Reason == "" {
		if ae := a.checkGuard(r.Context(), op.guarded, name, false); ae != nil {
			res.Reason, res.Message = ae.code, ae.message
		}
	}
	res.Allowed = res.Reason == ""
	disks, err := a.listDisks(r.Context(), st, t.vdev)
	if err != nil {
		writeActionError(w, err)
		return
	}
	oldPath := t.vdev.Path
	if resolved, err := a.eval(oldPath); err == nil {
		oldPath = resolved
	}
	for _, d := range disks {
		for _, m := range d.Members {
			if m == oldPath && t.vdev.Type == "disk" {
				res.Old.Model, res.Old.Serial, res.Old.Size = d.Model, d.Serial, d.Size
			}
		}
		res.Candidates = append(res.Candidates, Candidate{ID: d.ID, Device: d.Name, Model: d.Model, Serial: d.Serial,
			Size: d.Size, Eligible: d.Reason == "" && d.ByID != "", Reason: d.Reason, Detail: d.Detail,
			MissingBytes: d.MissingBytes})
	}
	httpjson.Write(w, http.StatusOK, res)
}

// HandleVdevPreview serves GET .../vdevs/{guid}/actions/{action}
// ?temporary=true (offline) or ?new_device=ID (replace). It changes nothing.
func (a *Actions) HandleVdevPreview(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	op, ok := vdevOperations[action]
	if !ok {
		httpjson.Error(w, http.StatusNotFound, CodeUnknownAction)
		return
	}
	name, guid, ok := vdevPath(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	req := vdevRequest{Temporary: q.Get("temporary") == "true", NewDevice: q.Get("new_device")}
	if tmp := q.Get("temporary"); tmp != "" && tmp != "true" && tmp != "false" || !req.valid(action) {
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
		return
	}
	p, st, t, err := a.vdevState(r.Context(), name, guid)
	if err != nil {
		writeActionError(w, err)
		return
	}
	info := VdevActionInfo{GUID: guid, Temporary: req.Temporary,
		ActionInfo: ActionInfo{Action: action, Pool: name, Confirm: op.confirm, Reason: checkVdev(op, p, t)}}
	if info.Reason == "" {
		if ae := a.checkGuard(r.Context(), op.guarded, name, false); ae != nil {
			info.Reason, info.Message = ae.code, ae.message
		}
	}
	var disk Disk
	if action == ActionReplace {
		if disk, err = a.newDisk(r.Context(), st, t.vdev, req.NewDevice); err != nil {
			writeActionError(w, err)
			return
		}
	}
	info.Command = preview(a.svc.zpoolPath, vdevArgs(action, name, guid, req.Temporary, disk.ByID))
	info.Allowed = info.Reason == ""
	httpjson.Write(w, http.StatusOK, info)
}

// HandleVdevRun serves POST .../vdevs/{guid}/actions/{action}. Every
// attempt with a valid action, pool name and GUID is audited.
func (a *Actions) HandleVdevRun(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	op, ok := vdevOperations[action]
	if !ok {
		httpjson.Error(w, http.StatusNotFound, CodeUnknownAction)
		return
	}
	name, guid, ok := vdevPath(w, r)
	if !ok {
		return
	}
	user, ip := a.identify(r)
	att := &vdevAttempt{device: "unknown", newDevice: "unknown"}
	err := a.runVdev(r, action, op, name, guid, att)

	details := []slog.Attr{slog.String("vdev_guid", guid), slog.String("device", att.device)}
	switch action {
	case ActionOffline:
		details = append(details, slog.Bool("temporary", att.req.Temporary))
	case ActionReplace:
		details = append(details, slog.String("new_device", att.newDevice))
		if att.newGUID != "" {
			details = append(details, slog.String("new_vdev_guid", att.newGUID))
		}
	}
	var ae *actionError
	refused := errors.As(err, &ae) && ae.refused
	a.audit.Record(audit.Entry{User: user, SourceIP: ip, Action: op.audit, Target: name, Err: err, Refused: refused, Details: details})
	if err != nil {
		writeActionError(w, err)
		return
	}
	httpjson.Write(w, http.StatusOK, VdevActionResult{GUID: guid, Warning: att.warning,
		ActionResult: ActionResult{Action: action, Pool: name, Command: att.command, Result: audit.ResultSuccess}})
}

// vdevAttempt collects what is known about an attempt for the audit entry
// and the answer.
type vdevAttempt struct {
	req               vdevRequest
	device, newDevice string // kernel names
	newGUID           string
	command, warning  string
}

// diskLock serializes replacements over all pools, so that two of them
// cannot pick the same disk. It is no valid pool name.
const diskLock = "/disks"

// wipeLock is the lock of one drive while it is wiped.
func wipeLock(id string) string { return "/disk/" + id }

// LockDisk reserves a drive (by its opaque ID) for wiping. ok is false while
// it is reserved already, or while a pool creation or a replace runs: these
// hold diskLock and check beingWiped after they took it, so one of the two
// always sees the other.
func (a *Actions) LockDisk(id string) (unlock func(), ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy[diskLock] || a.busy[wipeLock(id)] {
		return nil, false
	}
	a.busy[wipeLock(id)] = true
	return func() { a.unlock(wipeLock(id)) }, true
}

// beingWiped reports whether one of the disks is reserved by LockDisk.
func (a *Actions) beingWiped(disks ...Disk) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, d := range disks {
		if a.busy[wipeLock(d.ID)] {
			return true
		}
	}
	return false
}

func (a *Actions) runVdev(r *http.Request, action string, op vdevOperation, name, guid string, att *vdevAttempt) error {
	var req vdevRequest
	if err := decodeAction(r, &req); err != nil {
		return err
	}
	if !req.valid(action) {
		return reject(http.StatusBadRequest, httpjson.CodeBadRequest)
	}
	att.req = req
	if err := checkConfirmation(op.confirm, actionRequest{Confirm: req.Confirm, ConfirmName: req.ConfirmName}, name); err != nil {
		return err
	}
	if !a.lock(name) {
		return reject(http.StatusConflict, CodeActionInProgress)
	}
	unlock := func() { a.unlock(name) }
	if action == ActionReplace {
		if !a.lock(diskLock) {
			unlock()
			return reject(http.StatusConflict, CodeActionInProgress)
		}
		unlock = func() {
			a.unlock(diskLock)
			a.unlock(name)
		}
	}

	base := context.WithoutCancel(r.Context())
	disk, err := a.prepareVdev(base, action, op, name, guid, att)
	if err != nil {
		unlock()
		return err
	}
	args := vdevArgs(action, name, guid, req.Temporary, disk.ByID)
	att.command = preview(a.svc.zpoolPath, args)
	out, err := a.execute(base, op.audit, name, args, op.timeout, func(err error) *actionError {
		return mapVdevError(err, disk)
	}, unlock)
	if err != nil {
		return err
	}
	if msg := shortMessage(string(out)); strings.HasPrefix(msg, "warning:") {
		att.warning = scrubDevices(msg)
	}
	if action == ActionReplace {
		att.newGUID = a.guidOfPath(base, name, disk.ByID)
	}
	return nil
}

// prepareVdev makes all checks against the current state, the new disk of
// a replace last, right before the command.
func (a *Actions) prepareVdev(base context.Context, action string, op vdevOperation, name, guid string, att *vdevAttempt) (Disk, error) {
	ctx, cancel := context.WithTimeout(base, 2*DefaultTimeout)
	defer cancel()
	p, st, t, err := a.vdevState(ctx, name, guid)
	if err != nil {
		return Disk{}, err
	}
	att.device = a.kernelDevice(t.vdev)
	if code := checkVdev(op, p, t); code != "" {
		return Disk{}, reject(http.StatusConflict, code)
	}
	if ae := a.checkGuard(ctx, op.guarded, name, true); ae != nil {
		return Disk{}, ae
	}
	if action != ActionReplace {
		return Disk{}, nil
	}
	disk, err := a.newDisk(ctx, st, t.vdev, att.req.NewDevice)
	if disk.Name != "" {
		att.newDevice = disk.Name
	}
	if err == nil && a.beingWiped(disk) {
		err = reject(http.StatusConflict, CodeActionInProgress)
	}
	return disk, err
}

// guidOfPath returns the GUID of the vdev on a disk after a replace, or ""
// if it cannot be read. zpool uses the first partition of a whole disk.
func (a *Actions) guidOfPath(base context.Context, name, byID string) string {
	ctx, cancel := context.WithTimeout(base, DefaultTimeout)
	defer cancel()
	p, err := a.currentPool(ctx, name)
	if err != nil {
		return ""
	}
	var walk func([]Vdev) string
	walk = func(list []Vdev) string {
		for _, v := range list {
			if v.Path != "" && (v.Path == byID || v.Path == byID+"-part1") {
				return v.GUID
			}
			if g := walk(v.Children); g != "" {
				return g
			}
		}
		return ""
	}
	for _, g := range p.VdevGroups {
		if guid := walk(g.Vdevs); guid != "" {
			return guid
		}
	}
	return ""
}

// errorMatch maps a text in zpool's error output (lower case) to an error.
type errorMatch struct {
	match  string
	status int
	code   string
}

// vdevErrorTable maps zpool messages of the device actions; checked before the
// general table.
var vdevErrorTable = []errorMatch{
	{"no valid replicas", http.StatusConflict, CodeNoReplicas},
	{"device is too small", http.StatusConflict, CodeDeviceTooSmall},
	{"already in replacing/spare config", http.StatusConflict, CodeVdevReplacing},
	{"reserved as a hot spare", http.StatusConflict, CodeVdevSpare},
	{"no such device in pool", http.StatusNotFound, CodeVdevNotFound},
	{"is part of active pool", http.StatusConflict, CodeDeviceInUse},
	{"is in use", http.StatusConflict, CodeDeviceInUse},
	{"is busy", http.StatusConflict, CodeDeviceInUse},
	{"is part of", http.StatusConflict, CodeDeviceNotClean},
	{"contains a", http.StatusConflict, CodeDeviceNotClean},
}

// mapVdevError maps an error of a device action.
func mapVdevError(err error, disk Disk) *actionError { return mapDeviceError(err, nil, disk) }

// mapDeviceError maps an error of a command with disks; first is checked
// before vdevErrorTable. The message names the disks by their kernel name,
// never by their by-id path.
func mapDeviceError(err error, first []errorMatch, disks ...Disk) *actionError {
	ae := asActionError(err)
	var ce *CommandError
	if errors.As(err, &ce) {
		lower := strings.ToLower(ce.Stderr)
		for _, m := range slices.Concat(first, vdevErrorTable) {
			if strings.Contains(lower, m.match) {
				ae = &actionError{status: m.status, code: m.code, message: ae.message, refused: true}
				break
			}
		}
		// "invalid vdev specification" and "use '-f' to override the
		// following errors:" are followed by the actual reason.
		if strings.HasPrefix(ae.message, "invalid vdev specification") {
			lines := strings.Split(strings.TrimSpace(ce.Stderr), "\n")
			ae.message = shortMessage(lines[len(lines)-1])
		}
	}
	return &actionError{status: ae.status, code: ae.code, message: scrubDisks(ae.message, disks...), refused: ae.refused}
}

// scrubDisks replaces the by-id paths of the disks in a message by their
// kernel names, shortens serial numbers and removes all other by-id names.
func scrubDisks(msg string, disks ...Disk) string {
	// Longest path first: one can be the beginning of another.
	disks = slices.SortedFunc(slices.Values(disks), func(a, b Disk) int { return len(b.ByID) - len(a.ByID) })
	for _, d := range disks {
		if d.ByID != "" {
			msg = strings.ReplaceAll(msg, d.ByID, "/dev/"+d.Name)
		}
	}
	for _, d := range disks {
		if len(d.Serial) >= 4 {
			short := driveid.Short(d.Serial)
			if short == "" {
				short = "[serial]"
			}
			msg = strings.ReplaceAll(msg, d.Serial, short)
		}
	}
	return scrubDevices(msg)
}

// DiskMessage is the short message of a failed command on a disk, for the
// log and the client: the first line it printed, without by-id names and
// full serial numbers.
func DiskMessage(err error, d Disk) string {
	msg := err.Error()
	var ce *CommandError
	if errors.As(err, &ce) {
		if msg = ce.Stderr; shortMessage(msg) == "" {
			msg = fmt.Sprint(ce.Err) // never the command line, it has the path
		}
	}
	return shortMessage(scrubDisks(msg, d))
}

// Preview is a command line for display.
func Preview(path string, args []string) string { return preview(path, args) }

// scrubDevices removes by-id names from a message for logs and errors.
func scrubDevices(s string) string { return driveid.Scrub(s) }
