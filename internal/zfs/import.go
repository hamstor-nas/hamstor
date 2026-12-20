// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
)

// Pool import. There is no pool name before the import, so import has its
// own endpoints and a global lock:
//
//	POST /api/zfs/import/scan     scan the search paths (explicit action)
//	GET  /api/zfs/import/{guid}   preview, from the last scan
//	POST /api/zfs/import/{guid}   import; the server scans again
//
// The scan runs `zpool import -d <dir>` for each configured search path.
// The import runs `zpool import -d <dir>... [-o readonly=on] [-f] <guid>`:
// the GUID and the directories come from a fresh scan made for the
// request, the options are fixed words; nothing from the client reaches
// the command unchecked.

// Import timeouts and cache.
const (
	// ImportScanTimeout bounds the scan of one search path.
	ImportScanTimeout = 60 * time.Second
	// ImportTimeout bounds an import (mounting all datasets included).
	ImportTimeout = 120 * time.Second
	// importScanTTL is how long the last scan serves the preview.
	importScanTTL = 2 * time.Minute
)

// Error codes of the import endpoints.
const (
	CodeInvalidGUID       = "invalid_guid"
	CodeImportNotFound    = "import_pool_not_found"
	CodeScanRequired      = "scan_required"
	CodePoolNameConflict  = "pool_name_conflict"
	CodeForceRequired     = "force_required"
	CodeForceNotNeeded    = "force_not_needed"
	CodePoolNotImportable = "pool_not_importable"
)

// Errors of one search path in a scan.
const (
	ScanPathNotFound     = "not_found"
	ScanPathNotDirectory = "not_a_directory"
	ScanPathFailed       = "scan_failed"
)

// AuditImport is the audit action of an import.
const AuditImport = "zfs.pool.import"

// ImportablePool is a pool found by the scan.
type ImportablePool struct {
	Name string `json:"name"`
	GUID string `json:"guid"`
	// State is the pool state as zpool import reports it (health values).
	State string `json:"state"`
	// Status and Action are zpool's English messages, if any.
	Status string `json:"status,omitempty"`
	Action string `json:"action,omitempty"`
	// Importable is false if zpool says the pool cannot be imported.
	Importable bool `json:"importable"`
	// OtherSystem: the pool was last used by another system.
	OtherSystem bool `json:"other_system"`
	// NeedsForce: zpool asks for -f (e.g. OtherSystem).
	NeedsForce bool `json:"needs_force"`
	// MissingDevices: one or more devices are missing or damaged.
	MissingDevices bool `json:"missing_devices"`
	// NameConflict: an imported pool has the same name (at scan time).
	NameConflict bool `json:"name_conflict"`
	// SearchPaths are the configured directories where it was found.
	SearchPaths []string       `json:"search_paths"`
	Devices     []ImportDevice `json:"devices"`
}

// ScanPath is the result for one search path.
type ScanPath struct {
	Path string `json:"path"`
	// Error is "", ScanPathNotFound, ScanPathNotDirectory or
	// ScanPathFailed; Message is zpool's short message then.
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
}

// ImportScan is the answer of POST /api/zfs/import/scan.
type ImportScan struct {
	ScannedAt time.Time        `json:"scanned_at"`
	Paths     []ScanPath       `json:"paths"`
	Pools     []ImportablePool `json:"pools"`
}

// ImportInfo is the answer of GET /api/zfs/import/{guid}.
type ImportInfo struct {
	GUID     string `json:"guid"`
	Pool     string `json:"pool"`
	ReadOnly bool   `json:"read_only"`
	Force    bool   `json:"force"`
	Confirm  string `json:"confirm"`
	Command  string `json:"command"`
	Allowed  bool   `json:"allowed"`
	Reason   string `json:"reason,omitempty"`
}

// ImportResult is the answer of a successful import.
type ImportResult struct {
	GUID    string `json:"guid"`
	Pool    string `json:"pool"`
	Command string `json:"command"`
	Result  string `json:"result"`
}

type importRequest struct {
	Confirm     bool   `json:"confirm"`
	ConfirmName string `json:"confirm_name"`
	ReadOnly    bool   `json:"read_only"`
	Force       bool   `json:"force"`
}

