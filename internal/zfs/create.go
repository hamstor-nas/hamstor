// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

// Pool creation:
//
//	GET  /api/pools/create/candidates  disks, layouts, compatibility names
//	POST /api/pools                    create; with "dry_run" only a preview
//
// The client names disks by their opaque ID only; the by-id paths for the
// command come from a fresh disk list, read and checked again under the lock
// right before the command. zpool is never called with -f, so it refuses
// disks in use itself. Logs carry kernel names only.

// CreateTimeout bounds `zpool create`, which partitions every disk and waits
// for udev.
const CreateTimeout = 120 * time.Second

var createTimeout = CreateTimeout // shorter in tests

// maxCreateBody limits the size of a request; a disk ID takes about 20 bytes.
const maxCreateBody = 16 << 10

// AuditCreate is the audit action of a pool creation.
const AuditCreate = "zfs.pool.create"

// Error codes of the creation.
const (
	CodeInvalidLayout        = "invalid_layout"
	CodeNotEnoughDisks       = "not_enough_disks"
	CodeDuplicateDevice      = "duplicate_device"
	CodeInvalidOption        = "invalid_option"
	CodeInvalidMountpoint    = "invalid_mountpoint"
	CodeMountpointNotEmpty   = "mountpoint_not_empty"
	CodeMountpointInUse      = "mountpoint_in_use"
	CodeUnknownCompatibility = "unknown_compatibility"
	CodeCompatibilityFeature = "compatibility_feature"
	CodeUSBNotConfirmed      = "usb_not_confirmed"
	CodeSizesDiffer          = "sizes_differ"
)

// Warnings of a preview; they do not block.
const (
	WarnNoRedundancy = "no_redundancy"
	WarnSizes        = "sizes_differ"
	// WarnSizesRefused: zpool builds no mirror or raidz of such disks
	// without -f, which is never used. The creation is refused
	// (CodeSizesDiffer); the preview carries it as a warning, so that the
	// UI can name the disks.
	WarnSizesRefused = "sizes_refused"
	WarnSectors      = "sector_sizes_differ"
)

type createRequest struct {
	Name   string `json:"name"`
	Layout string `json:"layout"`
	// Devices are candidate IDs, only ever compared with a fresh list.
	Devices []string      `json:"devices"`
	Options CreateOptions `json:"options"`
	// USBConfirmed: the user accepts the risk of USB disks.
	USBConfirmed bool `json:"usb_confirmed"`
	DryRun       bool `json:"dry_run"`

	Confirm     bool   `json:"confirm"`
	ConfirmName string `json:"confirm_name"`
}

// CreateCandidate is a disk in the list for a new pool. It has no serial
// number and no by-id name.
type CreateCandidate struct {
	ID            string `json:"id"`
	Device        string `json:"device"`
	Model         string `json:"model"`
	Size          uint64 `json:"size"`
	Type          string `json:"type"`
	USB           bool   `json:"usb"`
	LogicalSector uint64 `json:"logical_sector"`
	Available     bool   `json:"available"`
	// Reason says why the disk is not available, Detail may add to it.
	Reason string `json:"reason,omitempty"`
	Detail string `json:"detail,omitempty"`
	// Wipeable: only old data or labels are in the way, and the drive can
	// be wiped (POST /api/drives/{id}/wipe).
	Wipeable bool `json:"wipeable"`
	// Autotrim is the suggestion for a pool of such disks; AutotrimReason
	// says why it is false.
	Autotrim       bool   `json:"autotrim"`
	AutotrimReason string `json:"autotrim_reason,omitempty"`
}

// CreateCandidates is the answer of GET /api/pools/create/candidates.
type CreateCandidates struct {
	Disks         []CreateCandidate `json:"disks"`
	Layouts       []Layout          `json:"layouts"`
	Compatibility []Compatibility   `json:"compatibility"`
}

// CreatePreview is the answer to a dry run.
type CreatePreview struct {
	Pool    string            `json:"pool"`
	Layout  string            `json:"layout"`
	Confirm string            `json:"confirm"`
	Command string            `json:"command"`
	Devices []CreateCandidate `json:"devices"`
	// Options are the values that will be used, defaults filled in.
	Options CreateOptions `json:"options"`
	// AutotrimReason says why autotrim is off by default for these disks.
	AutotrimReason string   `json:"autotrim_reason,omitempty"`
	Warnings       []string `json:"warnings"`
}

// CreateResult is the answer after a pool was created. Warning is zpool's
// message, if it printed one.
type CreateResult struct {
	ActionResult
	Warning string `json:"warning,omitempty"`
}

