// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Arguments of the commands. They are fixed; no user input is ever passed
// to a command (a pool detail is filtered from the full status).
var (
	// zpool list: JSON, numbers as integers (--json-int) in raw units (-p).
	listArgs = []string{"list", "-j", "--json-int", "-p", "-o", "name,size,allocated,free,fragmentation,capacity,health,readonly,feature@lz4_compress"}
	// zpool status of all pools: JSON with integers in raw units.
	statusArgs = []string{"status", "-j", "--json-int", "-p"}
	// findmnt: all mounted ZFS datasets, flat list.
	findmntArgs = []string{"--json", "--list", "--types", "zfs", "--output", "TARGET,SOURCE,FSTYPE"}
)

// rootMountpoints are the mount points whose pool holds the operating
// system.
var rootMountpoints = map[string]bool{"/": true, "/boot": true, "/usr": true}

// number is a numeric value in zpool's JSON. With --json-int and -p it is
// an exact JSON integer; the parser also accepts integers as strings
// ("123", "12%"). Anything else (e.g. "-" or a rounded "4.50G") leaves ok
// false and keeps the text in raw, so callers can reject rounded values
// instead of silently reading them as 0.
type number struct {
	v   uint64
	ok  bool
	raw string // the text of a value that is not an integer
}

func (n *number) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	s := string(b)
	if b[0] == '"' {
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
	}
	t := strings.TrimSuffix(strings.TrimSpace(s), "%")
	if v, err := strconv.ParseUint(t, 10, 64); err == nil {
		n.v, n.ok = v, true
		return nil
	}
	if f, err := strconv.ParseFloat(t, 64); err == nil && f >= 0 && f < math.MaxUint64 && b[0] != '"' {
		n.v, n.ok = uint64(f), true // a JSON number with a fraction
		return nil
	}
	n.raw = cleanText(s)
	return nil
}

// inexact reports a value that is present but not an exact integer.
// "-" (no value) is not inexact.
func (n number) inexact() bool {
	return !n.ok && n.raw != "" && n.raw != "-"
}

// errInexact is returned when zpool printed rounded values, e.g. because
// -p or --json-int had no effect.
var errInexact = errors.New("value is not an exact integer (zpool output without -p/--json-int?)")

func (n number) ptr() *uint64 {
	if !n.ok {
		return nil
	}
	v := n.v
	return &v
}

// ordered is a JSON object decoded in document order; zpool lists pools
// and vdevs as objects keyed by name, and the order of vdevs matters, so
// a Go map cannot be used. If a value has no "name" field (disks below a
// mirror, for example), the object key is its name.
type ordered[T any] []T

// keyed is implemented by values that take their name from the key.
type keyed interface{ setKey(string) }

func (o *ordered[T]) UnmarshalJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok == nil {
		return nil // null
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return fmt.Errorf("expected a JSON object, got %v", tok)
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := tok.(string)
		var v T
		if err := dec.Decode(&v); err != nil {
			return err
		}
		if k, ok := any(&v).(keyed); ok {
			k.setKey(key)
		}
		*o = append(*o, v)
	}
	_, err = dec.Token()
	return err
}

// --- zpool list -j ---

type listJSON struct {
	Pools ordered[listPoolJSON] `json:"pools"`
}

type listPoolJSON struct {
	Name       string                  `json:"name"`
	State      string                  `json:"state"`
	Properties map[string]propertyJSON `json:"properties"`
}

type propertyJSON struct {
	Value json.RawMessage `json:"value"`
}

func (p *listPoolJSON) setKey(k string) {
	if p.Name == "" {
		p.Name = k
	}
}

func (p listPoolJSON) num(name string) number {
	var n number
	if prop, ok := p.Properties[name]; ok {
		_ = n.UnmarshalJSON(prop.Value)
	}
	return n
}

func (p listPoolJSON) str(name string) string {
	var s string
	if prop, ok := p.Properties[name]; ok {
		_ = json.Unmarshal(prop.Value, &s)
	}
	return s
}

// errInvalidName marks pools skipped because of an invalid name.
var errInvalidName = errors.New("invalid pool name in zpool output")

