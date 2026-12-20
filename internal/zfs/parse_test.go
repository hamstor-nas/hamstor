// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const (
	gib = uint64(1) << 30
	tib = uint64(1) << 40
)

// pool returns the only pool of a fixture scenario, parsed through the
// service with a fake runner.
func scenarioPool(t *testing.T, scenario string) Pool {
	t.Helper()
	s, _, _ := testService(t, scenario)
	st := s.Status(context.Background())
	if !st.Available || st.Error != "" || len(st.Pools) != 1 {
		t.Fatalf("%s: status %+v", scenario, st)
	}
	return st.Pools[0]
}

// flat lists "name type state r/w/c" for all vdevs of a group, depth-first.
func flat(vs []Vdev, depth int) []string {
	var out []string
	for _, v := range vs {
		out = append(out, strings.Repeat("  ", depth)+v.Name+" "+v.Type+" "+v.State)
		out = append(out, flat(v.Children, depth+1)...)
	}
	return out
}

func TestStatusActionAbsent(t *testing.T) {
	s, _, _ := testService(t, "real/healthy")
	p := s.Status(context.Background()).Pools[1]
	if p.StatusText != "" || p.ActionText != "" {
		t.Errorf("texts %q %q", p.StatusText, p.ActionText)
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), `"status"`) || strings.Contains(string(b), `"action"`) {
		t.Errorf("absent texts in JSON: %s", b)
	}
}

func TestCleanMessage(t *testing.T) {
	for in, want := range map[string]string{
		"":                      "",
		"  \n\t \n":             "",
		"a\n\tb\n":              "a\nb",
		"<b>x</b>\x1b[31m\x00y": "<b>x</b>[31my", // HTML stays text; the UI escapes it
		"line\r\n\tnext":        "line\nnext",
		"bad \xff utf8":         "bad \uFFFD utf8",
	} {
		if got := cleanMessage(in); got != want {
			t.Errorf("cleanMessage(%q) = %q, want %q", in, got, want)
		}
	}
	if got := cleanMessage(strings.Repeat("x", 5000)); len(got) != maxMessageLen {
		t.Errorf("length %d", len(got))
	}
}

func TestParsePoolWithErrors(t *testing.T) {
	p := scenarioPool(t, "errors")
	if p.DataErrors == nil || *p.DataErrors != 3 {
		t.Errorf("data errors %v", p.DataErrors)
	}
	if p.Scan.Errors != 3 || p.Scan.Repaired != 65536 {
		t.Errorf("scan %+v", p.Scan)
	}
	disks := p.VdevGroups[0].Vdevs[0].Children
	if *disks[0].ChecksumErrors != 14 || *disks[1].ReadErrors != 2 || *disks[1].ChecksumErrors != 3 || *disks[1].WriteErrors != 0 {
		t.Errorf("counters %+v", disks)
	}
}

func TestParseRaidzWithLogCacheSpare(t *testing.T) {
	p := scenarioPool(t, "raidz")
	var classes []string
	for _, g := range p.VdevGroups {
		classes = append(classes, g.Class)
	}
	if strings.Join(classes, ",") != "data,log,cache,spare" {
		t.Fatalf("classes %v", classes)
	}
	data := p.VdevGroups[0].Vdevs
	if len(data) != 1 || data[0].Name != "raidz2-0" || data[0].Type != "raidz" || len(data[0].Children) != 6 {
		t.Errorf("data %+v", data)
	}
	if p.VdevGroups[1].Vdevs[0].Name != "mirror-1" || len(p.VdevGroups[1].Vdevs[0].Children) != 2 {
		t.Errorf("log %+v", p.VdevGroups[1])
	}
	if sp := p.VdevGroups[3].Vdevs[0]; sp.State != HealthAvail {
		t.Errorf("spare %+v", sp)
	}
}

