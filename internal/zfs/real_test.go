// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Tests with the real, unmodified output in testdata/real/ (Debian 13 VM,
// OpenZFS 2.3, `zpool list -j -p --json-int` and `zpool status -j -p
// --json-int`).

func realPools(t *testing.T, name string) []Pool {
	t.Helper()
	s, _, _ := testService(t, "real/"+name)
	st := s.Status(context.Background())
	if !st.Available || st.Error != "" {
		t.Fatalf("status %+v", st)
	}
	return st.Pools
}

func poolNamed(t *testing.T, pools []Pool, name string) Pool {
	t.Helper()
	for _, p := range pools {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("pool %q missing in %+v", name, pools)
	return Pool{}
}

func TestRealHealthy(t *testing.T) {
	pools := realPools(t, "healthy")
	if len(pools) != 2 || pools[0].Name != "scratch" || pools[1].Name != "tank" {
		t.Fatalf("pools %+v (want scratch, tank in document order)", pools)
	}

	tank := pools[1]
	if tank.Health != HealthOnline || tank.Size != 4831838208 || tank.Allocated != 144384 || tank.Free != 4831693824 ||
		tank.Capacity != 0 || tank.Fragmentation == nil || *tank.Fragmentation != 0 ||
		tank.DataErrors == nil || *tank.DataErrors != 0 || tank.StatusText != "" || tank.ActionText != "" {
		t.Errorf("tank %+v", tank)
	}
	if tank.Scan.Function != ScanNone || tank.Scan.State != ScanStateNone {
		t.Errorf("never scrubbed (no scan_stats): %+v", tank.Scan)
	}
	if len(tank.VdevGroups) != 1 || tank.VdevGroups[0].Class != ClassData {
		t.Fatalf("groups %+v", tank.VdevGroups)
	}
	got := strings.Join(flat(tank.VdevGroups[0].Vdevs, 0), "\n")
	want := "mirror-0 mirror ONLINE\n" +
		"  scsi-0QEMU_QEMU_HARDDISK_drive-scsi1 disk ONLINE\n" +
		"  scsi-0QEMU_QEMU_HARDDISK_drive-scsi3 disk ONLINE"
	if got != want {
		t.Errorf("tank vdevs:\n%s\nwant:\n%s", got, want)
	}
	disk := tank.VdevGroups[0].Vdevs[0].Children[0]
	if disk.Path != "/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_drive-scsi1-part1" ||
		disk.ReadErrors == nil || *disk.ReadErrors != 0 || disk.WriteErrors == nil || disk.ChecksumErrors == nil {
		t.Errorf("disk %+v", disk)
	}

	scratch := pools[0]
	if scratch.Size != 4831838208 || scratch.Allocated != 113664 || scratch.Health != HealthOnline {
		t.Errorf("scratch %+v", scratch)
	}
	got = strings.Join(flat(scratch.VdevGroups[0].Vdevs, 0), "\n")
	if got != "scsi-0QEMU_QEMU_HARDDISK_drive-scsi4 disk ONLINE" {
		t.Errorf("scratch vdevs (single disk directly below the root):\n%s", got)
	}
}

func TestRealScrubFinished(t *testing.T) {
	tank := poolNamed(t, realPools(t, "scrub-finished"), "tank")
	sc := tank.Scan
	if sc.Function != ScanScrub || sc.State != ScanStateFinished || sc.StateRaw != "" || sc.Paused ||
		sc.StartTime == nil || !sc.StartTime.Equal(time.Unix(1795374844, 0)) ||
		sc.EndTime == nil || !sc.EndTime.Equal(time.Unix(1795374847, 0)) {
		t.Errorf("scan %+v", sc)
	}
	if sc.Total != 3147872256 || sc.Examined != 3147872256 || sc.Issued != 3147810816 || sc.Errors != 0 || sc.Repaired != 0 {
		t.Errorf("bytes %+v", sc)
	}
	if sc.Percent != nil || sc.Rate != nil || sc.ETASeconds != nil {
		t.Errorf("finished scrub has progress values: %+v", sc)
	}
	// zpool status has only tank; scratch (from zpool list) has no scan.
	scratch := poolNamed(t, realPools(t, "scrub-finished"), "scratch")
	if scratch.Scan.Function != ScanNone || scratch.VdevGroups != nil {
		t.Errorf("scratch %+v", scratch)
	}
}

func TestRealDegraded(t *testing.T) {
	// real/list-healthy.json was captured before the disk went offline
	// and still says ONLINE; the health must come from "state".
	tank := poolNamed(t, realPools(t, "degraded"), "tank")
	if tank.Health != HealthDegraded {
		t.Errorf("health %q, want DEGRADED from state", tank.Health)
	}
	got := strings.Join(flat(tank.VdevGroups[0].Vdevs, 0), "\n")
	want := "mirror-0 mirror DEGRADED\n" +
		"  scsi-0QEMU_QEMU_HARDDISK_drive-scsi1 disk ONLINE\n" +
		"  scsi-0QEMU_QEMU_HARDDISK_drive-scsi3 disk OFFLINE"
	if got != want {
		t.Errorf("vdev tree:\n%s\nwant:\n%s", got, want)
	}
	wantStatus := "One or more devices has been taken offline by the administrator.\n" +
		"Sufficient replicas exist for the pool to continue functioning in a\n" +
		"degraded state."
	if tank.StatusText != wantStatus {
		t.Errorf("status text:\n%q\nwant:\n%q", tank.StatusText, wantStatus)
	}
	if tank.ActionText != "Online the device using 'zpool online' or replace the device with\n'zpool replace'." {
		t.Errorf("action text %q", tank.ActionText)
	}
	if tank.Scan.Function != ScanScrub || tank.Scan.State != ScanStateFinished {
		t.Errorf("previous scrub lost: %+v", tank.Scan)
	}
}

func TestRealResilverRunning(t *testing.T) {
	tank := poolNamed(t, realPools(t, "resilver-running"), "tank")
	if tank.Health != HealthOnline {
		t.Errorf("health %q, want ONLINE", tank.Health)
	}
	sc := tank.Scan
	if sc.Function != ScanResilver || sc.State != ScanStateScanning || sc.StateRaw != "" || sc.Paused {
		t.Fatalf("scan %+v", sc)
	}
	// end_time 0: not finished, no end time.
	if sc.EndTime != nil || sc.StartTime == nil || !sc.StartTime.Equal(time.Unix(1795378937, 0)) {
		t.Errorf("times start %v end %v", sc.StartTime, sc.EndTime)
	}
	// issued / (to_examine - skipped) = 303792128 / 3672495616 = 8.27 %.
	if sc.Percent == nil || *sc.Percent != 8.27 {
		t.Errorf("percent %v, want 8.27", deref(sc.Percent))
	}
	if sc.Total != 3672526336 || sc.Examined != 524677632 || sc.Issued != 303792128 || sc.Repaired != 287259648 {
		t.Errorf("bytes %+v", sc)
	}
	checkRateETA(t, sc, 1795378937, 303792128, 3672526336-30720, 303792128)
	if !strings.HasPrefix(tank.StatusText, "One or more devices is currently being resilvered.") ||
		tank.ActionText != "Wait for the resilver to complete." {
		t.Errorf("status %q action %q", tank.StatusText, tank.ActionText)
	}
	// The per-vdev "scan_processed" field.
	mirror := tank.VdevGroups[0].Vdevs[0]
	if mirror.ScanProcessed == nil || *mirror.ScanProcessed != 244736 {
		t.Errorf("mirror scan_processed %v", deref(mirror.ScanProcessed))
	}
	if d := mirror.Children[0]; d.ScanProcessed != nil {
		t.Errorf("scsi1 has no scan_processed, got %d", *d.ScanProcessed)
	}
	if d := mirror.Children[1]; d.ScanProcessed == nil || *d.ScanProcessed != 287259648 {
		t.Errorf("scsi3 scan_processed %v", deref(d.ScanProcessed))
	}
}

// checkRateETA checks rate = passIssued / (now - passStart) and
// ETA = (total - issued) / rate.
func checkRateETA(t *testing.T, sc Scan, passStart int64, passIssued, total, issued uint64) {
	t.Helper()
	rate := passIssued / uint64(testClock.Unix()-passStart)
	if sc.Rate == nil || *sc.Rate != rate || sc.ETASeconds == nil || *sc.ETASeconds != (total-issued)/rate {
		t.Errorf("rate %v eta %v, want %d and %d", deref(sc.Rate), deref(sc.ETASeconds), rate, (total-issued)/rate)
	}
}

func TestRealScrubRunning(t *testing.T) {
	tank := poolNamed(t, realPools(t, "scrub-running"), "tank")
	sc := tank.Scan
	if tank.Health != HealthOnline || sc.Function != ScanScrub || sc.State != ScanStateScanning || sc.Paused {
		t.Fatalf("pool %s scan %+v", tank.Health, sc)
	}
	if sc.EndTime != nil || sc.StartTime == nil || !sc.StartTime.Equal(time.Unix(1795379121, 0)) {
		t.Errorf("times start %v end %v (end_time 0 means not finished)", sc.StartTime, sc.EndTime)
	}
	// The scan phase is complete (examined == to_examine), the data phase
	// is not: progress must follow issued, about 77 %, not 100 %.
	if sc.Examined != 3672486400 || sc.Total != 3672486400 || sc.Issued != 2841549824 {
		t.Errorf("bytes %+v", sc)
	}
	// 2841549824 / (3672486400 - 70656) = 77.375 %.
	if sc.Percent == nil || *sc.Percent != 77.37 {
		t.Errorf("percent %v, want 77.37 (issued based)", deref(sc.Percent))
	}
	checkRateETA(t, sc, 1795379121, 2841549824, 3672486400-70656, 2841549824)
	if tank.StatusText != "" || tank.ActionText != "" {
		t.Errorf("a scrub on a healthy pool has no status/action: %q %q", tank.StatusText, tank.ActionText)
	}
}

func TestRealReplacingRunning(t *testing.T) {
	tank := poolNamed(t, realPools(t, "replacing-running"), "tank")
	if tank.Health != HealthOnline || tank.StatusText == "" || tank.ActionText == "" {
		t.Errorf("pool %s status %q action %q", tank.Health, tank.StatusText, tank.ActionText)
	}
	// replacing-1 below mirror-0 with the old and the new disk, in
	// document order, both ONLINE during the replacement.
	got := strings.Join(flat(tank.VdevGroups[0].Vdevs, 0), "\n")
	want := "mirror-0 mirror ONLINE\n" +
		"  scsi-0QEMU_QEMU_HARDDISK_drive-scsi1 disk ONLINE\n" +
		"  replacing-1 replacing ONLINE\n" +
		"    scsi-0QEMU_QEMU_HARDDISK_drive-scsi3 disk ONLINE\n" +
		"    scsi-0QEMU_QEMU_HARDDISK_drive-scsi2 disk ONLINE"
	if got != want {
		t.Errorf("vdev tree:\n%s\nwant:\n%s", got, want)
	}
	mirror := tank.VdevGroups[0].Vdevs[0]
	replacing := mirror.Children[1]
	for name, tc := range map[string]struct {
		v    Vdev
		want *uint64
	}{
		"mirror-0":    {mirror, ptr(35840)},
		"replacing-1": {replacing, ptr(40012800)},
		"old disk":    {replacing.Children[0], nil},
		"new disk":    {replacing.Children[1], ptr(82899968)},
	} {
		if g := tc.v.ScanProcessed; (g == nil) != (tc.want == nil) || g != nil && *g != *tc.want {
			t.Errorf("%s scan_processed %v, want %v", name, deref(g), deref(tc.want))
		}
	}

	// examined == to_examine (scan phase done), issued about 2.7 %:
	// 99641344 / (3672486400 - 67584) = 2.713 %.
	sc := tank.Scan
	if sc.Function != ScanResilver || sc.State != ScanStateScanning || sc.EndTime != nil {
		t.Fatalf("scan %+v", sc)
	}
	if sc.Examined != sc.Total || sc.Percent == nil || *sc.Percent != 2.71 {
		t.Errorf("percent %v, want 2.71 (issued based, not 100)", deref(sc.Percent))
	}
	checkRateETA(t, sc, 1795379303, 99641344, 3672486400-67584, 99641344)
}

// TestNumbersAsStrings uses copies of the real healthy files in which
// every integer was turned into a string (variant-strings-*.json), to
// check that output without --json-int would still parse exactly.
func TestNumbersAsStrings(t *testing.T) {
	s, _, _ := testService(t, "variant-strings")
	st := s.Status(context.Background())
	if st.Error != "" || len(st.Pools) != 2 {
		t.Fatalf("status %+v", st)
	}
	want := realPools(t, "healthy")
	for i := range want {
		if a, b := st.Pools[i], want[i]; a.Name != b.Name || a.Size != b.Size || a.Allocated != b.Allocated ||
			*a.Fragmentation != *b.Fragmentation || *a.DataErrors != *b.DataErrors ||
			strings.Join(flat(a.VdevGroups[0].Vdevs, 0), "|") != strings.Join(flat(b.VdevGroups[0].Vdevs, 0), "|") {
			t.Errorf("pool %d differs:\n%+v\n%+v", i, a, b)
		}
	}
}

func TestVdevDocumentOrder(t *testing.T) {
	// Keys deliberately not sorted; a Go map would lose the order.
	status := []byte(`{"pools":{"p":{"name":"p","state":"ONLINE","vdevs":{"p":{"name":"p","vdev_type":"root","vdevs":{
		"mirror-1":{"name":"mirror-1","vdev_type":"mirror","vdevs":{"sdz":{"vdev_type":"disk"},"sda":{"vdev_type":"disk"}}},
		"mirror-0":{"name":"mirror-0","vdev_type":"mirror"}}}}}}}`)
	details, err := parseStatus(status, testClock)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(flat(details["p"].VdevGroups[0].Vdevs, 0), "|")
	if got != "mirror-1 mirror UNKNOWN|  sdz disk UNKNOWN|  sda disk UNKNOWN|mirror-0 mirror UNKNOWN" {
		t.Errorf("order %s", got)
	}
}

// File-backed samples from the Claude development VM (OpenZFS 2.3.9):
// mirrors of files under /srv/ztest, partly on dm-delay devices.

func TestRealFileBackedList(t *testing.T) {
	pools := realPools(t, "scrub-paused")
	if len(pools) != 3 {
		t.Fatalf("pools %+v", pools)
	}
	for name, ro := range map[string]bool{"e2e": false, "pz": false, "wtest": true} {
		if p := poolNamed(t, pools, name); p.ReadOnly != ro {
			t.Errorf("%s: read_only %v, want %v", name, p.ReadOnly, ro)
		}
	}
}

func TestRealScrubPaused(t *testing.T) {
	pz := poolNamed(t, realPools(t, "scrub-paused"), "pz")
	sc := pz.Scan
	if sc.Function != ScanScrub || sc.State != ScanStateScanning || !sc.Paused {
		t.Fatalf("scan %+v", sc)
	}
	// 196696064 bytes issued (minus skipped: 62.44 %); no rate or time left while paused.
	if sc.Issued != 196696064 || sc.Total != 315054592 || sc.Percent == nil || *sc.Percent != 62.44 ||
		sc.Rate != nil || sc.ETASeconds != nil {
		t.Errorf("scan %+v percent %v", sc, deref(sc.Percent))
	}
	if checkScrubStart(pz) != "" || checkScrubPause(pz) != CodeScrubPaused || checkScrubStop(pz) != "" {
		t.Error("preconditions for a paused scrub")
	}
}

func TestRealChecksumErrors(t *testing.T) {
	e2e := poolNamed(t, realPools(t, "checksum-errors"), "e2e")
	if e2e.Health != HealthOnline || e2e.DataErrors == nil || *e2e.DataErrors != 0 {
		t.Errorf("pool %+v", e2e)
	}
	if e2e.Scan.State != ScanStateFinished || e2e.Scan.Repaired != 222521344 || e2e.Scan.Errors != 0 {
		t.Errorf("scan %+v", e2e.Scan)
	}
	if !strings.Contains(e2e.StatusText, "unrecoverable error") {
		t.Errorf("status text %q", e2e.StatusText)
	}
	got := strings.Join(flat(e2e.VdevGroups[0].Vdevs, 0), "\n")
	want := "mirror-0 mirror ONLINE\n  /srv/ztest/e2e-a file ONLINE\n  /srv/ztest/e2e-b file ONLINE"
	if got != want {
		t.Errorf("vdevs:\n%s", got)
	}
	disks := e2e.VdevGroups[0].Vdevs[0].Children
	if disks[0].ChecksumErrors == nil || *disks[0].ChecksumErrors != 1760 || disks[1].ChecksumErrors == nil || *disks[1].ChecksumErrors != 0 {
		t.Errorf("checksum counters %v %v", deref(disks[0].ChecksumErrors), deref(disks[1].ChecksumErrors))
	}
}

func TestRealFaulted(t *testing.T) {
	e2e := poolNamed(t, realPools(t, "faulted"), "e2e")
	if e2e.Health != HealthDegraded || !strings.Contains(e2e.StatusText, "faulted") {
		t.Errorf("pool health %s status %q", e2e.Health, e2e.StatusText)
	}
	got := strings.Join(flat(e2e.VdevGroups[0].Vdevs, 0), "\n")
	want := "mirror-0 mirror DEGRADED\n  /srv/ztest/e2e-a file ONLINE\n  /srv/ztest/e2e-b file FAULTED"
	if got != want {
		t.Errorf("vdevs:\n%s\nwant:\n%s", got, want)
	}
}
