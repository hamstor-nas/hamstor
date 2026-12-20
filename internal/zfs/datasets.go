// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/httpjson"
)

// Reading datasets: one `zfs get` with the curated properties of all file
// systems and volumes, and one `zfs list` of the snapshots (snapshots.go).
// Both have fixed arguments; a single dataset is picked from the full answer.

// ZfsPath is the zfs program.
const ZfsPath = "/usr/sbin/zfs"

// Types of a dataset. Snapshots and bookmarks are not listed.
const (
	TypeFilesystem = "filesystem"
	TypeVolume     = "volume"
)

// Sources of a property value.
const (
	SourceNone      = "none" // not a setting, e.g. the space used
	SourceLocal     = "local"
	SourceInherited = "inherited"
	SourceDefault   = "default"
	SourceReceived  = "received"
	SourceTemporary = "temporary" // a mount option
	SourceUnknown   = "unknown"
)

// shownProps are the curated properties in the order of the detail view.
// Nothing else is read or shown; see datasetProps for those that can be set.
var shownProps = []string{
	"mountpoint", "canmount", "compression", "quota", "reservation", "refquota", "refreservation", "recordsize",
	"atime", "readonly", "acltype", "xattr", "dnodesize", "sync", "copies", "encryption", "keystatus",
}

// statProps are read for the list, besides shownProps.
var statProps = []string{"used", "available", "referenced", "usedbysnapshots", "mounted", "volsize"}

var datasetArgs = []string{"get", "-j", "-p", "-t", "filesystem,volume", strings.Join(append(slices.Clone(statProps), shownProps...), ",")}

// Property is a property with its value and where that comes from. Sizes are
// bytes as a decimal number; a quota or reservation that is not set is "none".
type Property struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Source string `json:"source"`
	// From is the dataset an inherited value comes from.
	From string `json:"from,omitempty"`
}

// Dataset is a file system or volume in the list.
type Dataset struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Pool string `json:"pool"`

	// Sizes in bytes; null if zfs did not report them.
	Used            *uint64 `json:"used"`
	Available       *uint64 `json:"available"`
	Referenced      *uint64 `json:"referenced"`
	UsedBySnapshots *uint64 `json:"used_by_snapshots"`
	VolSize         *uint64 `json:"volsize,omitempty"`
	// Snapshots is the number of snapshots; null if they could not be read.
	Snapshots *uint64 `json:"snapshots"`
	// SnapshotRev changes with anything that is shown about the snapshots,
	// so that an open list knows when to load them again.
	SnapshotRev string `json:"snapshot_rev"`

	// Mountpoint is a path, "none", "legacy", or "" for a volume.
	Mountpoint  string `json:"mountpoint"`
	Mounted     bool   `json:"mounted"`
	Compression string `json:"compression"`
	Quota       string `json:"quota"` // bytes or "none"
	ReadOnly    bool   `json:"read_only"`
	Encrypted   bool   `json:"encrypted"`
	// KeyLoaded is false for an encrypted dataset that is locked.
	KeyLoaded bool `json:"key_loaded"`

	// Rev changes with any of the properties, so that an open detail view
	// knows when to load them again.
	Rev string `json:"rev"`

	props []Property
}

// prop returns a property; the zero value if the dataset does not have it.
func (d *Dataset) prop(name string) Property {
	for _, p := range d.props {
		if p.Name == name {
			return p
		}
	}
	return Property{Name: name}
}

// DatasetDetail is a dataset with its curated properties.
type DatasetDetail struct {
	Dataset
	Properties []Property `json:"properties"`
}

// DatasetStatus is the answer of GET /api/datasets and the live event
// "datasets".
type DatasetStatus struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	// Error is set if reading failed; the datasets are then the last result,
	// read at StaleSince, or empty.
	Error      string     `json:"error,omitempty"`
	StaleSince *time.Time `json:"stale_since,omitempty"`
	Datasets   []Dataset  `json:"datasets"`
}

// datasetSet is a fresh reading.
type datasetSet struct {
	list []Dataset
	// hidden are names that are not shown because they do not follow the
	// rules, e.g. "tank/a/%recv" during a receive.
	hidden []string
	// snapshots maps a dataset to its snapshots, newest first. Only with
	// snapshotErr nil.
	snapshots   map[string][]Snapshot
	snapshotErr error
}

func (s *datasetSet) find(name string) *Dataset {
	for i := range s.list {
		if s.list[i].Name == name {
			return &s.list[i]
		}
	}
	return nil
}

// below returns the names of everything below a dataset.
func (s *datasetSet) below(name string) []string {
	var out []string
	for _, d := range s.list {
		if strings.HasPrefix(d.Name, name+"/") {
			out = append(out, d.Name)
		}
	}
	for _, n := range s.hidden {
		if strings.HasPrefix(n, name+"/") {
			out = append(out, cleanText(n))
		}
	}
	return out
}

