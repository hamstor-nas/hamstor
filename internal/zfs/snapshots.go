// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/httpjson"
)

// Reading snapshots: one `zfs list` with fixed arguments for all of them,
// together with the datasets (readDatasets).

var snapshotArgs = []string{"list", "-j", "-p", "-t", "snapshot", "-o", "name,used,referenced,creation,userrefs,clones," + autoProp + "," + autoClassesProp}

// The marks of automatic snapshots: a user property with the ID of the policy
// and one with the classes, both set when the snapshot is created. The name
// starts with a prefix, too.
const (
	autoPrefix      = "hamstor-auto-"
	autoProp        = "org.hamstor:auto"
	autoClassesProp = "org.hamstor:auto-classes"
)

// Snapshot is a snapshot in the list.
type Snapshot struct {
	Name    string `json:"name"` // in full: dataset@name
	Dataset string `json:"dataset"`
	Pool    string `json:"pool"`

	Creation time.Time `json:"creation"`
	// CreateTXG is the transaction it was created in. It gives the order
	// within a pool; the creation time depends on the clock.
	CreateTXG uint64 `json:"createtxg"`
	// Sizes in bytes; null if zfs did not report them.
	Used       *uint64 `json:"used"`
	Referenced *uint64 `json:"referenced"`
	// Holds is the number of holds, Clones the datasets made from it. Both
	// keep it from being destroyed.
	Holds  uint64   `json:"holds"`
	Clones []string `json:"clones"`
	// Newest: the last one of its dataset, the only one to roll back to.
	Newest bool `json:"newest"`
	// Automatic: hamstor made it for a policy (see markAutomatic). Policy is
	// the ID of that one; Classes are empty if they are not known.
	Automatic bool     `json:"automatic"`
	Classes   []string `json:"classes"`
	Policy    string   `json:"policy,omitempty"`
}

// parseSnapshots reads the output of snapshotArgs: the snapshots per dataset,
// newest first. Those of datasets that are not shown are left out.
func parseSnapshots(data []byte) (map[string][]Snapshot, error) {
	raw, err := decodeDatasets(data)
	if err != nil {
		return nil, err
	}
	out := map[string][]Snapshot{}
	for key, j := range raw {
		if j.Name == "" {
			j.Name = key
		}
		dataset, name, ok := strings.Cut(j.Name, "@")
		if !ok || name == "" || !listedDatasetName(dataset) {
			continue
		}
		s, err := convertSnapshot(j, dataset)
		if err != nil {
			return nil, fmt.Errorf("snapshot %s: %w", cleanText(j.Name), err)
		}
		out[dataset] = append(out[dataset], s)
	}
	for _, snaps := range out {
		slices.SortFunc(snaps, func(a, b Snapshot) int {
			return cmp.Or(cmp.Compare(b.CreateTXG, a.CreateTXG), cmp.Compare(a.Name, b.Name))
		})
		// ZFS never creates two snapshots of a dataset in one transaction. If
		// it looks like that, none of them counts as the newest.
		snaps[0].Newest = len(snaps) == 1 || snaps[0].CreateTXG > snaps[1].CreateTXG
	}
	return out, nil
}

func convertSnapshot(j datasetJSON, dataset string) (Snapshot, error) {
	s := Snapshot{Name: cleanText(j.Name), Dataset: dataset, Clones: []string{}, Classes: []string{}}
	s.Pool, _, _ = strings.Cut(dataset, "/")
	number := func(what, v string) (uint64, error) {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", what, errInexact)
		}
		return n, nil
	}
	var err error
	// The actions depend on these two and on the clones.
	if s.CreateTXG, err = number("createtxg", j.CreateTXG); err != nil {
		return s, err
	}
	if s.Holds, err = number("userrefs", j.Properties["userrefs"].Value); err != nil {
		return s, err
	}
	created, err := number("creation", j.Properties["creation"].Value)
	if err != nil {
		return s, err
	}
	s.Creation = time.Unix(int64(created), 0).UTC()
	for name, to := range map[string]**uint64{"used": &s.Used, "referenced": &s.Referenced} {
		if v := j.Properties[name].Value; v != "" && v != "-" {
			n, err := number(name, v)
			if err != nil {
				return s, err
			}
			*to = &n
		}
	}
	clones, ok := j.Properties["clones"]
	if !ok {
		return s, errors.New(`no property "clones"`)
	}
	for _, c := range strings.Split(clones.Value, ",") {
		if c != "" && c != "-" {
			s.Clones = append(s.Clones, cleanText(c))
		}
	}
	s.markAutomatic(j)
	return s, nil
}