func TestParseUntrustedValues(t *testing.T) {
	list := []byte(`{"pools":{
		"bad/name":{"name":"bad/name","properties":{}},
		"ok":{"name":"ok","properties":{"health":{"value":"<script>"},"size":{"value":1},"allocated":{"value":0},
			"free":{"value":1},"capacity":{"value":0},"fragmentation":{"value":"-"}}}}}`)
	pools, skipped, err := parseList(list)
	if err != nil {
		t.Fatal(err)
	}
	if len(pools) != 1 || pools[0].Name != "ok" || pools[0].Health != HealthUnknown || pools[0].Size != 1 {
		t.Errorf("pools %+v", pools)
	}
	if len(skipped) != 1 || skipped[0] != "bad/name" {
		t.Errorf("skipped %v", skipped)
	}

	status := []byte(`{"pools":{"ok":{"name":"ok","state":"ONLINE","vdevs":{"ok":{"name":"ok","vdev_type":"root",
		"vdevs":{"x":{"name":"evil\u001b[31m\nname","vdev_type":"weird","state":"BROKEN"}}}}}}}`)
	details, err := parseStatus(status, testClock)
	if err != nil {
		t.Fatal(err)
	}
	v := details["ok"].VdevGroups[0].Vdevs[0]
	if strings.ContainsAny(v.Name, "\x1b\n") || v.Type != "unknown" || v.State != HealthUnknown {
		t.Errorf("vdev %+v", v)
	}

	if _, _, err := parseList([]byte("not json")); err == nil {
		t.Error("parseList accepted invalid JSON")
	}
	if _, err := parseStatus([]byte(`{"pools":[]}`), testClock); err == nil {
		t.Error("parseStatus accepted an array for pools")
	}
}

func TestNumber(t *testing.T) {
	for in, want := range map[string]*uint64{
		`12`: ptr(12), `"12"`: ptr(12), `"12%"`: ptr(12), `"-"`: nil, `null`: nil, `"1.00x"`: nil, `3.7`: ptr(3),
		`"4.50G"`: nil, `"3.5"`: nil,
	} {
		var n number
		if err := json.Unmarshal([]byte(in), &n); err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if got := n.ptr(); (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("%s: got %v, want %v", in, deref(got), deref(want))
		}
	}
}

func TestParseTime(t *testing.T) {
	if got := parseTime(json.RawMessage(`"-"`)); got != nil {
		t.Errorf("'-' gave %v", got)
	}
	if got := parseTime(json.RawMessage(`1795400000`)); got == nil || got.Unix() != 1795400000 {
		t.Errorf("unix seconds gave %v", got)
	}
	if got := parseTime(json.RawMessage(`"yesterday"`)); got != nil {
		t.Errorf("garbage gave %v", got)
	}
}

func ptr(v uint64) *uint64 { return &v }

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestRoundedValuesAreRejected(t *testing.T) {
	// What zpool prints without -p/--json-int: rounded strings. They must
	// not be read as 0 or as a wrong number.
	rounded := []byte(`{"output_version":{"command":"zpool list","vers_major":0,"vers_minor":1},"pools":{"tank":{
		"name":"tank","type":"POOL","state":"ONLINE","properties":{
		"size":{"value":"4.50G","source":{"type":"NONE","data":"-"}},
		"allocated":{"value":"1.20G","source":{"type":"NONE","data":"-"}},
		"free":{"value":"3.30G","source":{"type":"NONE","data":"-"}},
		"fragmentation":{"value":"0%","source":{"type":"NONE","data":"-"}},
		"capacity":{"value":"26%","source":{"type":"NONE","data":"-"}},
		"health":{"value":"ONLINE","source":{"type":"NONE","data":"-"}}}}}}`)
	_, _, err := parseList(rounded)
	if !errors.Is(err, errInexact) || !strings.Contains(err.Error(), "size") || !strings.Contains(err.Error(), "4.50G") {
		t.Errorf("rounded list: err = %v", err)
	}
	missing := []byte(`{"pools":{"tank":{"name":"tank","properties":{"health":{"value":"ONLINE"}}}}}`)
	if _, _, err := parseList(missing); !errors.Is(err, errInexact) {
		t.Errorf("missing sizes: err = %v", err)
	}

	status := []byte(`{"pools":{"tank":{"name":"tank","state":"ONLINE","vdevs":{"tank":{"name":"tank","vdev_type":"root",
		"vdevs":{"sda":{"name":"sda","vdev_type":"disk","state":"ONLINE","read_errors":"1.2K","write_errors":"0","checksum_errors":"0"}}}}}}}`)
	if _, err := parseStatus(status, testClock); !errors.Is(err, errInexact) || !strings.Contains(err.Error(), "read_errors") {
		t.Errorf("rounded counter: err = %v", err)
	}
	scan := []byte(`{"pools":{"tank":{"name":"tank","state":"ONLINE","scan_stats":{"function":"SCRUB","state":"SCANNING",
		"to_examine":"2.00T","issued":"500G"}}}}`)
	if _, err := parseStatus(scan, testClock); !errors.Is(err, errInexact) {
		t.Errorf("rounded scan: err = %v", err)
	}

	// Through the service: reported as command_failed, logged once with
	// the reason.
	s, r, log := testService(t, "real/healthy")
	r.set(s.zpoolPath, listArgs, rounded, nil)
	if st := s.Status(context.Background()); st.Error != ErrorCommandFailed || len(st.Pools) != 0 {
		t.Errorf("status %+v", st)
	}
	if !strings.Contains(log.String(), "not an exact integer") {
		t.Errorf("log lacks the reason:\n%s", log)
	}
}

