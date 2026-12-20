// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"context"
	"strings"
	"testing"
)

// Tests with the real, sanitized outputs of three USB drives: two HDDs (sdc,
// sdd) behind SAT bridges and an NVMe SSD (sde) behind an ASMedia bridge,
// see testdata/README.md.

// realUSBEnv uses the real lsblk and scan output with all drives awake.
func realUSBEnv(t *testing.T) *testEnv {
	e := newEnv(t)
	e.lsblk(fixture(t, "real/lsblk-usb.json"))
	e.scan(fixture(t, "real/scan-usb.json"))
	e.smart(t, "", "/dev/sda", "real/smart-sata-ssd-1-n-standby.json")
	e.smart(t, "", "/dev/sdb", "real/smart-sata-ssd-2.json")
	e.smart(t, "nvme", "/dev/nvme0", "real/smart-nvme-ssd-healthy.json")
	e.smart(t, "sat", "/dev/sdc", "real/smart-usb-hdd-1-d-sat.json")
	e.smart(t, "sat", "/dev/sdd", "real/smart-usb-hdd-2-d-sat.json")
	// Captured without -d; smartctl detected the same type as the scan.
	e.smart(t, "sntasmedia", "/dev/sde", "real/smart-usb-nvme-ssd.json")
	return e
}

