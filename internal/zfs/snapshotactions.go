// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
)

// Write actions on snapshots:
//
//	POST /api/snapshots/create    {"dataset", "name"}; in a dry run, the name may be missing
//	POST /api/snapshots/destroy   {"snapshot"}; typed confirmation
//	POST /api/snapshots/rollback  {"snapshot"}; typed confirmation
//
// They run like the actions on datasets (serveDataset): the same checks of the
// pool, the same lock, a preview with "dry_run". zfs never gets -r, -R, -f or
// -d, so it refuses by itself, too, what would affect anything else.

// snapshotTimeout bounds each zfs command; shorter in tests.
var snapshotTimeout = ActionTimeout

// Audit actions.
const (
	AuditSnapshotCreate   = "zfs.snapshot.create"
	AuditSnapshotDestroy  = "zfs.snapshot.destroy"
	AuditSnapshotRollback = "zfs.snapshot.rollback"
)

// Error codes of the snapshot endpoints, besides those of the datasets.
const (
	CodeInvalidSnapshotName = "invalid_snapshot_name"
	// CodeSnapshotNameReserved: the name is one of an automatic snapshot.
	CodeSnapshotNameReserved = "snapshot_name_reserved"
	CodeSnapshotExists       = "snapshot_exists"
	CodeSnapshotNotFound     = "snapshot_not_found"
	CodeSnapshotHasHolds     = "snapshot_has_holds"
	CodeSnapshotHasClones    = "snapshot_has_clones"
	CodeSnapshotNotNewest    = "snapshot_not_newest"
	// CodeNewerBookmarks: zfs rolls back beyond a bookmark only with -r.
	CodeNewerBookmarks = "newer_bookmarks"
)

var snapshotActions = map[string]datasetAction{
	"create":   {AuditSnapshotCreate, ConfirmSimple, (*Actions).planSnapshotCreate, &snapshotTimeout, mapSnapshotError, false, false},
	"destroy":  {AuditSnapshotDestroy, ConfirmTyped, (*Actions).planSnapshotDestroy, &snapshotTimeout, mapSnapshotError, false, false},
	"rollback": {AuditSnapshotRollback, ConfirmTyped, (*Actions).planSnapshotRollback, &snapshotTimeout, mapSnapshotError, false, false},
}

// ValidSnapshotName reports whether a snapshot with this full name
// (dataset@name) may be created, destroyed or rolled back to. zfs would take
// "a@b,c" and "a@b%c" for several snapshots; neither passes.
func ValidSnapshotName(full string) bool {
	dataset, name, ok := strings.Cut(full, "@")
	return ok && len(full) <= MaxDatasetNameLen && ValidDatasetName(dataset) &&
		name != "" && name[0] != '-' && strings.IndexFunc(name, func(r rune) bool { return !datasetRune(r) }) < 0
}

// suggestedSnapshotName is the name a new snapshot gets unless the user
// chooses another one: the local time of the server.
func suggestedSnapshotName(now time.Time) string {
	return "manual-" + now.Local().Format("20060102-150405")
}

type snapshotRequest struct {
	// Dataset and Name for a new snapshot, the full name otherwise.
	Dataset  string `json:"dataset"`
	Name     string `json:"name"`
	Snapshot string `json:"snapshot"`

	confirmation
}

// SnapshotPreview is the answer to a dry run.
type SnapshotPreview struct {
	Snapshot string   `json:"snapshot"`
	Confirm  string   `json:"confirm"`
	Commands []string `json:"commands"`
	// Creation is when an existing snapshot was made.
	Creation *time.Time `json:"creation,omitempty"`
}

// SnapshotResult is the answer after success.
type SnapshotResult struct {
	Snapshot string   `json:"snapshot"`
	Commands []string `json:"commands"`
	Result   string   `json:"result"`
	Warning  string   `json:"warning,omitempty"`
}

func (a *Actions) snapshotRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/snapshots/{action}", a.HandleSnapshotAction)
}

// HandleSnapshotAction serves the three endpoints. As for the datasets, a
// request without a valid name is not audited, nor is a dry run.
func (a *Actions) HandleSnapshotAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("action")
	act, ok := snapshotActions[id]
	if !ok {
		httpjson.Error(w, http.StatusNotFound, CodeUnknownAction)
		return
	}
	var req snapshotRequest
	if err := decodeBody(r, &req, maxDatasetBody); err != nil {
		writeActionError(w, err)
		return
	}
	p := &datasetPlan{name: req.Snapshot}
	if id == "create" {
		if req.Name == "" && req.DryRun {
			req.Name = suggestedSnapshotName(a.svc.now())
		}
		p.name = req.Dataset + "@" + req.Name
	}
	if mixed := req.Snapshot != "" && req.Dataset+req.Name != ""; mixed || !ValidSnapshotName(p.name) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidSnapshotName)
		return
	}
	check := func() error {
		if id == "create" && strings.HasPrefix(req.Name, autoPrefix) {
			return reject(http.StatusBadRequest, CodeSnapshotNameReserved)
		}
		return nil
	}
	a.serveDataset(w, r, act, p, req.confirmation, check,
		func() any {
			v := SnapshotPreview{Snapshot: p.name, Confirm: act.confirm, Commands: a.previews(p)}
			if p.snapshot != nil {
				v.Creation = &p.snapshot.Creation
			}
			return v
		}, func(warning string) any {
			return SnapshotResult{Snapshot: p.name, Commands: a.previews(p), Result: audit.ResultSuccess, Warning: warning}
		})
}

