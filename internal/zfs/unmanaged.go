// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
)

// Unmanaged automatic snapshots of a file system: those that another policy
// made than its current one, e.g. one that was removed.
//
//	POST /api/snapshots/adopt              {"dataset", "snapshots", "policy", "delete"}; the current policy takes them over
//	POST /api/snapshots/destroy-unmanaged  {"dataset", "snapshots"}; typed confirmation with the name of the dataset
//
// A dry run needs only the dataset and lists what is there. The request for
// the action itself names what the user saw, and nothing else is touched.
// Everything is checked again under the lock of the pool; a snapshot for which
// that fails is skipped, and the answer says why. zfs gets one full name per
// command and never -r, -R, -f or -d.

// maxUnmanagedBody is enough for all the snapshots a policy can have.
const maxUnmanagedBody = 2 << 20

// AuditSnapshotAdopt is recorded per snapshot and once for the request, as is
// AuditSnapshotDestroy here.
const AuditSnapshotAdopt = "zfs.snapshot.adopt"

// Error codes of these endpoints, besides those of the snapshots.
const (
	// CodePolicyDisabled: only an active policy takes snapshots over.
	CodePolicyDisabled = "policy_disabled"
	CodeNoSnapshots    = "no_snapshots_selected"
	// CodePreviewOutdated: more would be deleted than the user confirmed.
	CodePreviewOutdated = "preview_outdated"

	// Reasons to skip a snapshot.
	CodePolicyChanged    = "policy_changed"
	CodeNotUnmanaged     = "snapshot_not_unmanaged"
	CodeClassesInvalid   = "snapshot_classes_invalid"
	CodeNotAttempted     = "snapshot_not_attempted"
	codeSomeFailed       = "some_snapshots_failed" // audit log only
	codeNothingWasDone   = "nothing_done"          // audit log only
	ResultPartly         = "partly"
	maxUnmanagedFailures = maxFailures
)

// unmanagedBy reports whether a snapshot is automatic (see markAutomatic), but
// not from the current policy of its dataset; pol is nil if there is none.
func (s *Snapshot) unmanagedBy(pol *Policy) bool {
	return s.Automatic && ValidSnapshotName(s.Name) && (pol == nil || s.Policy != pol.ID)
}

type unmanagedRequest struct {
	Dataset   string   `json:"dataset"`
	Snapshots []string `json:"snapshots"`
	// Policy and Delete are from the preview of adopt: the policy has to be
	// the same still, and retention must not delete any other snapshot.
	Policy *Policy  `json:"policy"`
	Delete []string `json:"delete"`

	confirmation
}

// AdoptPreview is the answer to a dry run of adopt.
type AdoptPreview struct {
	Dataset string `json:"dataset"`
	Policy  Policy `json:"policy"`
	// Adopt are the snapshots to take over, newest first; Refused those that
	// cannot be.
	Adopt    []string          `json:"adopt"`
	Refused  []BlockedSnapshot `json:"refused"`
	Commands []string          `json:"commands"`
	// Delete and Blocked are as in PolicyPreview, with those taken over.
	Delete  []string          `json:"delete"`
	Blocked []BlockedSnapshot `json:"blocked"`
}

// UnmanagedSnapshot is one in the preview of destroy-unmanaged.
type UnmanagedSnapshot struct {
	Snapshot string    `json:"snapshot"`
	Creation time.Time `json:"creation"`
	Used     *uint64   `json:"used"`
	Command  string    `json:"command"`
	// Code says why it cannot be destroyed now.
	Code string `json:"code,omitempty"`
}

// UnmanagedPreview is the answer to a dry run of destroy-unmanaged.
type UnmanagedPreview struct {
	Dataset   string              `json:"dataset"`
	Confirm   string              `json:"confirm"`
	Snapshots []UnmanagedSnapshot `json:"snapshots"`
}

// UnmanagedResult is the answer after an action that was started. Result is
// "success" if all snapshots are done, otherwise "partly".
type UnmanagedResult struct {
	Dataset string   `json:"dataset"`
	Result  string   `json:"result"`
	Done    []string `json:"done"`
	// Skipped are refused ones, Failed those zfs had a problem with.
	Skipped []BlockedSnapshot `json:"skipped"`
	Failed  []BlockedSnapshot `json:"failed"`
}