// markAutomatic recognizes an automatic snapshot: the name has the prefix and
// the property was set on this very snapshot. Snapshots inherit the properties
// of their dataset, and those of a received one come from another system;
// neither counts. Retention depends on this.
//
// For a property that is not set, zfs reports "-" with the source of the
// column before it (OpenZFS 2.3.9), so the source alone says nothing.
func (s *Snapshot) markAutomatic(j datasetJSON) {
	local := func(name string) string {
		p := j.Properties[name]
		if p.Value == "-" || propertySource(p.Source.Type) != SourceLocal {
			return ""
		}
		return cleanText(p.Value)
	}
	_, name, _ := strings.Cut(j.Name, "@")
	policy := local(autoProp)
	if !strings.HasPrefix(name, autoPrefix) || policy == "" {
		return
	}
	s.Automatic, s.Policy = true, policy
	if c := parseClasses(local(autoClassesProp)); c != nil {
		s.Classes = c
	}
}

// snapshotRev is the revision of the snapshots of a dataset.
func snapshotRev(snaps []Snapshot) string {
	h := fnv.New64a()
	_ = json.NewEncoder(h).Encode(snaps)
	return strconv.FormatUint(h.Sum64(), 16)
}

// findSnapshot returns a snapshot by its full name.
func (s *datasetSet) findSnapshot(name string) *Snapshot {
	dataset, _, _ := strings.Cut(name, "@")
	for i := range s.snapshots[dataset] {
		if s.snapshots[dataset][i].Name == name {
			return &s.snapshots[dataset][i]
		}
	}
	return nil
}

func snapshotNames(snaps []Snapshot) []string {
	names := make([]string, 0, len(snaps))
	for _, s := range snaps {
		names = append(names, s.Name)
	}
	return names
}

// SnapshotList is the answer of GET /api/snapshots.
type SnapshotList struct {
	Snapshots []Snapshot `json:"snapshots"`
}

// HandleSnapshots serves GET /api/snapshots: the snapshots of all datasets in
// the order of the datasets, newest first for each. With ?dataset=, only those
// of that one; the name is only compared with the list. An open page loads
// them again when snapshot_rev of a dataset changes: with many snapshots, the
// list is too long for the live event.
func (s *Service) HandleSnapshots(w http.ResponseWriter, r *http.Request) {
	only := ""
	if q := r.URL.Query(); q.Has("dataset") {
		if only = q.Get("dataset"); !listedDatasetName(only) {
			httpjson.Error(w, http.StatusBadRequest, CodeInvalidDatasetName)
			return
		}
	}
	st, set := s.datasetsAndSnapshots(r.Context())
	if !writeUnread(w, st.Available, st.Reason, st.Error) {
		return
	}
	if set.snapshotErr != nil {
		httpjson.Error(w, http.StatusInternalServerError, CodeCommandFailed)
		return
	}
	if only != "" && set.find(only) == nil {
		httpjson.Error(w, http.StatusNotFound, CodeDatasetNotFound)
		return
	}
	list := SnapshotList{Snapshots: []Snapshot{}}
	for _, d := range set.list {
		if only == "" || d.Name == only {
			list.Snapshots = append(list.Snapshots, set.snapshots[d.Name]...)
		}
	}
	httpjson.Write(w, http.StatusOK, list)
}