// listedDatasetName reports whether an existing dataset is shown: a valid pool
// name and components of the characters ZFS allows, including spaces. New
// datasets and those that are changed follow ValidDatasetName.
func listedDatasetName(name string) bool {
	pool, rest, nested := strings.Cut(name, "/")
	if !ValidPoolName(pool) || len(name) > MaxDatasetNameLen {
		return false
	}
	if !nested {
		return true
	}
	for _, c := range strings.Split(rest, "/") {
		if c == "" || c == "." || c == ".." || strings.IndexFunc(c, func(r rune) bool { return r != ' ' && !datasetRune(r) }) >= 0 {
			return false
		}
	}
	return true
}

type datasetJSON struct {
	Name       string                  `json:"name"`
	Type       string                  `json:"type"`
	CreateTXG  string                  `json:"createtxg"`
	Properties map[string]datasetValue `json:"properties"`
}

type datasetValue struct {
	Value  string `json:"value"`
	Source struct {
		Type string `json:"type"`
		Data string `json:"data"`
	} `json:"source"`
}

// decodeDatasets reads the JSON of `zfs get` and `zfs list`. No output means
// no datasets.
func decodeDatasets(data []byte) (map[string]datasetJSON, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var out struct {
		Datasets *map[string]datasetJSON `json:"datasets"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("zfs output: %w", err)
	}
	if out.Datasets == nil {
		return nil, errors.New(`zfs output without "datasets"`)
	}
	return *out.Datasets, nil
}

// parseDatasets reads the output of datasetArgs. Other types (snapshots) are
// left out. The result is sorted as a tree: every dataset directly before
// those below it.
func parseDatasets(data []byte) (*datasetSet, error) {
	raw, err := decodeDatasets(data)
	if err != nil {
		return nil, err
	}
	set := &datasetSet{}
	for key, j := range raw {
		typ := strings.ToLower(j.Type)
		if typ != TypeFilesystem && typ != TypeVolume {
			continue
		}
		if j.Name == "" {
			j.Name = key
		}
		if !listedDatasetName(j.Name) {
			set.hidden = append(set.hidden, j.Name)
			continue
		}
		d, err := convertDataset(j, typ)
		if err != nil {
			return nil, fmt.Errorf("dataset %s: %w", j.Name, err)
		}
		set.list = append(set.list, d)
	}
	slices.SortFunc(set.list, func(a, b Dataset) int { return compareDatasets(a.Name, b.Name) })
	slices.Sort(set.hidden)
	return set, nil
}

// compareDatasets orders names component by component, so that "a/b" comes
// before "a-b".
func compareDatasets(a, b string) int {
	return slices.Compare(strings.Split(a, "/"), strings.Split(b, "/"))
}

func convertDataset(j datasetJSON, typ string) (Dataset, error) {
	d := Dataset{Name: j.Name, Type: typ, KeyLoaded: true}
	d.Pool, _, _ = strings.Cut(j.Name, "/")

	for name, to := range map[string]**uint64{"used": &d.Used, "available": &d.Available, "referenced": &d.Referenced,
		"usedbysnapshots": &d.UsedBySnapshots, "volsize": &d.VolSize} {
		v := j.Properties[name].Value
		if v == "" || v == "-" {
			continue
		}
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return d, fmt.Errorf("%s: %w", name, errInexact)
		}
		*to = &n
	}
	for _, name := range shownProps {
		v, ok := j.Properties[name]
		if !ok || v.Value == "" || v.Value == "-" {
			continue
		}
		p := Property{Name: name, Value: cleanText(v.Value), Source: propertySource(v.Source.Type)}
		if p.Source == SourceInherited {
			p.From = cleanText(v.Source.Data)
		}
		switch name {
		case "quota", "reservation", "refquota", "refreservation", "recordsize":
			n, err := strconv.ParseUint(v.Value, 10, 64)
			switch {
			case v.Value == "none" || err == nil && n == 0:
				p.Value = "none"
			case err != nil:
				return d, fmt.Errorf("%s: %w", name, errInexact)
			}
		}
		d.props = append(d.props, p)
	}
	d.Mountpoint = d.prop("mountpoint").Value
	d.Mounted = j.Properties["mounted"].Value == "yes"
	d.Compression = d.prop("compression").Value
	d.Quota = d.prop("quota").Value
	d.ReadOnly = d.prop("readonly").Value == "on"
	enc := d.prop("encryption").Value
	d.Encrypted = enc != "" && enc != "off"
	if d.Encrypted {
		d.KeyLoaded = d.prop("keystatus").Value == "available"
	}
	h := fnv.New64a()
	for _, p := range d.props {
		fmt.Fprintf(h, "%s=%s %s %s\n", p.Name, p.Value, p.Source, p.From)
	}
	d.Rev = strconv.FormatUint(h.Sum64(), 16)
	return d, nil
}

func propertySource(t string) string {
	switch s := strings.ToLower(t); s {
	case SourceNone, SourceLocal, SourceInherited, SourceDefault, SourceReceived, SourceTemporary:
		return s
	case "", "-":
		return SourceNone
	}
	return SourceUnknown
}

// readDatasets reads all datasets now. If only the snapshots cannot be read,
// their number is unknown and snapshotErr is set.
func (s *Service) readDatasets(ctx context.Context) (*datasetSet, error) {
	out, err := s.runner.Run(ctx, s.zfsPath, datasetArgs...)
	if err != nil {
		return nil, err
	}
	set, err := parseDatasets(out)
	if err != nil {
		return nil, err
	}
	out, err = s.runner.Run(ctx, s.zfsPath, snapshotArgs...)
	if err == nil {
		set.snapshots, err = parseSnapshots(out)
	}
	if err != nil {
		set.snapshotErr = err
		return set, nil
	}
	for i := range set.list {
		d := &set.list[i]
		snaps := set.snapshots[d.Name]
		n := uint64(len(snaps))
		d.Snapshots, d.SnapshotRev = &n, snapshotRev(snaps)
	}
	return set, nil
}

// datasetState is what Datasets remembers between calls: for display while
// reading fails (never for a decision), and to log problems once.
type datasetState struct {
	lastGood   []Dataset
	lastGoodAt time.Time
	lastErr    string
}

// Datasets returns all datasets, or why they cannot be shown.
func (s *Service) Datasets(ctx context.Context) DatasetStatus {
	st, _ := s.datasetsAndSnapshots(ctx)
	return st
}

// datasetsAndSnapshots is Datasets plus the fresh reading it comes from; nil
// if there is none.
func (s *Service) datasetsAndSnapshots(ctx context.Context) (DatasetStatus, *datasetSet) {
	if reason := s.CheckAvailable(); reason != "" {
		s.mu.Lock()
		s.datasets = datasetState{}
		s.mu.Unlock()
		return DatasetStatus{Reason: reason, Datasets: []Dataset{}}, nil
	}
	if _, err := os.Stat(s.zfsPath); err != nil {
		return DatasetStatus{Reason: ReasonZpoolMissing, Datasets: []Dataset{}}, nil
	}
	set, err := s.readDatasets(ctx)
	problem, what := "", "the ZFS datasets"
	switch {
	case err != nil:
		problem = err.Error()
	case set.snapshotErr != nil:
		problem, what = set.snapshotErr.Error(), "the ZFS snapshots"
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.datasets.lastErr
	s.datasets.lastErr = problem
	switch {
	case problem != "" && prev == "":
		s.log.Error("reading "+what+" failed", "error", problem)
	case problem == "" && prev != "":
		s.log.Info("reading the ZFS datasets works again")
	}
	if err != nil {
		st := DatasetStatus{Available: true, Error: ErrorCommandFailed, Datasets: []Dataset{}}
		if s.datasets.lastGood != nil {
			at := s.datasets.lastGoodAt
			st.StaleSince, st.Datasets = &at, slices.Clone(s.datasets.lastGood)
		}
		return st, nil
	}
	if set.list == nil {
		set.list = []Dataset{}
	}
	s.datasets.lastGood, s.datasets.lastGoodAt = slices.Clone(set.list), s.now().UTC()
	return DatasetStatus{Available: true, Datasets: set.list}, set
}

// HandleDatasets serves GET /api/datasets. As for the pools, the answer is
// 200 also if ZFS is not available or reading failed.
func (s *Service) HandleDatasets(w http.ResponseWriter, r *http.Request) {
	httpjson.Write(w, http.StatusOK, s.Datasets(r.Context()))
}

// HandleDataset serves GET /api/datasets/{name...}: one dataset with its
// properties. The name is only compared with the list.
func (s *Service) HandleDataset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !listedDatasetName(name) {
		httpjson.Error(w, http.StatusBadRequest, CodeInvalidDatasetName)
		return
	}
	st := s.Datasets(r.Context())
	if !writeUnread(w, st.Available, st.Reason, st.Error) {
		return
	}
	for _, d := range st.Datasets {
		if d.Name == name {
			httpjson.Write(w, http.StatusOK, DatasetDetail{Dataset: d, Properties: d.props})
			return
		}
	}
	httpjson.Error(w, http.StatusNotFound, CodeDatasetNotFound)
}