// find returns the current policy of a dataset, or nil.
func (p *Policies) find(dataset string) *Policy {
	p.mu.Lock()
	defer p.mu.Unlock()
	if o := p.findLocked(dataset); o != nil {
		pol := *o
		return &pol
	}
	return nil
}

// active is find for a policy that can take snapshots over.
func (p *Policies) active(dataset string) (*Policy, error) {
	switch pol := p.find(dataset); {
	case pol == nil:
		return nil, reject(http.StatusNotFound, CodePolicyNotFound)
	case !pol.Enabled:
		return nil, reject(http.StatusConflict, CodePolicyDisabled)
	default:
		return pol, nil
	}
}

// unmanagedSnapshots reads the snapshots of a file system of a writable pool
// now, newest first.
func (p *Policies) unmanagedSnapshots(ctx context.Context, dataset string) ([]Snapshot, error) {
	pool, _, _ := strings.Cut(dataset, "/")
	set, err := p.a.writableDatasets(ctx, pool)
	if err != nil {
		return nil, err
	}
	if _, err := filesystem(set, dataset, CodeDatasetNotFound); err != nil {
		return nil, err
	}
	if err := p.a.snapshotsKnown(set); err != nil {
		return nil, err
	}
	return set.snapshots[dataset], nil
}

// planAdopt works out what happens if a policy takes over the snapshots for
// which chosen is true.
func planAdopt(pol Policy, snaps []Snapshot, chosen func(Snapshot) bool) AdoptPreview {
	v := AdoptPreview{Dataset: pol.Dataset, Policy: pol, Adopt: []string{}, Refused: []BlockedSnapshot{}, Commands: []string{}}
	after := slices.Clone(snaps)
	for i := range after {
		switch s := &after[i]; {
		case !s.unmanagedBy(&pol) || !chosen(*s):
		case len(s.Classes) == 0:
			v.Refused = append(v.Refused, BlockedSnapshot{Snapshot: s.Name, Code: CodeClassesInvalid})
		default:
			s.Policy = pol.ID
			v.Adopt = append(v.Adopt, s.Name)
		}
	}
	free, blocked := splitBlocked(expired(pol, after))
	v.Delete, v.Blocked = snapshotNames(free), append([]BlockedSnapshot{}, blocked...)
	return v
}

func adoptArgs(pol Policy, snapshot string) []string {
	return []string{"set", autoProp + "=" + pol.ID, snapshot}
}

func (p *Policies) handleAdopt(w http.ResponseWriter, r *http.Request) {
	p.serveUnmanaged(w, r, AuditSnapshotAdopt, func(ctx context.Context, req unmanagedRequest) (any, error) {
		pol, err := p.active(req.Dataset)
		if err != nil {
			return nil, err
		}
		snaps, err := p.unmanagedSnapshots(ctx, req.Dataset)
		if err != nil {
			return nil, err
		}
		v := planAdopt(*pol, snaps, func(Snapshot) bool { return true })
		for _, n := range v.Adopt {
			v.Commands = append(v.Commands, preview(p.svc.zfsPath, adoptArgs(*pol, n)))
		}
		return v, nil
	}, p.adopt)
}

func (p *Policies) handleDestroyUnmanaged(w http.ResponseWriter, r *http.Request) {
	p.serveUnmanaged(w, r, AuditSnapshotDestroy, func(ctx context.Context, req unmanagedRequest) (any, error) {
		snaps, err := p.unmanagedSnapshots(ctx, req.Dataset)
		if err != nil {
			return nil, err
		}
		v := UnmanagedPreview{Dataset: req.Dataset, Confirm: ConfirmTyped, Snapshots: []UnmanagedSnapshot{}}
		pol := p.find(req.Dataset)
		for _, s := range snaps {
			if !s.unmanagedBy(pol) {
				continue
			}
			u := UnmanagedSnapshot{Snapshot: s.Name, Creation: s.Creation, Used: s.Used, Command: preview(p.svc.zfsPath, []string{"destroy", s.Name})}
			if _, blocked := splitBlocked([]Snapshot{s}); len(blocked) > 0 {
				u.Code = blocked[0].Code
			}
			v.Snapshots = append(v.Snapshots, u)
		}
		return v, nil
	}, p.destroyUnmanaged)
}

