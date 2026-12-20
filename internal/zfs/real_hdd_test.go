// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Tests with the real, sanitized output for a mirror of two SATA HDDs, taken
// without --json-int: all numbers are strings. See testdata/README.md.

const (
	hddPool = "hdd-mirror-1tb"
	hddA    = "00000000-0000-4000-8000-000000000001"
	hddB    = "00000000-0000-4000-8000-000000000002"
)

// hddMirror returns the pool of real/status-hdd-mirror-<name>.json.
func hddMirror(t *testing.T, name string, now int64) Pool {
	t.Helper()
	details, err := parseStatus(fixture(t, "real/status-hdd-mirror-"+name+".json"), time.Unix(now, 0))
	if err != nil {
		t.Fatal(err)
	}
	d, ok := details[hddPool]
	if !ok || len(details) != 1 {
		t.Fatalf("pools %v", details)
	}
	return Pool{Name: hddPool, Health: d.Health, Scan: d.Scan, StatusText: d.StatusText, ActionText: d.ActionText,
		DataErrors: d.DataErrors, VdevGroups: d.VdevGroups}
}

// hddDisks returns the mirror and its two disks.
func hddDisks(t *testing.T, p Pool) (mirror, a, b Vdev) {
	t.Helper()
	if len(p.VdevGroups) != 1 || len(p.VdevGroups[0].Vdevs) != 1 || len(p.VdevGroups[0].Vdevs[0].Children) != 2 {
		t.Fatalf("vdevs %+v", p.VdevGroups)
	}
	mirror = p.VdevGroups[0].Vdevs[0]
	return mirror, mirror.Children[0], mirror.Children[1]
}

func TestRealHDDList(t *testing.T) {
	for file, want := range map[string]Pool{
		"idle": {Allocated: 577536, Free: 996431835136, Capacity: 0},
		"data": {Allocated: 53724663808, Free: 942707748864, Capacity: 5},
	} {
		pools, skipped, err := parseList(fixture(t, "real/list-hdd-mirror-"+file+".json"))
		if err != nil || len(skipped) != 0 || len(pools) != 1 {
			t.Fatalf("%s: %+v %v %v", file, pools, skipped, err)
		}
		p := pools[0]
		if p.Name != hddPool || p.Health != HealthOnline || p.Size != 996432412672 || p.Allocated != want.Allocated ||
			p.Free != want.Free || p.Capacity != want.Capacity || p.Fragmentation == nil || *p.Fragmentation != 0 || p.ReadOnly {
			t.Errorf("%s: %+v", file, p)
		}
	}
}

func TestRealHDDDatasets(t *testing.T) {
	for file, used := range map[string]uint64{"idle": 98304, "data": 53723275264} {
		set := parseFixture(t, "real/zfs-list-hdd-mirror-"+file+".json")
		d := set.find(hddPool + "/test")
		if len(set.list) != 2 || len(set.hidden) != 0 || d == nil {
			t.Fatalf("%s: %v, hidden %v", file, datasetNames(set.list), set.hidden)
		}
		if d.Used == nil || *d.Used != used {
			t.Errorf("%s: used %v, want %d", file, deref(d.Used), used)
		}
	}
}

func TestRealHDDNeverScrubbed(t *testing.T) {
	for _, name := range []string{"idle", "data"} {
		if sc := hddMirror(t, name, 1797262000).Scan; sc != (Scan{Function: ScanNone, State: ScanStateNone}) {
			t.Errorf("%s: scan %+v", name, sc)
		}
	}
}

