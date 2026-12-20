// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hamstor-nas/hamstor/internal/atomicfile"
	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
)

// Policies for automatic snapshots, one per file system, never for those
// below it:
//
//	GET    /api/snapshot-policies               all of them with their state
//	GET    /api/snapshot-policies/{dataset...}
//	PUT    /api/snapshot-policies/{dataset...}  {"enabled", "keep", "confirm"}; a preview with "dry_run"
//	DELETE /api/snapshot-policies/{dataset...}  never deletes snapshots
//
// The scheduler (scheduler.go) makes the snapshots and deletes expired ones.

// Files in the state directory.
const (
	PolicyFile      = "snapshot-policies.json"
	policyStateFile = "snapshot-policies-state.json"
	policyVersion   = 1
)

// Audit actions of a policy.
const (
	AuditPolicySet    = "zfs.snapshot.policy.set"
	AuditPolicyDelete = "zfs.snapshot.policy.delete"
)

// Error codes of the policy endpoints, besides those of the datasets.
const (
	CodePolicyNotFound = "policy_not_found"
	CodePolicySave     = "policy_save_failed"
	// CodeInvalidKeep names the class as the property.
	CodeInvalidKeep  = "invalid_keep_count"
	CodeUnknownClass = "unknown_snapshot_class"
	// CodePolicyEmpty: enabled without any class.
	CodePolicyEmpty = "policy_without_class"
)

// Policy says which automatic snapshots of a file system are made and kept.
type Policy struct {
	// ID marks the snapshots of this policy. A new policy for the same
	// dataset gets another one, so it never deletes older snapshots, unless
	// the user lets it take them over (unmanaged.go).
	ID      string `json:"id"`
	Dataset string `json:"dataset"`
	Enabled bool   `json:"enabled"`
	Keep    Keep   `json:"keep"`
}

var policyID = regexp.MustCompile(`^[0-9a-f]{16}$`)

func newPolicyID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return hex.EncodeToString(b)
}

// classes are the classes a policy wants now, highest first.
func (p Policy) classes() []string {
	var out []string
	for _, c := range Classes {
		if p.Enabled && p.Keep.of(c) > 0 {
			out = append(out, c)
		}
	}
	return out
}

// validPolicyDataset reports whether a dataset can have a policy: every name
// the scheduler makes must fit.
func validPolicyDataset(name string) bool {
	return ValidDatasetName(name) && ValidSnapshotName(autoSnapshotName(name, ClassMonthly, time.Unix(0, 0)))
}

func (p Policy) problem() (code, class string) {
	for _, c := range Classes {
		if n := p.Keep.of(c); n < 0 || n > MaxKeep {
			return CodeInvalidKeep, c
		}
	}
	if p.Enabled && len(p.classes()) == 0 {
		return CodePolicyEmpty, ""
	}
	return "", ""
}

// Results of a run.
const (
	RunCreated = "created"
	// RunSkipped: not tried because of the state of the pool.
	RunSkipped = "skipped"
	RunFailed  = "failed"
)