func TestMissingFieldsAreUnknown(t *testing.T) {
	status := []byte(`{"pools":{"p":{"state":"ONLINE","future_key":{"x":1},"vdevs":{"p":{"vdev_type":"root",
		"vdevs":{"sda":{"vdev_type":"disk","new_counter":5}}}}}}}`)
	details, err := parseStatus(status, testClock)
	if err != nil {
		t.Fatal(err)
	}
	d, ok := details["p"]
	if !ok {
		t.Fatal("pool without a name field not taken from its key")
	}
	if d.DataErrors != nil {
		t.Errorf("missing error_count read as %d", *d.DataErrors)
	}
	v := d.VdevGroups[0].Vdevs[0]
	if v.Name != "sda" || v.State != HealthUnknown || v.ReadErrors != nil || v.WriteErrors != nil || v.ChecksumErrors != nil {
		t.Errorf("vdev %+v: missing fields must be unknown (nil), not 0", v)
	}
	b, _ := json.Marshal(v)
	if !strings.Contains(string(b), `"read_errors":null`) {
		t.Errorf("JSON %s", b)
	}
}

func TestScanStates(t *testing.T) {
	scan := func(fn, state string, toExamine, issued uint64) Scan {
		s := &scanJSON{Function: fn, State: state, ScrubPause: json.RawMessage(`0`)}
		s.ToExamine = number{v: toExamine, ok: true}
		s.Examined = number{v: toExamine, ok: true} // scan phase already done
		s.Issued = number{v: issued, ok: true}
		return convertScan(s, testClock)
	}
	// Unknown states are "unknown" with the raw value, never an error,
	// and still get a percentage.
	for _, raw := range []string{"running", "paused", "SOMETHING_NEW"} {
		sc := scan("SCRUB", raw, 200, 50)
		if sc.State != ScanStateUnknown || sc.StateRaw != raw || sc.Function != ScanScrub || sc.Percent == nil || *sc.Percent != 25 {
			t.Errorf("%s: %+v", raw, sc)
		}
	}
	if sc := scan("RESILVER", "CANCELED", 200, 50); sc.Function != ScanResilver || sc.State != ScanStateCanceled || sc.Percent != nil {
		t.Errorf("canceled resilver: %+v", sc)
	}
	if sc := scan("DEFRAG", "FINISHED", 1, 1); sc.Function != ScanUnknown || sc.FunctionRaw != "DEFRAG" {
		t.Errorf("unknown function: %+v", sc)
	}
	// Guard against division by zero.
	if sc := scan("SCRUB", "SCANNING", 0, 0); sc.Percent != nil {
		t.Errorf("to_examine 0: percent %v", *sc.Percent)
	}
	if sc := convertScan(nil, testClock); sc.Function != ScanNone || sc.State != ScanStateNone {
		t.Errorf("absent scan_stats: %+v", sc)
	}
}