func TestRealHDDScrubStates(t *testing.T) {
	pct := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		name, state          string
		paused               bool
		percent              *float64 // from issued; processed is always 0
		rate, ended          bool
		start, pause, cancel string // codes of the actions
	}{
		{"scrub-01", ScanStateScanning, false, pct(0.03), true, false, CodeScrubRunning, "", ""},
		{"scrub-05", ScanStateScanning, false, pct(48.73), true, false, CodeScrubRunning, "", ""},
		{"scrub-paused", ScanStateScanning, true, pct(6.14), false, false, "", CodeScrubPaused, ""},
		// scrub_pause still has the time of the earlier pause.
		{"scrub-canceled", ScanStateCanceled, false, nil, false, true, "", CodeNoScrubRunning, CodeNoScrubRunning},
		{"scrub-done", ScanStateFinished, false, nil, false, true, "", CodeNoScrubRunning, CodeNoScrubRunning},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := hddMirror(t, c.name, 1797264100)
			sc := p.Scan
			if sc.Function != ScanScrub || sc.State != c.state || sc.StateRaw != "" || sc.Errors != 0 || sc.Repaired != 0 || sc.StartTime == nil {
				t.Errorf("scan %+v", sc)
			}
			if sc.Paused != c.paused {
				t.Errorf("paused %v, want %v (state %s)", sc.Paused, c.paused, sc.State)
			}
			if (sc.Percent == nil) != (c.percent == nil) || sc.Percent != nil && *sc.Percent != *c.percent {
				t.Errorf("percent %v, want %v", deref(sc.Percent), deref(c.percent))
			}
			if (sc.Rate != nil) != c.rate || (sc.ETASeconds != nil) != c.rate || (sc.EndTime != nil) != c.ended {
				t.Errorf("rate %v eta %v end %v", deref(sc.Rate), deref(sc.ETASeconds), sc.EndTime)
			}
			if a, b, d := checkScrubStart(p), checkScrubPause(p), checkScrubStop(p); a != c.start || b != c.pause || d != c.cancel {
				t.Errorf("actions: start %q pause %q stop %q", a, b, d)
			}
		})
	}
}

// A disk is offline; scan_stats are those of a scrub canceled before.
func TestRealHDDDegraded(t *testing.T) {
	for _, name := range []string{"degraded-offline", "degraded-data"} {
		t.Run(name, func(t *testing.T) {
			p := hddMirror(t, name, 1797264100)
			mirror, a, b := hddDisks(t, p)
			if p.Health != HealthDegraded || mirror.State != HealthDegraded || a.State != HealthOffline || b.State != HealthOnline {
				t.Errorf("pool %s mirror %s disks %s %s", p.Health, mirror.State, a.State, b.State)
			}
			if sc := p.Scan; sc.State != ScanStateCanceled || scrubActive(sc) || sc.Percent != nil || sc.Rate != nil || sc.ETASeconds != nil {
				t.Errorf("old scrub shown as active: %+v", sc)
			}
			if p.Scan.Paused {
				t.Error("canceled scrub is reported as paused")
			}
			wantTexts(t, p, "One or more devices has been taken offline by the administrator.\n"+
				"Sufficient replicas exist for the pool to continue functioning in a\ndegraded state.",
				"Online the device using 'zpool online' or replace the device with\n'zpool replace'.")
		})
	}
}

func wantTexts(t *testing.T, p Pool, status, action string) {
	t.Helper()
	if p.StatusText != status || p.ActionText != action {
		t.Errorf("status %q\naction %q", p.StatusText, p.ActionText)
	}
}

func TestRealHDDResilver(t *testing.T) {
	for _, c := range []struct {
		name, state    string
		mirror, disk   uint64
		repaired       uint64
		percentPresent bool
	}{
		{"resilver-05", ScanStateScanning, 2703360, 2732752896, 2732752896, true},
		{"errors", ScanStateFinished, 3956736, 5376483328, 5376483328, false},
		{"r2-resilver-done", ScanStateFinished, 3891200, 5376385024, 5376385024, false},
	} {
		p := hddMirror(t, c.name, 1797264285)
		sc := p.Scan
		if sc.Function != ScanResilver || sc.State != c.state || sc.Paused || sc.Repaired != c.repaired || sc.Errors != 3 ||
			(sc.Percent != nil) != c.percentPresent {
			t.Errorf("%s: scan %+v", c.name, sc)
		}
		mirror, a, b := hddDisks(t, p)
		if mirror.ScanProcessed == nil || *mirror.ScanProcessed != c.mirror || a.ScanProcessed == nil || *a.ScanProcessed != c.disk || b.ScanProcessed != nil {
			t.Errorf("%s: scan_processed %v %v %v", c.name, deref(mirror.ScanProcessed), deref(a.ScanProcessed), deref(b.ScanProcessed))
		}
	}
	// 2746839040 / (58857857024 - 176128), not from processed.
	if sc := hddMirror(t, "resilver-05", 1797264285).Scan; *sc.Percent != 4.66 {
		t.Errorf("percent %v, want 4.66", *sc.Percent)
	}
}