// importer holds the import configuration and state.
type importer struct {
	paths []string
	// lock is the global import lock (scan and import).
	lock sync.Mutex

	mu     sync.Mutex
	last   *ImportScan
	lastAt time.Time
}

// importArgs returns zpool's arguments for an import.
func importArgs(paths []string, guid string, readOnly, force bool) []string {
	args := []string{"import"}
	for _, p := range paths {
		args = append(args, "-d", p)
	}
	if readOnly {
		args = append(args, "-o", "readonly=on")
	}
	if force {
		args = append(args, "-f")
	}
	return append(args, guid)
}

// importConfirm is the confirmation level of an import.
func importConfirm(force bool) string {
	if force {
		return ConfirmTyped
	}
	return ConfirmSimple
}

// checkImport returns the code of a failed precondition, or "".
// imported are the names of the pools imported now.
func checkImport(p ImportablePool, force bool, imported map[string]bool) string {
	switch {
	case !p.Importable:
		return CodePoolNotImportable
	case imported[p.Name]:
		return CodePoolNameConflict
	case p.NeedsForce && !force:
		return CodeForceRequired
	case !p.NeedsForce && force:
		return CodeForceNotNeeded
	}
	return ""
}

// toImportable derives the flags of a scanned pool.
func toImportable(r importRecord) ImportablePool {
	status, action := strings.ToLower(r.status), strings.ToLower(r.action)
	p := ImportablePool{
		Name: r.name, GUID: r.id, State: cleanHealth(r.state),
		Status: cleanMessage(r.status), Action: cleanMessage(r.action),
		Devices: r.devices,
	}
	if p.Devices == nil {
		p.Devices = []ImportDevice{}
	}
	p.OtherSystem = strings.Contains(status, "another system") || strings.Contains(status, "other system")
	p.NeedsForce = p.OtherSystem || strings.Contains(action, "'-f'")
	p.MissingDevices = strings.Contains(status, "missing") || strings.Contains(status, "damaged")
	for _, d := range r.devices[min(1, len(r.devices)):] {
		switch d.State {
		case HealthUnavail, HealthFaulted, HealthRemoved:
			p.MissingDevices = true
		}
	}
	p.Importable = (p.State == HealthOnline || p.State == HealthDegraded) &&
		!strings.Contains(action, "cannot be imported")
	return p
}

// scan runs the listing for every search path and merges the pools by
// GUID. It never fails as a whole; problems are reported per path.
func (a *Actions) scan(ctx context.Context) *ImportScan {
	res := &ImportScan{ScannedAt: a.svc.now().UTC(), Paths: []ScanPath{}, Pools: []ImportablePool{}}
	index := map[string]int{}
	for _, dir := range a.imp.paths {
		sp := ScanPath{Path: dir}
		recs, err := a.scanPath(ctx, dir)
		var pe *scanPathError
		switch {
		case errors.As(err, &pe):
			sp.Error, sp.Message = pe.code, pe.message
		case err != nil:
			sp.Error, sp.Message = ScanPathFailed, shortMessage(err.Error())
		}
		if sp.Error == ScanPathFailed {
			a.log.Warn("scanning for importable pools failed", "path", dir, "error", sp.Message)
		}
		res.Paths = append(res.Paths, sp)
		for _, r := range recs {
			if i, ok := index[r.id]; ok {
				res.Pools[i].SearchPaths = append(res.Pools[i].SearchPaths, dir)
				continue
			}
			p := toImportable(r)
			p.SearchPaths = []string{dir}
			index[r.id] = len(res.Pools)
			res.Pools = append(res.Pools, p)
		}
	}
	// Name conflicts for display; the import checks again.
	if st := a.svc.Status(ctx); st.Available && st.Error == "" {
		imported := map[string]bool{}
		for _, p := range st.Pools {
			imported[p.Name] = true
		}
		for i := range res.Pools {
			res.Pools[i].NameConflict = imported[res.Pools[i].Name]
		}
	}
	a.imp.mu.Lock()
	a.imp.last, a.imp.lastAt = res, a.svc.now()
	a.imp.mu.Unlock()
	return res
}

type scanPathError struct{ code, message string }