// parseList parses `zpool list -j`. Pools with invalid names are skipped
// and reported in skipped.
func parseList(data []byte) (pools []Pool, skipped []string, err error) {
	if len(bytes.TrimSpace(data)) == 0 {
		// Without any pool, zpool list -j prints nothing (and "no pools
		// available" on stderr), exit status 0.
		return nil, nil, nil
	}
	var out listJSON
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, nil, fmt.Errorf("parse zpool list output: %w", err)
	}
	for _, p := range out.Pools {
		if !ValidPoolName(p.Name) {
			skipped = append(skipped, cleanText(p.Name))
			continue
		}
		for _, prop := range []string{"size", "allocated", "free", "capacity", "fragmentation"} {
			n := p.num(prop)
			if n.inexact() || !n.ok && prop != "fragmentation" {
				return nil, nil, fmt.Errorf("zpool list: pool %q, property %s = %q: %w", p.Name, prop, n.raw, errInexact)
			}
		}
		health := p.str("health")
		if health == "" {
			health = p.State
		}
		pools = append(pools, Pool{
			Name:          p.Name,
			Health:        cleanHealth(health),
			Size:          p.num("size").v,
			Allocated:     p.num("allocated").v,
			Free:          p.num("free").v,
			Fragmentation: p.num("fragmentation").ptr(),
			Capacity:      p.num("capacity").v,
			ReadOnly:      p.str("readonly") == "on",
			LZ4Compress:   cleanFeature(p.str("feature@lz4_compress")),
		})
	}
	return pools, skipped, nil
}

// --- zpool status -j ---

type statusJSON struct {
	Pools ordered[statusPoolJSON] `json:"pools"`
}

type statusPoolJSON struct {
	Name       string            `json:"name"`
	State      string            `json:"state"`
	Status     string            `json:"status"`
	Action     string            `json:"action"`
	ScanStats  *scanJSON         `json:"scan_stats"`
	Vdevs      ordered[vdevJSON] `json:"vdevs"`
	Logs       ordered[vdevJSON] `json:"logs"`
	Special    ordered[vdevJSON] `json:"special"`
	Dedup      ordered[vdevJSON] `json:"dedup"`
	L2cache    ordered[vdevJSON] `json:"l2cache"`
	Spares     ordered[vdevJSON] `json:"spares"`
	ErrorCount *number           `json:"error_count"`
}

type vdevJSON struct {
	Name           string            `json:"name"`
	VdevType       string            `json:"vdev_type"`
	GUID           json.RawMessage   `json:"guid"`
	Class          string            `json:"class"`
	State          string            `json:"state"`
	Path           string            `json:"path"`
	ReadErrors     number            `json:"read_errors"`
	WriteErrors    number            `json:"write_errors"`
	ChecksumErrors number            `json:"checksum_errors"`
	ScanProcessed  number            `json:"scan_processed"`
	RepDevSize     number            `json:"rep_dev_size"`
	Vdevs          ordered[vdevJSON] `json:"vdevs"`
}

type scanJSON struct {
	Function           string          `json:"function"`
	State              string          `json:"state"`
	StartTime          json.RawMessage `json:"start_time"`
	EndTime            json.RawMessage `json:"end_time"`
	ToExamine          number          `json:"to_examine"`
	Examined           number          `json:"examined"`
	Skipped            number          `json:"skipped"`
	Processed          number          `json:"processed"`
	Errors             number          `json:"errors"`
	PassStart          number          `json:"pass_start"`
	ScrubPause         json.RawMessage `json:"scrub_pause"`
	ScrubSpentPaused   number          `json:"scrub_spent_paused"`
	IssuedBytesPerScan number          `json:"issued_bytes_per_scan"`
	Issued             number          `json:"issued"`
}

func (p *statusPoolJSON) setKey(k string) {
	if p.Name == "" {
		p.Name = k
	}
}

func (v *vdevJSON) setKey(k string) {
	if v.Name == "" {
		v.Name = k
	}
}

// poolDetail is what zpool status adds to a pool from zpool list.
type poolDetail struct {
	Health     string
	StatusText string
	ActionText string
	Scan       Scan
	DataErrors *uint64
	VdevGroups []VdevGroup
}

// parseStatus parses `zpool status -j` into details by pool name. now is
// used for the rate and ETA of a running scan.
func parseStatus(data []byte, now time.Time) (map[string]poolDetail, error) {
	var out statusJSON
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parse zpool status output: %w", err)
	}
	details := make(map[string]poolDetail, len(out.Pools))
	for _, p := range out.Pools {
		if !ValidPoolName(p.Name) {
			continue // reported by parseList
		}
		if err := checkStatusNumbers(p); err != nil {
			return nil, fmt.Errorf("zpool status: pool %q, %w", p.Name, err)
		}
		d := poolDetail{
			Health:     cleanHealth(p.State),
			StatusText: cleanMessage(p.Status),
			ActionText: cleanMessage(p.Action),
			Scan:       convertScan(p.ScanStats, now),
			VdevGroups: vdevGroups(p),
		}
		if p.ErrorCount != nil {
			d.DataErrors = p.ErrorCount.ptr()
		}
		details[p.Name] = d
	}
	return details, nil
}