// serveUnmanaged answers a request. As for the other actions, one without a
// valid name is not audited, nor is a dry run.
func (p *Policies) serveUnmanaged(w http.ResponseWriter, r *http.Request, action string,
	show func(context.Context, unmanagedRequest) (any, error), run func(*unmanagedRun) error) {
	var req unmanagedRequest
	if err := decodeBody(r, &req, maxUnmanagedBody); err != nil {
		writeActionError(w, err)
		return
	}
	if !ValidDatasetName(req.Dataset) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidDatasetName)
		return
	}
	if req.DryRun {
		v, err := show(r.Context(), req)
		if err != nil {
			writeActionError(w, err)
			return
		}
		httpjson.Write(w, http.StatusOK, v)
		return
	}

	user, ip := p.a.identify(r)
	u := &unmanagedRun{p: p, req: req, action: action, entry: audit.Entry{User: user, SourceIP: ip, Action: action},
		result: UnmanagedResult{Dataset: req.Dataset, Result: audit.ResultSuccess, Done: []string{}, Skipped: []BlockedSnapshot{}, Failed: []BlockedSnapshot{}}}
	err := u.locked(r.Context(), run)
	u.summary(err)
	if err != nil {
		writeActionError(w, err)
		return
	}
	if len(u.result.Done) < len(req.Snapshots) {
		u.result.Result = ResultPartly
	}
	httpjson.Write(w, http.StatusOK, u.result)
}

// check checks what does not depend on the system.
func (req unmanagedRequest) check(action string) error {
	level := ConfirmTyped
	if action == AuditSnapshotAdopt {
		level = ConfirmSimple
		if req.Policy == nil {
			return reject(http.StatusBadRequest, httpjson.CodeBadRequest)
		}
	}
	if len(req.Snapshots) == 0 {
		return reject(http.StatusBadRequest, CodeNoSnapshots)
	}
	seen := map[string]bool{}
	for _, n := range req.Snapshots {
		if !ValidSnapshotName(n) || !strings.HasPrefix(n, req.Dataset+"@") || seen[n] {
			return reject(http.StatusBadRequest, CodeInvalidSnapshotName)
		}
		seen[n] = true
	}
	return checkConfirmation(level, actionRequest{Confirm: req.Confirm, ConfirmName: req.ConfirmName}, req.Dataset)
}

// unmanagedRun is an action that runs.
type unmanagedRun struct {
	p      *Policies
	req    unmanagedRequest
	action string
	entry  audit.Entry
	result UnmanagedResult

	base  context.Context
	lock  *handover
	snaps []Snapshot // of the dataset, read under the lock
}

// locked runs the action under the lock of the pool.
func (u *unmanagedRun) locked(ctx context.Context, run func(*unmanagedRun) error) error {
	a := u.p.a
	if err := u.req.check(u.action); err != nil {
		return err
	}
	pool, _, _ := strings.Cut(u.req.Dataset, "/")
	if !a.lock(pool) {
		return reject(http.StatusConflict, CodeActionInProgress)
	}
	u.lock = &handover{unlock: func() { a.unlock(pool) }}
	defer u.lock.release()

	// The client may go away; the commands still run to their end.
	u.base = context.WithoutCancel(ctx)
	read, cancel := context.WithTimeout(u.base, 2*DefaultTimeout)
	defer cancel()
	var err error
	if u.snaps, err = u.p.unmanagedSnapshots(read, u.req.Dataset); err != nil {
		return err
	}
	defer a.refresh()
	return run(u)
}