// PolicyRun is the last time a snapshot was due.
type PolicyRun struct {
	Time     time.Time `json:"time"`
	Result   string    `json:"result"`
	Classes  []string  `json:"classes"`
	Snapshot string    `json:"snapshot,omitempty"`
	// Code says why there is no snapshot. Detail is zfs's message, the state
	// of the pool, or its free space in percent.
	Code   string `json:"code,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// policyState is what the scheduler knows about a policy. It is for display
// and the alerts, never for a decision; what is due follows from the
// snapshots.
type policyState struct {
	LastRun *PolicyRun `json:"last_run,omitempty"`
	// Missing: the last run brought no snapshot; it is tried again at every
	// full hour.
	Missing  bool              `json:"missing,omitempty"`
	Blocked  []BlockedSnapshot `json:"blocked,omitempty"`
	Orphaned bool              `json:"orphaned,omitempty"`

	// handled are the slots that are done, per class; waiting is since when
	// the pool has been busy or missing.
	handled map[string]time.Time
	waiting time.Time
}

func (st *policyState) done(class string, slot time.Time) {
	if st.handled == nil {
		st.handled = map[string]time.Time{}
	}
	st.handled[class] = slot
}

// PolicyStatus is a policy with its state, for the UI and the alerts.
type PolicyStatus struct {
	Policy
	// Next is the next slot of each class that is on.
	Next    map[string]time.Time `json:"next"`
	LastRun *PolicyRun           `json:"last_run"`
	Missing bool                 `json:"missing"`
	// Blocked are expired snapshots that cannot be deleted.
	Blocked []BlockedSnapshot `json:"blocked"`
	// Orphaned: the pool is there, but not the dataset.
	Orphaned bool `json:"orphaned"`
}

// PolicyList is the answer of GET /api/snapshot-policies and the live event
// "snapshot_policies".
type PolicyList struct {
	Policies []PolicyStatus `json:"policies"`
}

// PolicyPreview is the answer to a dry run.
type PolicyPreview struct {
	Dataset string `json:"dataset"`
	// Delete are the snapshots that retention would delete now, oldest
	// first; Blocked those it would delete, but cannot.
	Delete  []string          `json:"delete"`
	Blocked []BlockedSnapshot `json:"blocked"`
}

// Policies holds the policies and runs them.
type Policies struct {
	a   *Actions
	svc *Service
	log *slog.Logger
	now func() time.Time

	path, statePath string
	// saveMu serializes changes of the policies.
	saveMu sync.Mutex
	wake   chan struct{}

	mu         sync.Mutex
	list       []Policy // by dataset
	states     map[string]*policyState
	saveFailed bool
	// hour is the full hour the policies were last checked for; pending are
	// those to look at again before the next one; more is set if there is
	// work left for right now.
	hour    time.Time
	pending map[string]bool
	more    bool
}

type policyFile struct {
	Version  int      `json:"version"`
	Policies []Policy `json:"policies"`
}

type policyStates struct {
	Version int                     `json:"version"`
	States  map[string]*policyState `json:"states"`
}

// NewPolicies loads the policies from the state directory. As for the
// notifications, a damaged file is logged, renamed to <name>.invalid and does
// not stop hamstor.
func NewPolicies(a *Actions, stateDir string) *Policies {
	p := &Policies{
		a: a, svc: a.svc, log: a.log, now: time.Now,
		path: filepath.Join(stateDir, PolicyFile), statePath: filepath.Join(stateDir, policyStateFile),
		wake: make(chan struct{}, 1), states: map[string]*policyState{}, pending: map[string]bool{},
	}
	var f policyFile
	if p.load(p.path, &f, func() error { return f.check() }) {
		p.list = f.Policies
		sortPolicies(p.list)
	}
	var st policyStates
	p.load(p.statePath, &st, func() error { return versionError(st.Version) })
	for _, pol := range p.list {
		p.states[pol.ID] = &policyState{}
		if s := st.States[pol.ID]; s != nil {
			p.states[pol.ID] = s
		}
	}
	return p
}

func versionError(v int) error {
	if v != policyVersion {
		return fmt.Errorf("version %d is not supported (expected %d)", v, policyVersion)
	}
	return nil
}

func (f policyFile) check() error {
	if err := versionError(f.Version); err != nil {
		return err
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for _, p := range f.Policies {
		if !policyID.MatchString(p.ID) || !validPolicyDataset(p.Dataset) || ids[p.ID] || names[p.Dataset] {
			return errors.New("invalid or duplicate policy")
		}
		if code, _ := p.problem(); code != "" {
			return errors.New("invalid policy: " + code)
		}
		ids[p.ID], names[p.Dataset] = true, true
	}
	return nil
}

func (p *Policies) load(path string, v any, check func() error) bool {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err = dec.Decode(v); err == nil {
			err = check()
		}
	}
	if err != nil {
		p.log.Error("snapshot policy file is not usable; starting without it", "path", path, "error", err)
		_ = os.Rename(path, path+".invalid")
		return false
	}
	return true
}

func savePolicyFile(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, append(data, '\n'), 0o600)
}

// saveStatesLocked logs a failed write once until writing works again.
func (p *Policies) saveStatesLocked() {
	err := savePolicyFile(p.statePath, policyStates{Version: policyVersion, States: p.states})
	if err != nil && !p.saveFailed {
		p.log.Error("cannot write the state of the snapshot policies", "error", err)
	}
	p.saveFailed = err != nil
}

func sortPolicies(list []Policy) {
	slices.SortFunc(list, func(a, b Policy) int { return compareDatasets(a.Dataset, b.Dataset) })
}

func (p *Policies) findLocked(dataset string) *Policy {
	for i := range p.list {
		if p.list[i].Dataset == dataset {
			return &p.list[i]
		}
	}
	return nil
}

// current reports whether a policy is still the same and switched on.
func (p *Policies) current(pol Policy) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.findLocked(pol.Dataset)
	return now != nil && *now == pol && pol.Enabled
}

func (p *Policies) statusLocked(pol Policy, now time.Time) PolicyStatus {
	st := p.states[pol.ID]
	s := PolicyStatus{Policy: pol, Next: map[string]time.Time{}, LastRun: st.LastRun, Missing: st.Missing,
		Blocked: append([]BlockedSnapshot{}, st.Blocked...), Orphaned: st.Orphaned}
	for _, c := range pol.classes() {
		s.Next[c] = nextSlot(c, now).UTC()
	}
	return s
}

// Statuses returns the policies with what the scheduler found out. It only
// reads memory.
func (p *Policies) Statuses() []PolicyStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	out := make([]PolicyStatus, 0, len(p.list))
	for _, pol := range p.list {
		out = append(out, p.statusLocked(pol, now))
	}
	return out
}

// Live is the payload of the live event: as Statuses, but whether a dataset
// is missing follows from the list last shown, so that it is known at once and
// also for policies that are off.
func (p *Policies) Live() PolicyList {
	p.svc.mu.Lock()
	shown := p.svc.datasets.lastGood
	p.svc.mu.Unlock()
	list := PolicyList{Policies: p.Statuses()}
	exists := func(name string) bool {
		return slices.ContainsFunc(shown, func(d Dataset) bool { return d.Name == name })
	}
	for i := range list.Policies {
		s := &list.Policies[i]
		if pool, _, _ := strings.Cut(s.Dataset, "/"); exists(pool) {
			s.Orphaned = !exists(s.Dataset)
		}
	}
	return list
}

// Routes registers the endpoints. The mux must sit behind the session
// middleware, which also checks the CSRF token.
func (p *Policies) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/snapshot-policies", p.handleList)
	mux.HandleFunc("GET /api/snapshot-policies/{dataset...}", p.handleGet)
	mux.HandleFunc("PUT /api/snapshot-policies/{dataset...}", p.handlePut)
	mux.HandleFunc("DELETE /api/snapshot-policies/{dataset...}", p.handleDelete)
	mux.HandleFunc("POST /api/snapshots/adopt", p.handleAdopt)
	mux.HandleFunc("POST /api/snapshots/destroy-unmanaged", p.handleDestroyUnmanaged)
}

func (p *Policies) handleList(w http.ResponseWriter, r *http.Request) {
	p.svc.Datasets(r.Context()) // for Orphaned
	httpjson.Write(w, http.StatusOK, p.Live())
}

func (p *Policies) statusOf(dataset string) *PolicyStatus {
	for _, s := range p.Live().Policies {
		if s.Dataset == dataset {
			return &s
		}
	}
	return nil
}

func (p *Policies) handleGet(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("dataset")
	if !ValidDatasetName(name) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidDatasetName)
		return
	}
	p.svc.Datasets(r.Context()) // for Orphaned
	s := p.statusOf(name)
	if s == nil {
		httpjson.Error(w, http.StatusNotFound, CodePolicyNotFound)
		return
	}
	httpjson.Write(w, http.StatusOK, s)
}

// policyRequest is the body of PUT. Keep needs all four classes: a missing
// one must not count as "keep none".
type policyRequest struct {
	Enabled *bool          `json:"enabled"`
	Keep    map[string]int `json:"keep"`
	DryRun  bool           `json:"dry_run"`
	// Confirm is needed if snapshots are going to be deleted.
	Confirm bool `json:"confirm"`
}

// policy checks a request and returns the policy without its ID; class is
// the one an error is about.
func (req policyRequest) policy(dataset string) (pol Policy, class string, err error) {
	if req.Enabled == nil {
		return pol, "", reject(http.StatusBadRequest, httpjson.CodeBadRequest)
	}
	for c := range req.Keep {
		if !slices.Contains(Classes, c) {
			return pol, "", reject(http.StatusBadRequest, CodeUnknownClass)
		}
	}
	for _, c := range Classes {
		if _, ok := req.Keep[c]; !ok {
			return pol, c, reject(http.StatusBadRequest, CodeInvalidKeep)
		}
	}
	pol = Policy{Dataset: dataset, Enabled: *req.Enabled, Keep: Keep{
		Hourly: req.Keep[ClassHourly], Daily: req.Keep[ClassDaily], Weekly: req.Keep[ClassWeekly], Monthly: req.Keep[ClassMonthly]}}
	if code, class := pol.problem(); code != "" {
		return pol, class, reject(http.StatusBadRequest, code)
	}
	return pol, "", nil
}

// handlePut creates or changes a policy. As for the datasets, a request
// without a valid name is not audited, nor is a dry run.
func (p *Policies) handlePut(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("dataset")
	if !validPolicyDataset(name) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidDatasetName)
		return
	}
	var req policyRequest
	if err := decodeBody(r, &req, maxDatasetBody); err != nil {
		writeActionError(w, err)
		return
	}

	p.saveMu.Lock()
	defer p.saveMu.Unlock()
	pol, old, class, preview, err := p.plan(r.Context(), name, req)
	if err == nil && !req.DryRun {
		if len(preview.Delete) > 0 && !req.Confirm {
			err = reject(http.StatusBadRequest, CodeConfirmationRequired)
		} else if serr := p.store(pol, old); serr != nil {
			p.log.Error("cannot write the snapshot policies", "error", serr)
			err = &actionError{status: http.StatusInternalServerError, code: CodePolicySave}
		}
	}
	if !req.DryRun {
		e := p.auditEntry(r, AuditPolicySet, name, err)
		if err == nil {
			e.Change = &audit.Change{New: policyValues(pol)}
			if old != nil {
				e.Change.Old = policyValues(*old)
			}
		}
		p.a.audit.Record(e)
	}
	switch {
	case err != nil:
		writeDatasetError(w, err, &datasetPlan{property: class})
	case req.DryRun:
		httpjson.Write(w, http.StatusOK, preview)
	default:
		p.a.refresh()
		httpjson.Write(w, http.StatusOK, p.statusOf(name))
	}
}

// plan checks a request against the datasets now and works out what retention
// would delete. old is the policy so far, if there is one.
func (p *Policies) plan(ctx context.Context, name string, req policyRequest) (pol Policy, old *Policy, class string, preview PolicyPreview, err error) {
	preview = PolicyPreview{Dataset: name, Delete: []string{}, Blocked: []BlockedSnapshot{}}
	if pol, class, err = req.policy(name); err != nil {
		return
	}
	p.mu.Lock()
	if o := p.findLocked(name); o != nil {
		was := *o
		old, pol.ID = &was, o.ID
	}
	p.mu.Unlock()
	if pol.ID == "" {
		pol.ID = newPolicyID()
	}
	if old != nil && !pol.Enabled {
		return // switching off must always work
	}
	st, set := p.svc.datasetsAndSnapshots(ctx)
	switch {
	case !st.Available:
		err = reject(http.StatusServiceUnavailable, CodeUnavailable)
	case set == nil || set.snapshotErr != nil:
		err = &actionError{status: http.StatusInternalServerError, code: CodeCommandFailed}
	default:
		_, err = filesystem(set, name, CodeDatasetNotFound)
	}
	if err != nil || !pol.Enabled {
		return
	}
	free, blocked := splitBlocked(expired(pol, set.snapshots[name]))
	preview.Delete = append(preview.Delete, snapshotNames(free)...)
	preview.Blocked = append(preview.Blocked, blocked...)
	return
}

// store writes the policies and lets the scheduler look at this one at once.
func (p *Policies) store(pol Policy, old *Policy) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := slices.DeleteFunc(slices.Clone(p.list), func(o Policy) bool { return o.Dataset == pol.Dataset })
	next = append(next, pol)
	sortPolicies(next)
	if err := savePolicyFile(p.path, policyFile{Version: policyVersion, Policies: next}); err != nil {
		return err
	}
	p.list = next
	st := p.states[pol.ID]
	if st == nil {
		st = &policyState{}
		p.states[pol.ID] = st
	}
	if !pol.Enabled {
		st.Missing, st.Blocked, st.Orphaned, st.handled = false, nil, false, nil
		delete(p.pending, pol.ID)
	} else {
		// A class that was just switched on starts with its next slot.
		for _, c := range pol.classes() {
			if old == nil || !slices.Contains(old.classes(), c) {
				st.done(c, currentSlot(c, p.now()))
			}
		}
		p.pending[pol.ID] = true
	}
	p.saveStatesLocked()
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return nil
}

// handleDelete removes a policy. Its snapshots stay and belong to nobody.
func (p *Policies) handleDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("dataset")
	if !ValidDatasetName(name) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidDatasetName)
		return
	}
	p.saveMu.Lock()
	defer p.saveMu.Unlock()
	old, err := p.remove(name)
	e := p.auditEntry(r, AuditPolicyDelete, name, err)
	if err == nil {
		e.Change = &audit.Change{Old: policyValues(old)}
	}
	p.a.audit.Record(e)
	if err != nil {
		writeActionError(w, err)
		return
	}
	p.a.refresh()
	httpjson.Write(w, http.StatusOK, map[string]string{"dataset": name, "result": audit.ResultSuccess})
}

func (p *Policies) remove(name string) (Policy, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	o := p.findLocked(name)
	if o == nil {
		return Policy{}, reject(http.StatusNotFound, CodePolicyNotFound)
	}
	old := *o
	next := slices.DeleteFunc(slices.Clone(p.list), func(o Policy) bool { return o.ID == old.ID })
	if err := savePolicyFile(p.path, policyFile{Version: policyVersion, Policies: next}); err != nil {
		p.log.Error("cannot write the snapshot policies", "error", err)
		return old, &actionError{status: http.StatusInternalServerError, code: CodePolicySave}
	}
	p.list = next
	delete(p.states, old.ID)
	delete(p.pending, old.ID)
	p.saveStatesLocked()
	return old, nil
}

func policyValues(p Policy) map[string]any {
	return map[string]any{"enabled": p.Enabled, "keep": p.Keep}
}

func (p *Policies) auditEntry(r *http.Request, action, dataset string, err error) audit.Entry {
	user, ip := p.a.identify(r)
	var ae *actionError
	return audit.Entry{User: user, SourceIP: ip, Action: action, Target: dataset, Err: err, Refused: errors.As(err, &ae) && ae.refused}
}