// CreateErrorBody is the body of a refused or failed creation. Device is the
// kernel name of the disk the error is about, if it is about one.
type CreateErrorBody struct {
	ActionErrorBody
	Device string `json:"device,omitempty"`
}

// createPlan is a checked request.
type createPlan struct {
	name, layout string
	opts         CreateOptions
	disks        []Disk
	// device is the disk a check failed for.
	device string
}

func (p *createPlan) paths() []string {
	out := make([]string, 0, len(p.disks))
	for _, d := range p.disks {
		out = append(out, d.ByID)
	}
	return out
}

// createArgs returns zpool's arguments. No value can start with "-": the
// name starts with a letter, paths with "/", options are fixed words.
func createArgs(name, layout string, o CreateOptions, paths []string) []string {
	args := []string{"create", "-o", "ashift=" + strconv.Itoa(o.Ashift), "-o", "autotrim=" + o.Autotrim}
	if o.Compatibility != "" {
		args = append(args, "-o", "compatibility="+o.Compatibility)
	}
	args = append(args, "-O", "compression="+o.Compression)
	for _, p := range fixedFSProps {
		args = append(args, "-O", p[0]+"="+p[1])
	}
	args = append(args, "-m", o.Mountpoint, name)
	if layout != LayoutStripe {
		args = append(args, layout)
	}
	return append(args, paths...)
}

// planCreate checks everything that does not depend on the disks.
func (a *Actions) planCreate(req createRequest) (*createPlan, *actionError) {
	p := &createPlan{name: req.Name}
	l, ok := layoutNamed(req.Layout)
	if !ok {
		return p, reject(http.StatusBadRequest, CodeInvalidLayout)
	}
	p.layout = l.Name
	opts, ae := resolveOptions(req.Options, req.Name, compatibilitySets(a.compatDir))
	if ae != nil {
		return p, ae
	}
	p.opts = opts
	seen := map[string]bool{}
	for _, id := range req.Devices {
		if seen[id] {
			return p, reject(http.StatusBadRequest, CodeDuplicateDevice)
		}
		seen[id] = true
	}
	if len(req.Devices) < l.MinDisks {
		return p, reject(http.StatusBadRequest, CodeNotEnoughDisks)
	}
	return p, nil
}

// checkSystem checks the plan against the system now and picks the disks.
func (a *Actions) checkSystem(ctx context.Context, p *createPlan, req createRequest) error {
	st, err := a.poolsNow(ctx)
	if err != nil {
		return err
	}
	disks, err := a.readDisks(ctx, st)
	if err != nil {
		return err
	}
	byID := map[string]Disk{}
	for _, d := range disks {
		if d.ID != "" {
			byID[d.ID] = d
		}
	}
	// All names first, so that the audit entry is complete.
	for _, id := range req.Devices {
		d, ok := byID[id]
		if !ok {
			p.disks = nil
			return reject(http.StatusNotFound, CodeDeviceNotFound)
		}
		p.disks = append(p.disks, d)
	}
	usb := false
	for _, d := range p.disks {
		if d.Reason != "" || !vdevPathPattern.MatchString(d.ByID) {
			p.device = d.Name
			return &actionError{status: http.StatusConflict, code: CodeDeviceNotEligible, message: d.Reason, refused: true}
		}
		usb = usb || d.USB
	}
	for _, pool := range st.Pools {
		if pool.Name == p.name {
			return reject(http.StatusConflict, CodePoolNameConflict)
		}
	}
	if usb && !req.USBConfirmed {
		return reject(http.StatusBadRequest, CodeUSBNotConfirmed)
	}
	if code := a.mountState(p.opts.Mountpoint); code != "" {
		return reject(http.StatusConflict, code)
	}
	if p.opts.Autotrim == "" {
		p.opts.Autotrim = "off"
		if autotrimReason(p.disks) == "" {
			p.opts.Autotrim = "on"
		}
	}
	return nil
}

// createWarnings returns what the user should know about the disks.
func createWarnings(layout string, disks []Disk) []string {
	w := []string{}
	if layout == LayoutStripe {
		w = append(w, WarnNoRedundancy)
	}
	lo, hi := sizeRange(disks)
	sectors := map[uint64]bool{}
	for _, d := range disks {
		if d.LogicalSector != 0 {
			sectors[d.LogicalSector] = true
		}
	}
	switch {
	case sizesRefused(layout, disks):
		w = append(w, WarnSizesRefused)
	case hi-lo > hi/20: // the smallest has less than 95 % of the largest
		w = append(w, WarnSizes)
	}
	if len(sectors) > 1 {
		w = append(w, WarnSectors)
	}
	return w
}

// zpoolSizeFuzz is how much the disks of a mirror or raidz may differ in size
// before zpool asks for -f (ZPOOL_FUZZ; checked with OpenZFS 2.3.9).
const zpoolSizeFuzz = 16 << 20