func (p *Policies) adopt(u *unmanagedRun) error {
	pol, err := p.active(u.req.Dataset)
	if err != nil {
		return err
	}
	if *pol != *u.req.Policy {
		return reject(http.StatusConflict, CodePolicyChanged)
	}
	// Should one of them not be taken over after all, retention deletes less,
	// never anything else: every snapshot only ranks higher then.
	plan := planAdopt(*pol, u.snaps, func(s Snapshot) bool { return slices.Contains(u.req.Snapshots, s.Name) })
	for _, n := range plan.Delete {
		if !slices.Contains(u.req.Delete, n) {
			return reject(http.StatusConflict, CodePreviewOutdated)
		}
	}
	u.each(func(s Snapshot) (args []string, change *audit.Change, code string) {
		switch {
		case !p.current(*pol):
			code = CodePolicyChanged
		case !s.unmanagedBy(pol):
			code = CodeNotUnmanaged
		case len(s.Classes) == 0:
			code = CodeClassesInvalid
		}
		return adoptArgs(*pol, s.Name), &audit.Change{Old: s.Policy, New: pol.ID}, code
	})
	// The scheduler deletes what is not kept, as after saving a policy.
	p.mu.Lock()
	if now := p.findLocked(pol.Dataset); now != nil && *now == *pol {
		p.pending[pol.ID] = true
	}
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return nil
}

func (p *Policies) destroyUnmanaged(u *unmanagedRun) error {
	u.each(func(s Snapshot) ([]string, *audit.Change, string) {
		code := ""
		if !s.unmanagedBy(p.find(s.Dataset)) {
			code = CodeNotUnmanaged
		} else if _, blocked := splitBlocked([]Snapshot{s}); len(blocked) > 0 {
			code = blocked[0].Code
		}
		return []string{"destroy", s.Name}, nil, code
	})
	return nil
}

// each runs one command per snapshot of the request, in its order. plan is
// called right before and returns the arguments, or the reason to skip it.
func (u *unmanagedRun) each(plan func(Snapshot) (args []string, change *audit.Change, code string)) {
	byName := map[string]Snapshot{}
	for _, s := range u.snaps {
		byName[s.Name] = s
	}
	for _, name := range u.req.Snapshots {
		s, exists := byName[name]
		var args []string
		var change *audit.Change
		code := CodeSnapshotNotFound
		if u.lock.stuck() || len(u.result.Failed) >= maxUnmanagedFailures {
			code = CodeNotAttempted
		} else if exists {
			args, change, code = plan(s)
		}
		var err *actionError
		if code != "" {
			err = reject(http.StatusConflict, code)
		} else {
			u.lock.running()
			_, rerr := u.p.a.executeProgram(u.base, u.p.svc.zfsPath, u.action, slog.String("dataset", name), args, snapshotTimeout, mapSnapshotError, u.lock.ended)
			if rerr != nil {
				err = mapSnapshotError(rerr)
			}
		}
		e := u.entry
		e.Target = name
		switch {
		case err == nil:
			e.Change = change
			u.result.Done = append(u.result.Done, name)
		case err.refused:
			e.Err, e.Refused = err, true
			u.result.Skipped = append(u.result.Skipped, BlockedSnapshot{Snapshot: name, Code: err.code, Message: err.message})
		default:
			e.Err = err
			u.result.Failed = append(u.result.Failed, BlockedSnapshot{Snapshot: name, Code: err.code, Message: err.message})
		}
		u.p.a.audit.Record(e)
	}
}

// summary records the request as a whole; err is why it did not start.
func (u *unmanagedRun) summary(err error) {
	e := u.entry
	e.Target = u.req.Dataset
	res := u.result
	if err != nil {
		var ae *actionError
		e.Err, e.Refused = err, errors.As(err, &ae) && ae.refused
	} else {
		e.Details = []slog.Attr{slog.Int("done", len(res.Done)), slog.Int("skipped", len(res.Skipped)), slog.Int("failed", len(res.Failed))}
		switch {
		case len(res.Failed) > 0:
			e.Err = errors.New(codeSomeFailed)
		case len(res.Done) == 0:
			e.Err, e.Refused = errors.New(codeNothingWasDone), true
		}
	}
	u.p.a.audit.Record(e)
}