// The pool stays ONLINE although there are errors; counters and data errors
// are two things.
func TestRealHDDErrors(t *testing.T) {
	const corrupt = "One or more devices has experienced an error resulting in data\ncorruption.  Applications may be affected."
	const restore = "Restore the file in question if possible.  Otherwise restore the\nentire pool from backup."
	for _, c := range []struct {
		name, status, action string
		cksum, data          uint64
	}{
		{"errors", corrupt, restore, 18, 3},           // ZFS-8000-8A, with errlist
		{"r2-resilver-done", corrupt, restore, 18, 3}, // the same without -v: no errlist
		{"errors-scrub", "One or more devices has experienced an unrecoverable error.  An\n" + // ZFS-8000-9P
			"attempt was made to correct the error.  Applications are unaffected.",
			"Determine if the device needs to be replaced, and clear the errors\nusing 'zpool clear' or replace the device with 'zpool replace'.", 18, 0},
		{"cleared", "", "", 0, 0},
	} {
		p := hddMirror(t, c.name, 1797265300)
		_, a, b := hddDisks(t, p)
		if p.Health != HealthOnline || a.State != HealthOnline || b.State != HealthOnline {
			t.Errorf("%s: pool %s disks %s %s", c.name, p.Health, a.State, b.State)
		}
		if p.DataErrors == nil || *p.DataErrors != c.data || a.ChecksumErrors == nil || *a.ChecksumErrors != c.cksum ||
			b.ChecksumErrors == nil || *b.ChecksumErrors != c.cksum {
			t.Errorf("%s: data errors %v checksum errors %v %v", c.name, deref(p.DataErrors), deref(a.ChecksumErrors), deref(b.ChecksumErrors))
		}
		wantTexts(t, p, c.status, c.action)
		// "<metadata>:<0x0>" is not a file; it must not be passed on as one.
		out, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out), "metadata") || strings.Contains(string(out), "errlist") {
			t.Errorf("%s: errlist passed on: %s", c.name, out)
		}
	}
}

// Devices are named by partition UUID, without a by-id name.
func TestRealHDDPartUUID(t *testing.T) {
	_, a, b := hddDisks(t, hddMirror(t, "idle", 1797262000))
	for _, c := range []struct {
		v        Vdev
		id, guid string
	}{{a, hddA, "3333333333333333333"}, {b, hddB, "4444444444444444444"}} {
		if c.v.Name != c.id || c.v.Path != "/dev/disk/by-partuuid/"+c.id || c.v.GUID != c.guid || c.v.Type != "disk" {
			t.Errorf("vdev %+v", c.v)
		}
	}
}

// The whole way through the service, with the list of the same pool.
func TestRealHDDService(t *testing.T) {
	s, r, _ := testService(t, "real/healthy")
	r.set(s.zpoolPath, listArgs, fixture(t, "real/list-hdd-mirror-data.json"), nil)
	r.set(s.zpoolPath, statusArgs, fixture(t, "real/status-hdd-mirror-degraded-data.json"), nil)
	st := s.Status(context.Background())
	if st.Error != "" || len(st.Pools) != 1 || st.Pools[0].Health != HealthDegraded || st.Pools[0].Size != 996432412672 {
		t.Errorf("status %+v", st)
	}
}