func (e *scanPathError) Error() string { return e.code + ": " + e.message }

// scanPath runs `zpool import -d dir` and parses its output.
func (a *Actions) scanPath(ctx context.Context, dir string) ([]importRecord, error) {
	fi, err := os.Stat(dir)
	switch {
	case err != nil:
		return nil, &scanPathError{code: ScanPathNotFound, message: shortMessage(err.Error())}
	case !fi.IsDir():
		return nil, &scanPathError{code: ScanPathNotDirectory}
	}
	ctx, cancel := context.WithTimeout(ctx, ImportScanTimeout)
	defer cancel()
	out, err := a.svc.runner.Run(ctx, a.svc.zpoolPath, "import", "-d", dir)
	if err != nil {
		var ce *CommandError
		if errors.As(err, &ce) && strings.Contains(ce.Stderr, "no pools available to import") {
			return nil, nil
		}
		if errors.As(err, &ce) && ce.Stderr != "" {
			return nil, &scanPathError{code: ScanPathFailed, message: shortMessage(ce.Stderr)}
		}
		return nil, err
	}
	recs, skipped, err := parseImport(out)
	if skipped > 0 {
		a.log.Warn("skipping importable pools with an invalid name or id in zpool output", "path", dir, "count", skipped)
	}
	return recs, err
}

// cachedPool returns a pool of the last scan if it is recent enough.
func (a *Actions) cachedPool(guid string) (ImportablePool, *actionError) {
	a.imp.mu.Lock()
	defer a.imp.mu.Unlock()
	if a.imp.last == nil || a.svc.now().Sub(a.imp.lastAt) > importScanTTL {
		return ImportablePool{}, reject(http.StatusConflict, CodeScanRequired)
	}
	for _, p := range a.imp.last.Pools {
		if p.GUID == guid {
			return p, nil
		}
	}
	return ImportablePool{}, reject(http.StatusNotFound, CodeImportNotFound)
}

// importRoutes registers the import endpoints.
func (a *Actions) importRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/zfs/import/scan", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpjson.Error(w, http.StatusMethodNotAllowed, httpjson.CodeMethodNotAllowed)
			return
		}
		a.HandleScan(w, r)
	})
	mux.HandleFunc("/api/zfs/import/{guid}", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			a.HandleImportPreview(w, r)
		case http.MethodPost:
			a.HandleImport(w, r)
		default:
			w.Header().Set("Allow", "GET, HEAD, POST")
			httpjson.Error(w, http.StatusMethodNotAllowed, httpjson.CodeMethodNotAllowed)
		}
	})
}

// HandleScan serves POST /api/zfs/import/scan. It changes nothing and
// writes no audit entry.
func (a *Actions) HandleScan(w http.ResponseWriter, r *http.Request) {
	if reason := a.svc.CheckAvailable(); reason != "" {
		httpjson.Write(w, http.StatusServiceUnavailable, unavailableResponse{Error: CodeUnavailable, Reason: reason})
		return
	}
	if !a.imp.lock.TryLock() {
		httpjson.Error(w, http.StatusConflict, CodeActionInProgress)
		return
	}
	defer a.imp.lock.Unlock()
	httpjson.Write(w, http.StatusOK, a.scan(context.WithoutCancel(r.Context())))
}

// importFlags reads the query flags read_only and force of the preview.
func importFlags(r *http.Request) (readOnly, force, ok bool) {
	flag := func(name string) (bool, bool) {
		switch r.URL.Query().Get(name) {
		case "", "false":
			return false, true
		case "true":
			return true, true
		}
		return false, false
	}
	readOnly, ok1 := flag("read_only")
	force, ok2 := flag("force")
	return readOnly, force, ok1 && ok2
}