func TestRealUSBScanTypes(t *testing.T) {
	devs, err := parseScan(fixture(t, "real/scan-usb.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]struct {
		typ    string
		passed bool // passed on to smartctl with -d
	}{
		"/dev/sda": {"scsi", false}, "/dev/sdb": {"scsi", false},
		"/dev/sdc": {"sat", true}, "/dev/sdd": {"sat", true},
		"/dev/sde": {"sntasmedia", true}, "/dev/nvme0": {"nvme", true},
	}
	if len(devs) != len(want) {
		t.Errorf("%d devices, want %d", len(devs), len(want))
	}
	for _, d := range devs {
		w := want[d.Name]
		if d.Type != w.typ || helpfulType.MatchString(d.Type) != w.passed {
			t.Errorf("%s: type %q passed %v, want %+v", d.Name, d.Type, helpfulType.MatchString(d.Type), w)
		}
	}
}

func TestRealUSBDrives(t *testing.T) {
	e := realUSBEnv(t)
	st := e.svc.Status(context.Background())
	if len(st.Drives) != 6 {
		t.Fatalf("%d drives, want 6", len(st.Drives))
	}
	for _, c := range []struct {
		id, typ, transport string
		usb                bool
		rotation           int // 0: not checked
		temp               int
		hours              uint64
		// size is lsblk's: the WD bridges hide some sectors of the drive.
		size uint64
	}{
		{"sdc", TypeHDD, "usb", true, 5400, 26, 5680, 1000170586112},
		{"sdd", TypeHDD, "usb", true, 5200, 24, 3085, 2000365289472},
		{"sde", TypeNVMe, "usb", true, 0, 23, 81, 1000204886016},
		{"sda", TypeSSD, "sata", false, 0, 34, 19612, 480103981056},
	} {
		d := driveByID(t, st, c.id)
		if d.Type != c.typ || d.USB != c.usb || d.Transport != c.transport || d.Size != c.size {
			t.Errorf("%s: type %s usb %v transport %s size %d", c.id, d.Type, d.USB, d.Transport, d.Size)
		}
		if d.Smart.State != SmartStateOK || d.Smart.Passed == nil || !*d.Smart.Passed || d.Health.State != HealthOK || len(d.Health.Reasons) != 0 {
			t.Errorf("%s: smart %+v health %+v", c.id, d.Smart, d.Health)
		}
		if d.Temperature == nil || *d.Temperature != c.temp || d.PowerOnHours == nil || *d.PowerOnHours != c.hours {
			t.Errorf("%s: temperature %v hours %v", c.id, d.Temperature, d.PowerOnHours)
		}
		_, full := e.svc.Drive(context.Background(), c.id)
		if c.rotation != 0 && (full.Detail.RotationRate == nil || *full.Detail.RotationRate != c.rotation) {
			t.Errorf("%s: rotation rate %v, want %d", c.id, full.Detail.RotationRate, c.rotation)
		}
	}
	// One query per drive: no retry without -d is needed.
	if n := e.r.count(" -a "); n != 6 {
		t.Errorf("%d smartctl -a calls, want 6", n)
	}
}

// The HDD rules on real data: 45 °C and a pending sector are a warning.
func TestRealUSBHDDRules(t *testing.T) {
	res := parseSmart(fixture(t, "real/smart-usb-hdd-1.json"))
	ids := map[int]bool{}
	for _, a := range res.data.ATAAttributes.Table {
		ids[a.ID] = true
	}
	for id := range ataCounters {
		if !ids[id] {
			t.Errorf("attribute %d missing", id)
		}
	}
	for temp, want := range map[int]string{25: HealthOK, 44: HealthOK, 45: HealthWarning, 55: HealthCritical} {
		if got := classify(TypeHDD, res.data, &temp).State; got != want {
			t.Errorf("%d °C: %s, want %s", temp, got, want)
		}
	}
	for i := range res.data.ATAAttributes.Table {
		if a := &res.data.ATAAttributes.Table[i]; a.ID == 197 {
			*a.Raw.Value = 1
		}
	}
	if h := classify(TypeHDD, res.data, nil); reasonCodes(h) != "pending_sectors:warning" {
		t.Errorf("pending sector: %s", reasonCodes(h))
	}
}

// With -d sat and without -d the HDD bridges give the same kind of answer.
func TestRealUSBAutodetect(t *testing.T) {
	for _, f := range []string{"real/smart-usb-hdd-1", "real/smart-usb-hdd-2"} {
		for _, file := range []string{f + ".json", f + "-d-sat.json"} {
			r := parseSmart(fixture(t, file))
			if r.State != SmartStateOK || r.ExitStatus != 0 || r.data.Device.Type != "sat" || len(r.data.ATAAttributes.Table) != 17 {
				t.Errorf("%s: state %s exit %d type %s", file, r.State, r.ExitStatus, r.data.Device.Type)
			}
		}
	}
}

// A message with severity "warning" and exit status 0 is no error: the data
// counts, and the message is shown on the detail page.
func TestRealAttributeCheckWarning(t *testing.T) {
	const msg = "Warning: This result is based on an Attribute check."
	e := realUSBEnv(t)
	for _, file := range []string{"real/smart-usb-hdd-2.json", "real/smart-usb-hdd-2-d-sat.json"} {
		e.smart(t, "sat", "/dev/sdd", file)
		*e.clock = e.clock.Add(e.svc.ttl)
		_, d := e.svc.Drive(context.Background(), "sdd")
		if d.Smart.State != SmartStateOK || d.Smart.ExitStatus != 0 || d.Health.State != HealthOK {
			t.Errorf("%s: smart %+v health %+v", file, d.Smart, d.Health)
		}
		if len(d.Detail.Messages) != 1 || d.Detail.Messages[0] != msg {
			t.Errorf("%s: messages %q", file, d.Detail.Messages)
		}
	}
	if strings.Contains(e.log.String(), "level=WARN") {
		t.Errorf("log:\n%s", e.log)
	}
}

// A drive that really sleeps: standby, no values, and no second query. Every
// query has -n standby, so nothing wakes it.
func TestRealStandby(t *testing.T) {
	r := parseSmart(fixture(t, "real/smart-usb-hdd-1-standby.json"))
	if r.State != SmartStateStandby || r.ExitStatus != 2 {
		t.Fatalf("state %s exit %d", r.State, r.ExitStatus)
	}

	e := realUSBEnv(t)
	e.smart(t, "sat", "/dev/sdc", "real/smart-usb-hdd-1-standby.json")
	d := driveByID(t, e.svc.Status(context.Background()), "sdc")
	if d.Smart.State != SmartStateStandby || d.Health.State != HealthUnknown || d.Temperature != nil || d.PowerOnHours != nil {
		t.Errorf("smart %+v health %+v", d.Smart, d.Health)
	}
	// Without S.M.A.R.T. data the type comes from lsblk.
	if d.Type != TypeHDD || !d.USB {
		t.Errorf("type %s usb %v", d.Type, d.USB)
	}
	if e.r.count("/dev/sdc") != 1 || e.r.count(e.smartCmd("sat", "/dev/sdc")) != 1 {
		t.Errorf("calls %v", e.r.calls)
	}
	if all, quiet := e.r.count(" -a "), e.r.count(" -a -j -n standby "); all != quiet {
		t.Errorf("%d queries, only %d with -n standby", all, quiet)
	}
	if strings.Contains(e.log.String(), "level=WARN") {
		t.Errorf("a sleeping drive is logged as a problem:\n%s", e.log)
	}
}

// Asked with the wrong type, the NVMe bridge returns exit status 2 without
// data or message, a read error. The drive is then asked once more without
// -d; the read error stays unless that answer is better.
func TestRealUSBWrongType(t *testing.T) {
	const wrong = "real/smart-usb-nvme-ssd-d-sat.json"
	for _, c := range []struct {
		name, retry string // file of the answer without -d, "" for none
		state       string
		health      string
		exit        int
	}{
		{"retry has data", "real/smart-usb-nvme-ssd.json", SmartStateOK, HealthOK, 0},
		{"retry finds it asleep", "real/smart-usb-hdd-1-standby.json", SmartStateStandby, HealthUnknown, 2},
		{"retry fails too", wrong, SmartStateError, HealthUnknown, 2},
		{"retry without answer", "", SmartStateError, HealthUnknown, 2},
		{"retry says unsupported", "real/smart-sata-ssd-1-d-scsi.json", SmartStateError, HealthUnknown, 2},
	} {
		e := realUSBEnv(t)
		e.smart(t, "sntasmedia", "/dev/sde", wrong)
		if c.retry != "" {
			e.smart(t, "", "/dev/sde", c.retry)
		}
		d := driveByID(t, e.svc.Status(context.Background()), "sde")
		if d.Smart.State != c.state || d.Smart.ExitStatus != c.exit || d.Health.State != c.health {
			t.Errorf("%s: smart %+v health %+v", c.name, d.Smart, d.Health)
		}
		// Exactly two queries, both with -n standby.
		if e.r.count("/dev/sde") != 2 || e.r.count(" -n standby -d sntasmedia /dev/sde") != 1 || e.r.count(" -n standby /dev/sde") != 1 {
			t.Errorf("%s: calls %v", c.name, e.r.calls)
		}
	}
}

// No answer at all (e.g. a timeout on a failing drive) is not retried.
func TestNoRetryWithoutAnswer(t *testing.T) {
	e := realUSBEnv(t)
	e.r.set(e.smartCmd("sntasmedia", "/dev/sde"), nil, -1)
	d := driveByID(t, e.svc.Status(context.Background()), "sde")
	if d.Smart.State != SmartStateError || e.r.count("/dev/sde") != 1 {
		t.Errorf("smart %+v calls %v", d.Smart, e.r.calls)
	}
}

// "Unsupported" from the query without -d must not replace a read error: a
// drive that cannot be read would otherwise look like one without S.M.A.R.T.,
// without a warning (and without an alert, see internal/notify).
func TestUnsupportedDoesNotReplaceReadError(t *testing.T) {
	const unsupported = "real/smart-sata-ssd-1-d-scsi.json"
	if r := parseSmart(fixture(t, unsupported)); r.State != SmartStateUnsupported {
		t.Fatalf("fixture is %s, want unsupported", r.State)
	}
	e := realUSBEnv(t)
	e.smart(t, "sntasmedia", "/dev/sde", "real/smart-usb-nvme-ssd-d-sat.json") // read error
	e.smart(t, "", "/dev/sde", unsupported)
	d := driveByID(t, e.svc.Status(context.Background()), "sde")
	if d.Smart.State != SmartStateError {
		t.Errorf("state %s, want the read error", d.Smart.State)
	}
	if out := e.log.String(); !strings.Contains(out, "cannot read S.M.A.R.T. data of drive") || strings.Contains(out, "no S.M.A.R.T. support") {
		t.Errorf("log:\n%s", out)
	}
}
