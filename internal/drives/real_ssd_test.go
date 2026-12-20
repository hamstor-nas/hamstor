// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// Tests with the real, sanitized outputs of a machine with two SATA SSDs
// (sda, sdb) and an NVMe SSD, see testdata/README.md.

// realSSD builds a drive with details from the real lsblk output and one
// real smartctl output.
func realSSD(t *testing.T, name, file string) (Drive, smartResult) {
	t.Helper()
	disks, err := parseLsblk(fixture(t, "real/lsblk-sata-ssd-nvme.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, dk := range disks {
		if dk.Name == name {
			res := parseSmart(fixture(t, file))
			return buildDrive(dk, res, nil, true), res
		}
	}
	t.Fatalf("no disk %s in %+v", name, disks)
	return Drive{}, smartResult{}
}

func attribute(t *testing.T, d Drive, id int) Attribute {
	t.Helper()
	for _, a := range d.Detail.Attributes {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("no attribute %d", id)
	return Attribute{}
}

func TestRealLsblkSATASSD(t *testing.T) {
	disks, err := parseLsblk(fixture(t, "real/lsblk-sata-ssd-nvme.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(disks) != 3 {
		t.Fatalf("disks %+v", disks)
	}
	for i, want := range []struct {
		name, tran string
		size       uint64
		members    int
	}{
		{"sda", "sata", 480103981056, 1}, {"sdb", "sata", 480103981056, 1}, {"nvme0n1", "nvme", 250059350016, 4},
	} {
		d := disks[i]
		paths := map[string]bool{}
		for _, m := range d.Members {
			paths[m] = true
		}
		if d.Name != want.name || d.Tran != want.tran || d.Size != want.size || len(paths) != want.members || d.Rota == nil || *d.Rota {
			t.Errorf("disk %d: %+v, want %+v, not rotational", i, d, want)
		}
	}
}

func TestRealSATASSD(t *testing.T) {
	for _, c := range []struct {
		name, file   string
		temp         int
		hours        uint64
		tempRaw      string
		programFails string
	}{
		{"sda", "real/smart-sata-ssd-1.json", 34, 19612, "34 (Min/Max 12/55)", "0"},
		// One program failure and one reallocation event (196): neither is
		// part of the classification.
		{"sdb", "real/smart-sata-ssd-2.json", 35, 19613, "35 (Min/Max 12/45)", "1"},
	} {
		d, res := realSSD(t, c.name, c.file)
		if res.State != SmartStateOK || res.ExitStatus != 0 || d.Smart.Passed == nil || !*d.Smart.Passed {
			t.Errorf("%s: smart %+v", c.name, d.Smart)
		}
		if d.Type != TypeSSD || d.USB || d.Health.State != HealthOK || len(d.Health.Reasons) != 0 {
			t.Errorf("%s: type %q usb %v health %+v", c.name, d.Type, d.USB, d.Health)
		}
		if d.Temperature == nil || *d.Temperature != c.temp || d.PowerOnHours == nil || *d.PowerOnHours != c.hours {
			t.Errorf("%s: temperature %v hours %v", c.name, d.Temperature, d.PowerOnHours)
		}
		if n := len(d.Detail.Attributes); n != 28 {
			t.Errorf("%s: %d attributes, want 28", c.name, n)
		}
		if a := attribute(t, d, 194); a.Raw != c.tempRaw {
			t.Errorf("%s: attribute 194 %+v", c.name, a)
		}
		if a := attribute(t, d, 181); a.Name != "Program_Fail_Count" || a.Raw != c.programFails {
			t.Errorf("%s: attribute 181 %+v", c.name, a)
		}
		if a := attribute(t, d, 196); a.Raw != c.programFails {
			t.Errorf("%s: attribute 196 %+v", c.name, a)
		}
		// The wear indicator is shown, but not classified.
		if a := attribute(t, d, 231); a.Name != "SSD_Life_Left" || a.Value == nil || *a.Value != 97 || a.Raw != "97" {
			t.Errorf("%s: attribute 231 %+v", c.name, a)
		}
		// The meaning of an ID depends on the vendor: 232 is
		// Perc_Avail_Resrvd_Space in smart-sata-critical.json.
		if a := attribute(t, d, 232); a.Name != "Read_Fail_Count" {
			t.Errorf("%s: attribute 232 %+v", c.name, a)
		}
		// The drive has no sector counters 5, 197 and 198.
		for _, a := range d.Detail.Attributes {
			if a.ID == 5 || a.ID == 197 || a.ID == 198 {
				t.Errorf("%s: unexpected attribute %+v", c.name, a)
			}
		}
		if d.Detail.ErrorLogCount == nil || *d.Detail.ErrorLogCount != 0 || len(d.Detail.SelfTests) != 21 {
			t.Errorf("%s: error log %v, %d self-tests", c.name, d.Detail.ErrorLogCount, len(d.Detail.SelfTests))
		}
	}
}

// With -n standby an awake SSD answers exactly as without it.
func TestRealSATASSDAwakeNStandby(t *testing.T) {
	plain, _ := realSSD(t, "sda", "real/smart-sata-ssd-1.json")
	nstandby, res := realSSD(t, "sda", "real/smart-sata-ssd-1-n-standby.json")
	if res.State != SmartStateOK || res.ExitStatus != 0 {
		t.Errorf("state %s exit %d", res.State, res.ExitStatus)
	}
	if !reflect.DeepEqual(plain, nstandby) {
		t.Errorf("answers differ:\n%+v\n%+v", plain, nstandby)
	}
}

// smartctl --scan names SATA drives "scsi" (it does not open them). Asked
// with that type, smartctl does not use SAT and reports no S.M.A.R.T.
// support. This test records what smartctl returns; TestRealScan checks
// that hamstor does not ask that way.
func TestRealScanNamesSATAAsSCSI(t *testing.T) {
	devs, err := parseScan(fixture(t, "real/scan-sata-ssd-nvme.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := []scanDev{
		{Name: "/dev/sda", Type: "scsi", Protocol: "SCSI"},
		{Name: "/dev/sdb", Type: "scsi", Protocol: "SCSI"},
		{Name: "/dev/nvme0", Type: "nvme", Protocol: "NVMe"},
	}
	if !reflect.DeepEqual(devs, want) {
		t.Errorf("scan %+v", devs)
	}
	d, res := realSSD(t, "sda", "real/smart-sata-ssd-1-d-scsi.json")
	if res.State != SmartStateUnsupported || res.ExitStatus != 4 {
		t.Errorf("-d scsi: state %s exit %d", res.State, res.ExitStatus)
	}
	// The answer contains "temperature 0", which must not be shown.
	if d.Temperature != nil || d.Health.State != HealthUnknown || d.Type != TypeSSD {
		t.Errorf("-d scsi: temperature %v health %+v type %s", d.Temperature, d.Health, d.Type)
	}
}

func TestRealNVMeSSD(t *testing.T) {
	d, res := realSSD(t, "nvme0n1", "real/smart-nvme-ssd-healthy.json")
	if res.State != SmartStateOK || d.Type != TypeNVMe || d.Health.State != HealthOK || len(d.Health.Reasons) != 0 {
		t.Errorf("state %s type %s health %+v", res.State, d.Type, d.Health)
	}
	if d.Temperature == nil || *d.Temperature != 33 || d.PowerOnHours == nil || *d.PowerOnHours != 5030 {
		t.Errorf("temperature %v hours %v", d.Temperature, d.PowerOnHours)
	}
	n := d.Detail.NVMe
	if n == nil || n.PercentageUsed == nil || *n.PercentageUsed != 0 || *n.AvailableSpare != 100 || *n.ErrorLogEntries != 179 {
		t.Fatalf("nvme %+v", n)
	}
	// No limits of its own in the JSON: the defaults per type apply.
	if n.WarningTemp != nil || n.CriticalTemp != nil {
		t.Errorf("limits %v %v", n.WarningTemp, n.CriticalTemp)
	}
	// The self-test log has no table when no test was ever run.
	if len(d.Detail.SelfTests) != 0 {
		t.Errorf("self-tests %+v", d.Detail.SelfTests)
	}
}

// realScanEnv uses the real lsblk and scan output and answers every command
// with what smartctl really returned for it, "-d scsi" included.
func realScanEnv(t *testing.T) *testEnv {
	e := newEnv(t)
	e.lsblk(fixture(t, "real/lsblk-sata-ssd-nvme.json"))
	e.scan(fixture(t, "real/scan-sata-ssd-nvme.json"))
	e.smart(t, "scsi", "/dev/sda", "real/smart-sata-ssd-1-d-scsi.json")
	e.smart(t, "scsi", "/dev/sdb", "real/smart-sata-ssd-1-d-scsi.json")
	e.smart(t, "", "/dev/sda", "real/smart-sata-ssd-1-n-standby.json")
	e.smart(t, "", "/dev/sdb", "real/smart-sata-ssd-2.json")
	e.smart(t, "nvme", "/dev/nvme0", "real/smart-nvme-ssd-healthy.json")
	return e
}

// Regression: SATA drives that the scan lists as "scsi" were queried with
// -d scsi and shown as drives without S.M.A.R.T. support.
func TestRealScan(t *testing.T) {
	e := realScanEnv(t)
	st := e.svc.Status(context.Background())
	if len(st.Drives) != 3 {
		t.Fatalf("drives %+v", st.Drives)
	}
	for _, d := range st.Drives {
		if d.Smart.State != SmartStateOK || d.Health.State != HealthOK || d.Temperature == nil || d.PowerOnHours == nil {
			t.Errorf("%s: smart %+v health %+v temperature %v", d.ID, d.Smart, d.Health, d.Temperature)
		}
	}
	if e.r.count("-d scsi") != 0 || e.r.count(e.smartCmd("nvme", "/dev/nvme0")) != 1 || e.r.count(" -a ") != 3 {
		t.Errorf("calls %v", e.r.calls)
	}
}

// Safety net: "no S.M.A.R.T. support" to a query with -d is checked once
// without -d. In the real scan only the NVMe drive gets a -d.
func TestRetryWithoutType(t *testing.T) {
	plain := func(e *testEnv) int { return e.r.count("standby /dev/nvme0") }

	e := realScanEnv(t)
	e.smart(t, "nvme", "/dev/nvme0", "real/smart-sata-ssd-1-d-scsi.json")
	e.smart(t, "", "/dev/nvme0", "real/smart-nvme-ssd-healthy.json")
	d := driveByID(t, e.svc.Status(context.Background()), "nvme0n1")
	if d.Smart.State != SmartStateOK || d.Health.State != HealthOK || plain(e) != 1 {
		t.Errorf("retry not used: %+v, calls %v", d.Smart, e.r.calls)
	}

	// Both say the same: unsupported, after exactly one retry.
	e = realScanEnv(t)
	e.smart(t, "nvme", "/dev/nvme0", "real/smart-sata-ssd-1-d-scsi.json")
	e.smart(t, "", "/dev/nvme0", "real/smart-sata-ssd-1-d-scsi.json")
	d = driveByID(t, e.svc.Status(context.Background()), "nvme0n1")
	if d.Smart.State != SmartStateUnsupported || d.Health.State != HealthUnknown || plain(e) != 1 {
		t.Errorf("%+v, calls %v", d.Smart, e.r.calls)
	}

	// The retry fails: the first answer stands.
	e = realScanEnv(t)
	e.smart(t, "nvme", "/dev/nvme0", "real/smart-sata-ssd-1-d-scsi.json")
	d = driveByID(t, e.svc.Status(context.Background()), "nvme0n1")
	if d.Smart.State != SmartStateUnsupported || plain(e) != 1 {
		t.Errorf("%+v, calls %v", d.Smart, e.r.calls)
	}
}

func TestNoDataIsNeverHealthy(t *testing.T) {
	e := realScanEnv(t)
	e.r.set(e.smartCmd("", "/dev/sda"), []byte(`{"smartctl":{"exit_status":4},"smart_support":{"available":true,"enabled":false},"smart_status":{},"temperature":{"current":0}}`), 4)
	for i := 0; i < 2; i++ {
		d := driveByID(t, e.svc.Status(context.Background()), "sda")
		if d.Smart.State != SmartStateNoData || d.Health.State != HealthUnknown || d.Temperature != nil {
			t.Errorf("smart %+v health %+v temperature %v", d.Smart, d.Health, d.Temperature)
		}
	}
	if n := strings.Count(e.log.String(), "no S.M.A.R.T. data readable"); n != 1 || !strings.Contains(e.log.String(), "device=sda") {
		t.Errorf("want one WARN for sda:\n%s", e.log)
	}
}

func TestHelpfulTypes(t *testing.T) {
	for typ, want := range map[string]bool{
		"sat": true, "nvme": true, "usbjmicron": true, "usbprolific": true, "sntrealtek": true,
		"scsi": false, "ata": false, "auto": false, "usb": false, "": false,
	} {
		if helpfulType.MatchString(typ) != want {
			t.Errorf("%q: want %v", typ, want)
		}
	}
}