// HandleImportPreview serves GET /api/zfs/import/{guid}?read_only=&force=:
// the command line and confirmation level for the pool of the last scan.
func (a *Actions) HandleImportPreview(w http.ResponseWriter, r *http.Request) {
	guid := r.PathValue("guid")
	if !ValidGUID(guid) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidGUID)
		return
	}
	readOnly, force, ok := importFlags(r)
	if !ok {
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
		return
	}
	p, ae := a.cachedPool(guid)
	if ae != nil {
		writeActionError(w, ae)
		return
	}
	info := ImportInfo{
		GUID: guid, Pool: p.Name, ReadOnly: readOnly, Force: force, Confirm: importConfirm(force),
		Command: preview(a.svc.zpoolPath, importArgs(p.SearchPaths, guid, readOnly, force)),
	}
	imported := map[string]bool{}
	if p.NameConflict {
		imported[p.Name] = true
	}
	info.Reason = checkImport(p, force, imported)
	info.Allowed = info.Reason == ""
	httpjson.Write(w, http.StatusOK, info)
}

// HandleImport serves POST /api/zfs/import/{guid}. Every attempt with a
// valid GUID is recorded in the audit log, with the GUID and the options.
func (a *Actions) HandleImport(w http.ResponseWriter, r *http.Request) {
	guid := r.PathValue("guid")
	if !ValidGUID(guid) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidGUID)
		return
	}
	user, ip := a.identify(r)
	name, req, command, err := a.runImport(r, guid)
	target := name
	if target == "" {
		target = guid
	}
	var ae *actionError
	refused := errors.As(err, &ae) && ae.refused
	a.audit.Record(audit.Entry{User: user, SourceIP: ip, Action: AuditImport, Target: target, Err: err, Refused: refused,
		Details: []slog.Attr{slog.String("guid", guid), slog.Bool("readonly", req.ReadOnly), slog.Bool("force", req.Force)}})
	if err != nil {
		writeActionError(w, err)
		return
	}
	httpjson.Write(w, http.StatusOK, ImportResult{GUID: guid, Pool: name, Command: command, Result: audit.ResultSuccess})
}

// runImport checks the request, scans again and imports. It returns the
// pool name ("" if not known yet), the request and the command line.
func (a *Actions) runImport(r *http.Request, guid string) (string, importRequest, string, error) {
	var req importRequest
	if err := decodeAction(r, &req); err != nil {
		return "", importRequest{}, "", err
	}
	if !req.Confirm {
		return "", req, "", reject(http.StatusBadRequest, CodeConfirmationRequired)
	}
	if reason := a.svc.CheckAvailable(); reason != "" {
		return "", req, "", reject(http.StatusServiceUnavailable, CodeUnavailable)
	}
	if !a.imp.lock.TryLock() {
		return "", req, "", reject(http.StatusConflict, CodeActionInProgress)
	}
	unlockImport := a.imp.lock.Unlock

	base := context.WithoutCancel(r.Context())
	var pool ImportablePool
	found := false
	for _, p := range a.scan(base).Pools {
		if p.GUID == guid {
			pool, found = p, true
		}
	}
	if !found {
		unlockImport()
		return "", req, "", reject(http.StatusNotFound, CodeImportNotFound)
	}
	name := pool.Name
	if err := checkConfirmation(importConfirm(req.Force), actionRequest{Confirm: req.Confirm, ConfirmName: req.ConfirmName}, name); err != nil {
		unlockImport()
		return name, req, "", err
	}

	readCtx, cancelRead := context.WithTimeout(base, DefaultTimeout)
	st := a.svc.Status(readCtx)
	cancelRead()
	switch {
	case !st.Available:
		unlockImport()
		return name, req, "", reject(http.StatusServiceUnavailable, CodeUnavailable)
	case st.Error != "":
		unlockImport()
		return name, req, "", &actionError{status: http.StatusInternalServerError, code: CodeCommandFailed}
	}
	imported := map[string]bool{}
	for _, p := range st.Pools {
		imported[p.Name] = true
	}
	if code := checkImport(pool, req.Force, imported); code != "" {
		unlockImport()
		return name, req, "", reject(http.StatusConflict, code)
	}
	if !a.lock(name) {
		unlockImport()
		return name, req, "", reject(http.StatusConflict, CodeActionInProgress)
	}
	unlock := func() {
		a.unlock(name)
		unlockImport()
	}
	args := importArgs(pool.SearchPaths, guid, req.ReadOnly, req.Force)
	command := preview(a.svc.zpoolPath, args)
	_, err := a.execute(base, AuditImport, name, args, ImportTimeout, asActionError, unlock)
	return name, req, command, err
}