func sizeRange(disks []Disk) (lo, hi uint64) {
	lo, hi = disks[0].Size, disks[0].Size
	for _, d := range disks {
		lo, hi = min(lo, d.Size), max(hi, d.Size)
	}
	return lo, hi
}

// sizesRefused reports whether zpool would need -f because of the sizes.
func sizesRefused(layout string, disks []Disk) bool {
	lo, hi := sizeRange(disks)
	return layout != LayoutStripe && hi-lo > zpoolSizeFuzz
}

// poolsNow reads the state of all pools. A stale result is never used.
func (a *Actions) poolsNow(ctx context.Context) (Status, error) {
	st := a.svc.Status(ctx)
	switch {
	case !st.Available:
		return st, reject(http.StatusServiceUnavailable, CodeUnavailable)
	case st.Error != "":
		// Not a refusal: reading failed (the service logs it at ERROR).
		return st, &actionError{status: http.StatusInternalServerError, code: CodeCommandFailed}
	}
	return st, nil
}

func (a *Actions) createRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/pools/create/candidates", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			httpjson.Error(w, http.StatusMethodNotAllowed, httpjson.CodeMethodNotAllowed)
			return
		}
		a.HandleCreateCandidates(w, r)
	})
	mux.HandleFunc("POST /api/pools", a.HandleCreate)
}

func toCreateCandidate(d Disk) CreateCandidate {
	trim := autotrimReason([]Disk{d})
	return CreateCandidate{ID: d.ID, Device: d.Name, Model: d.Model, Size: d.Size, Type: d.Type, USB: d.USB,
		LogicalSector: d.LogicalSector, Available: d.Reason == "" && vdevPathPattern.MatchString(d.ByID),
		Reason: d.Reason, Detail: d.Detail, Wipeable: d.Wipeable, Autotrim: trim == "", AutotrimReason: trim}
}

// HandleCreateCandidates serves GET /api/pools/create/candidates: all disks
// with the reason why one cannot be used, the layouts and the names for the
// compatibility property. It changes nothing.
func (a *Actions) HandleCreateCandidates(w http.ResponseWriter, r *http.Request) {
	st, err := a.poolsNow(r.Context())
	if err != nil {
		writeActionError(w, err)
		return
	}
	disks, err := a.readDisks(r.Context(), st)
	if err != nil {
		writeActionError(w, err)
		return
	}
	res := CreateCandidates{Disks: []CreateCandidate{}, Layouts: Layouts, Compatibility: compatibilitySets(a.compatDir)}
	for _, d := range disks {
		res.Disks = append(res.Disks, toCreateCandidate(d))
	}
	httpjson.Write(w, http.StatusOK, res)
}

// HandleCreate serves POST /api/pools. A request that is not valid JSON or
// has no valid pool name is not audited (there is no target), nor is a dry
// run; every other attempt gets one audit entry.
func (a *Actions) HandleCreate(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if err := decodeBody(r, &req, maxCreateBody); err != nil {
		writeActionError(w, err)
		return
	}
	if !ValidNewPoolName(req.Name) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidPoolName)
		return
	}
	if req.DryRun {
		a.dryRun(w, r, req)
		return
	}
	user, ip := a.identify(r)
	plan, command, warning, err := a.runCreate(r, req)
	details := createDetails(plan)
	if warning != "" {
		details = append(details, slog.String("warning", warning))
	}
	var ae *actionError
	refused := errors.As(err, &ae) && ae.refused
	a.audit.Record(audit.Entry{User: user, SourceIP: ip, Action: AuditCreate, Target: req.Name, Err: err, Refused: refused, Details: details})
	if err != nil {
		writeCreateError(w, err, plan)
		return
	}
	httpjson.Write(w, http.StatusOK, CreateResult{Warning: warning,
		ActionResult: ActionResult{Action: "create", Pool: req.Name, Command: command, Result: audit.ResultSuccess}})
}

func (a *Actions) dryRun(w http.ResponseWriter, r *http.Request, req createRequest) {
	plan, ae := a.planCreate(req)
	if ae != nil {
		writeCreateError(w, ae, plan)
		return
	}
	if err := a.checkSystem(r.Context(), plan, req); err != nil {
		writeCreateError(w, err, plan)
		return
	}
	res := CreatePreview{Pool: plan.name, Layout: plan.layout, Confirm: ConfirmTyped,
		Command: preview(a.svc.zpoolPath, createArgs(plan.name, plan.layout, plan.opts, plan.paths())),
		Options: plan.opts, AutotrimReason: autotrimReason(plan.disks), Warnings: createWarnings(plan.layout, plan.disks)}
	for _, d := range plan.disks {
		res.Devices = append(res.Devices, toCreateCandidate(d))
	}
	httpjson.Write(w, http.StatusOK, res)
}