// planSnapshot checks what all three actions need: a file system and the list
// of its snapshots.
func (a *Actions) planSnapshot(p *datasetPlan, set *datasetSet) (dataset string, err error) {
	dataset, _, _ = strings.Cut(p.name, "@")
	if _, err := filesystem(set, dataset, CodeDatasetNotFound); err != nil {
		return "", err
	}
	if err := a.snapshotsKnown(set); err != nil {
		return "", err
	}
	p.snapshot = set.findSnapshot(p.name)
	return dataset, nil
}

func (a *Actions) planSnapshotCreate(_ context.Context, p *datasetPlan, set *datasetSet) error {
	if _, err := a.planSnapshot(p, set); err != nil {
		return err
	}
	if p.snapshot != nil {
		return reject(http.StatusConflict, CodeSnapshotExists)
	}
	p.commands = [][]string{{"snapshot", p.name}}
	return nil
}

func (a *Actions) planSnapshotDestroy(_ context.Context, p *datasetPlan, set *datasetSet) error {
	if _, err := a.planSnapshot(p, set); err != nil {
		return err
	}
	refuse := func(code, message string) error {
		return &actionError{status: http.StatusConflict, code: code, message: message, refused: true}
	}
	switch s := p.snapshot; {
	case s == nil:
		return reject(http.StatusNotFound, CodeSnapshotNotFound)
	case s.Holds > 0:
		return refuse(CodeSnapshotHasHolds, fmt.Sprintf("holds: %d", s.Holds))
	case len(s.Clones) > 0:
		return refuse(CodeSnapshotHasClones, someNames(s.Clones))
	}
	p.commands = [][]string{{"destroy", p.name}}
	return nil
}

// planSnapshotRollback allows only the newest snapshot. Right before the
// command this runs under the lock of the pool; should a snapshot appear
// between this and the command, zfs refuses, because it does not get -r.
func (a *Actions) planSnapshotRollback(ctx context.Context, p *datasetPlan, set *datasetSet) error {
	dataset, err := a.planSnapshot(p, set)
	if err != nil {
		return err
	}
	if p.snapshot == nil {
		return reject(http.StatusNotFound, CodeSnapshotNotFound)
	}
	if !p.snapshot.Newest {
		return &actionError{status: http.StatusConflict, code: CodeSnapshotNotNewest, refused: true,
			message: someNames(snapshotNames(set.newerThan(p.snapshot)))}
	}
	if err := a.checkDatasetGuard(ctx, dataset, false); err != nil {
		return err
	}
	p.commands = [][]string{{"rollback", p.name}}
	return nil
}

// newerThan returns the snapshots of the same dataset that are not older.
func (s *datasetSet) newerThan(than *Snapshot) []Snapshot {
	var out []Snapshot
	for _, o := range s.snapshots[than.Dataset] {
		if o.CreateTXG >= than.CreateTXG && o.Name != than.Name {
			out = append(out, o)
		}
	}
	return out
}

// snapshotErrors maps messages of zfs about snapshots (as zfsErrors), tried
// before those about datasets.
var snapshotErrors = []errorMatch{
	{"dataset already exists", http.StatusConflict, CodeSnapshotExists},
	{"could not find any snapshots to destroy", http.StatusNotFound, CodeSnapshotNotFound},
	{"dataset does not exist", http.StatusNotFound, CodeSnapshotNotFound},
	{"snapshot has dependent clones", http.StatusConflict, CodeSnapshotHasClones},
	{"it's being held", http.StatusConflict, CodeSnapshotHasHolds},
	{"more recent snapshots or bookmarks exist", http.StatusConflict, CodeNewerBookmarks},
}

func mapSnapshotError(err error) *actionError {
	var ce *CommandError
	if errors.As(err, &ce) {
		msg := commandReason(err)
		// Without an "@", it is the dataset that does not exist.
		datasetGone := strings.Contains(msg, "dataset does not exist") && !strings.Contains(msg, "@")
		if ae := matchError(ce, snapshotErrors, msg); ae != nil && !datasetGone {
			return ae
		}
	}
	return mapZfsError(err)
}