// checkStatusNumbers rejects rounded values in the error counters and
// scan statistics of a pool.
func checkStatusNumbers(p statusPoolJSON) error {
	if p.ErrorCount != nil && p.ErrorCount.inexact() {
		return fmt.Errorf("error_count = %q: %w", p.ErrorCount.raw, errInexact)
	}
	if sc := p.ScanStats; sc != nil {
		for name, n := range map[string]number{
			"to_examine": sc.ToExamine, "examined": sc.Examined, "skipped": sc.Skipped, "processed": sc.Processed,
			"errors": sc.Errors, "issued": sc.Issued, "issued_bytes_per_scan": sc.IssuedBytesPerScan,
			"pass_start": sc.PassStart, "scrub_spent_paused": sc.ScrubSpentPaused,
		} {
			if n.inexact() {
				return fmt.Errorf("scan_stats.%s = %q: %w", name, n.raw, errInexact)
			}
		}
	}
	for _, list := range []ordered[vdevJSON]{p.Vdevs, p.Logs, p.Special, p.Dedup, p.L2cache, p.Spares} {
		for _, v := range list {
			if err := checkVdevNumbers(v, 0); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkVdevNumbers(v vdevJSON, depth int) error {
	for name, n := range map[string]number{
		"read_errors": v.ReadErrors, "write_errors": v.WriteErrors, "checksum_errors": v.ChecksumErrors,
		"scan_processed": v.ScanProcessed,
	} {
		if n.inexact() {
			// The GUID, not the name: it ends up in the application log,
			// and names are often by-id names with a serial number.
			return fmt.Errorf("vdev guid %q %s = %q: %w", vdevGUID(v.GUID), name, n.raw, errInexact)
		}
	}
	if depth < maxVdevDepth {
		for _, c := range v.Vdevs {
			if err := checkVdevNumbers(c, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// classOf maps the "class" of a vdev in zpool's JSON to a VdevGroup class.
var classOf = map[string]string{
	"": ClassData, "normal": ClassData, "log": ClassLog, "special": ClassSpecial,
	"dedup": ClassDedup, "l2cache": ClassCache, "spare": ClassSpare,
}

var classOrder = []string{ClassData, ClassLog, ClassSpecial, ClassDedup, ClassCache, ClassSpare}

func vdevGroups(p statusPoolJSON) []VdevGroup {
	byClass := map[string][]Vdev{}
	seen := map[string]bool{} // class + name, against duplicates
	add := func(class string, v vdevJSON) {
		if seen[class+"\x00"+v.Name] {
			return
		}
		seen[class+"\x00"+v.Name] = true
		byClass[class] = append(byClass[class], convertVdev(v, 0))
	}
	for _, top := range p.Vdevs {
		children := ordered[vdevJSON]{top}
		if strings.EqualFold(top.VdevType, "root") {
			children = top.Vdevs
		}
		for _, c := range children {
			class, ok := classOf[strings.ToLower(c.Class)]
			if !ok {
				class = ClassData
			}
			add(class, c)
		}
	}
	for class, list := range map[string]ordered[vdevJSON]{
		ClassLog: p.Logs, ClassSpecial: p.Special, ClassDedup: p.Dedup, ClassCache: p.L2cache, ClassSpare: p.Spares,
	} {
		for _, v := range list {
			add(class, v)
		}
	}
	var groups []VdevGroup
	for _, class := range classOrder {
		if len(byClass[class]) > 0 {
			groups = append(groups, VdevGroup{Class: class, Vdevs: byClass[class]})
		}
	}
	return groups
}

// vdevGUID returns the GUID (JSON integer or string) if it is valid, or "".
func vdevGUID(raw json.RawMessage) string {
	if s := strings.Trim(string(raw), `"`); ValidGUID(s) {
		return s
	}
	return ""
}

// maxVdevDepth guards against absurdly deep trees in the output.
const maxVdevDepth = 8

func convertVdev(v vdevJSON, depth int) Vdev {
	out := Vdev{
		Name:           cleanText(v.Name),
		GUID:           vdevGUID(v.GUID),
		Type:           cleanVdevType(v.VdevType),
		State:          cleanHealth(v.State),
		Path:           cleanText(v.Path),
		ReadErrors:     v.ReadErrors.ptr(),
		WriteErrors:    v.WriteErrors.ptr(),
		ChecksumErrors: v.ChecksumErrors.ptr(),
		ScanProcessed:  v.ScanProcessed.ptr(),
		MinReplaceSize: v.RepDevSize.ptr(), // a rounded value is ignored: zpool decides
	}
	if depth < maxVdevDepth {
		for _, c := range v.Vdevs {
			out.Children = append(out.Children, convertVdev(c, depth+1))
		}
	}
	return out
}

var scanFunctions = map[string]string{
	"NONE": ScanNone, "SCRUB": ScanScrub, "RESILVER": ScanResilver, "ERRORSCRUB": ScanErrorScrub,
}

var scanStates = map[string]string{
	"NONE": ScanStateNone, "SCANNING": ScanStateScanning, "FINISHED": ScanStateFinished,
	"CANCELED": ScanStateCanceled, "CANCELLED": ScanStateCanceled,
}

// convertScan maps scan_stats. The key is absent if the pool was never
// scrubbed. Unknown function or state values are reported as "unknown"
// with the raw string, never as an error.
func convertScan(s *scanJSON, now time.Time) Scan {
	none := Scan{Function: ScanNone, State: ScanStateNone}
	if s == nil {
		return none
	}
	fn, ok := scanFunctions[strings.ToUpper(strings.TrimSpace(s.Function))]
	if fn == ScanNone {
		return none
	}
	out := Scan{
		Function:  fn,
		StartTime: parseTime(s.StartTime),
		EndTime:   parseTime(s.EndTime),
		Examined:  s.Examined.v,
		Issued:    s.Issued.v,
		Total:     s.ToExamine.v,
		Repaired:  s.Processed.v,
		Errors:    s.Errors.v,
	}
	if !ok {
		out.Function, out.FunctionRaw = ScanUnknown, cleanText(s.Function)
	}
	state, ok := scanStates[strings.ToUpper(strings.TrimSpace(s.State))]
	if !ok {
		state = ScanStateUnknown
		out.StateRaw = cleanText(s.State)
	}
	out.State = state
	// A scrub canceled while paused keeps its old scrub_pause.
	out.Paused = state == ScanStateScanning && paused(s.ScrubPause)
	if state != ScanStateScanning && state != ScanStateUnknown {
		return out // finished, canceled or none: no progress values
	}
	if state == ScanStateScanning {
		out.EndTime = nil
	}
	// Progress from the issued bytes (the data phase), relative to the
	// bytes to examine minus the skipped ones. examined (the scan phase)
	// reaches to_examine long before a scrub is done, so it is only
	// reported as "scanned".
	total := s.ToExamine.v
	if s.Skipped.v < total {
		total -= s.Skipped.v
	}
	if total > 0 {
		pct := math.Min(100, float64(s.Issued.v)*100/float64(total))
		pct = math.Floor(pct*100) / 100
		out.Percent = &pct
	}
	// Rate and time left only for the known running state; the format of
	// the other states is not confirmed yet.
	if state != ScanStateScanning || out.Paused || !s.PassStart.ok || !s.IssuedBytesPerScan.ok {
		return out
	}
	elapsed := now.Unix() - int64(s.PassStart.v) - int64(s.ScrubSpentPaused.v)
	if elapsed < 1 {
		elapsed = 1
	}
	rate := s.IssuedBytesPerScan.v / uint64(elapsed)
	if rate > 0 {
		out.Rate = &rate
		if total > s.Issued.v {
			eta := (total - s.Issued.v) / rate
			out.ETASeconds = &eta
		}
	}
	return out
}

// paused reports whether scrub_pause is set: a non-zero number (real
// output prints 0 when not paused) or a string other than "-".
func paused(raw json.RawMessage) bool {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.TrimSpace(s)
		return s != "" && s != "-" && s != "0"
	}
	var n number
	_ = n.UnmarshalJSON(raw)
	return n.ok && n.v != 0
}

// parseTime reads a time from zpool's JSON: Unix seconds (real output
// with --json-int), also as a string; a ctime string in local time is
// accepted as well. 0, "-" and unknown formats give nil.
func parseTime(raw json.RawMessage) *time.Time {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		s = string(raw)
	}
	s = strings.TrimSpace(s)
	if s == "" || s == "-" {
		return nil
	}
	if secs, err := strconv.ParseInt(s, 10, 64); err == nil {
		if secs <= 0 {
			return nil
		}
		t := time.Unix(secs, 0).UTC()
		return &t
	}
	if t, err := time.ParseInLocation(time.ANSIC, s, time.Local); err == nil {
		t = t.UTC()
		return &t
	}
	return nil
}

// --- findmnt ---

type findmntJSON struct {
	Filesystems []struct {
		Target string `json:"target"`
		Source string `json:"source"`
		FSType string `json:"fstype"`
	} `json:"filesystems"`
}

// parseRootPools returns the pools whose datasets are mounted on /, /boot
// or /usr, from `findmnt --json --list --types zfs`.
func parseRootPools(data []byte) (map[string]bool, error) {
	pools := map[string]bool{}
	if len(bytes.TrimSpace(data)) == 0 {
		return pools, nil // findmnt prints nothing if no ZFS dataset is mounted
	}
	var out findmntJSON
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parse findmnt output: %w", err)
	}
	for _, fs := range out.Filesystems {
		if fs.FSType != "" && fs.FSType != "zfs" {
			continue
		}
		if !rootMountpoints[fs.Target] {
			continue
		}
		pool, _, _ := strings.Cut(fs.Source, "/")
		if ValidPoolName(pool) {
			pools[pool] = true
		}
	}
	return pools, nil
}