// createDetails are the audit fields: only values that passed their check,
// and kernel names instead of by-id names.
func createDetails(p *createPlan) []slog.Attr {
	var d []slog.Attr
	if p.layout != "" {
		d = append(d, slog.String("layout", p.layout))
	}
	if len(p.disks) > 0 {
		names := make([]string, 0, len(p.disks))
		for _, disk := range p.disks {
			names = append(names, disk.Name)
		}
		d = append(d, slog.String("devices", strings.Join(names, ",")))
	}
	if p.opts.Ashift == 0 {
		return d
	}
	trim, compat := p.opts.Autotrim, p.opts.Compatibility
	if trim == "" {
		trim = "unset" // refused before the disks were known
	}
	if compat == "" {
		compat = "unset"
	}
	d = append(d, slog.Int("ashift", p.opts.Ashift), slog.String("autotrim", trim), slog.String("compatibility", compat),
		slog.String("compression", p.opts.Compression))
	for _, f := range fixedFSProps {
		d = append(d, slog.String(f[0], f[1]))
	}
	return append(d, slog.String("mountpoint", p.opts.Mountpoint))
}

func writeCreateError(w http.ResponseWriter, err error, p *createPlan) {
	var ae *actionError
	if !errors.As(err, &ae) {
		writeActionError(w, err)
		return
	}
	httpjson.Write(w, ae.status, CreateErrorBody{ActionErrorBody: ActionErrorBody{Error: ae.code, Message: ae.message}, Device: p.device})
}

// runCreate checks the request and creates the pool. It returns the plan as
// far as it got, the command line and zpool's warning.
func (a *Actions) runCreate(r *http.Request, req createRequest) (*createPlan, string, string, error) {
	plan, ae := a.planCreate(req)
	if ae != nil {
		return plan, "", "", ae
	}
	if err := checkConfirmation(ConfirmTyped, actionRequest{Confirm: req.Confirm, ConfirmName: req.ConfirmName}, req.Name); err != nil {
		return plan, "", "", err
	}
	if !a.lock(req.Name) {
		return plan, "", "", reject(http.StatusConflict, CodeActionInProgress)
	}
	// Also against a replace or another creation that picks the same disk.
	if !a.lock(diskLock) {
		a.unlock(req.Name)
		return plan, "", "", reject(http.StatusConflict, CodeActionInProgress)
	}
	unlock := func() {
		a.unlock(diskLock)
		a.unlock(req.Name)
	}

	base := context.WithoutCancel(r.Context())
	ctx, cancel := context.WithTimeout(base, 2*DefaultTimeout)
	defer cancel()
	if err := a.checkSystem(ctx, plan, req); err != nil {
		unlock()
		return plan, "", "", err
	}
	if sizesRefused(plan.layout, plan.disks) {
		unlock()
		return plan, "", "", reject(http.StatusConflict, CodeSizesDiffer)
	}
	if a.beingWiped(plan.disks...) {
		unlock()
		return plan, "", "", reject(http.StatusConflict, CodeActionInProgress)
	}
	args := createArgs(plan.name, plan.layout, plan.opts, plan.paths())
	command := preview(a.svc.zpoolPath, args)
	runCtx, stderr := sysexec.CaptureStderr(base)
	_, err := a.execute(runCtx, AuditCreate, plan.name, args, createTimeout, func(err error) *actionError {
		return mapDeviceError(err, createErrorTable, plan.disks...)
	}, unlock)
	warning := ""
	if err == nil {
		warning = scrubDisks(cleanMessage(stderr()), plan.disks...)
	} else if errors.As(err, &ae) && ae.code == CodeActionFailed && a.poolExists(base, plan.name) {
		// zpool also fails if the new pool could not be mounted. The pool
		// did not exist before and does now: created, with a warning.
		warning, err = ae.message, nil
	}
	a.refresh()
	return plan, command, warning, err
}

// poolExists reports whether a pool is imported now; false if unknown.
func (a *Actions) poolExists(base context.Context, name string) bool {
	ctx, cancel := context.WithTimeout(base, DefaultTimeout)
	defer cancel()
	_, err := a.currentPool(ctx, name)
	return err == nil
}

// createErrorTable maps zpool messages of a creation; checked before the
// tables of the other actions.
var createErrorTable = []errorMatch{
	{"pool already exists", http.StatusConflict, CodePoolNameConflict},
	{"devices of different sizes", http.StatusConflict, CodeSizesDiffer},
	{"exists and is not empty", http.StatusConflict, CodeMountpointNotEmpty},
}
