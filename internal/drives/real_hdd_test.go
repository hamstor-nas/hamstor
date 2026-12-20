// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// Tests with the real, sanitized outputs of two identical internal SATA HDDs
// (sda, sdb: WD Red 2.5", 512e), see testdata/README.md.

// realHDDEnv uses the real scan (type scsi, so no -d) and smartctl output.
// The captured lsblk has no PATH column; the copy used here has it added.
func realHDDEnv(t *testing.T) *testEnv {
	e := newEnv(t)
	e.lsblk(fixture(t, "lsblk-sata-hdd-path.json"))
	e.scan(fixture(t, "real/scan-sata-hdd.json"))
	e.smart(t, "", "/dev/sda", "real/smart-sata-hdd-1.json")
	e.smart(t, "", "/dev/sdb", "real/smart-sata-hdd-2.json")
	e.smart(t, "", "/dev/sdc", "real/smart-sata-ssd-1.json") // not captured on this machine
	return e
}

func TestRealHDD(t *testing.T) {
	e := realHDDEnv(t)
	st := e.svc.Status(context.Background())
	if len(st.Drives) != 3 {
		t.Fatalf("%d drives, want 3", len(st.Drives))
	}
	for _, id := range []string{"sda", "sdb"} {
		d := driveByID(t, st, id)
		if d.Type != TypeHDD || d.Transport != "sata" || d.USB || d.Size != 1000204886016 {
			t.Errorf("%s: type %s transport %s usb %v size %d", id, d.Type, d.Transport, d.USB, d.Size)
		}
		if d.Smart.State != SmartStateOK || d.Smart.Passed == nil || !*d.Smart.Passed || d.Health.State != HealthOK || len(d.Health.Reasons) != 0 {
			t.Errorf("%s: smart %+v health %+v", id, d.Smart, d.Health)
		}
		if d.Temperature == nil || *d.Temperature != 32 || d.PowerOnHours == nil || *d.PowerOnHours == 0 {
			t.Errorf("%s: temperature %v hours %v", id, d.Temperature, d.PowerOnHours)
		}
		_, full := e.svc.Drive(context.Background(), id)
		if full.Detail == nil || full.Detail.RotationRate == nil || *full.Detail.RotationRate != 5400 || len(full.Detail.Attributes) != 17 {
			t.Errorf("%s: detail %+v", id, full.Detail)
		}
	}
	if e.r.count(" -d ") != 0 {
		t.Errorf("queried with -d: %v", e.r.calls)
	}
}

// The saved exit status is the one in the JSON.
func TestRealHDDExitStatus(t *testing.T) {
	for _, n := range []string{"1", "2"} {
		for _, k := range []string{"x", "h", "scterc", "standby"} {
			f := "real/smart-sata-hdd-" + n + "-" + k
			want := strings.TrimSpace(string(fixture(t, f+".exit")))
			if got := fmt.Sprintf("exit=%d", parseSmart(fixture(t, f+".json")).ExitStatus); got != want {
				t.Errorf("%s: %s, saved %s", f, got, want)
			}
		}
	}
}

// Standby comes from the message. The same exit status without it is a read
// error: it also means that the device could not be opened.
func TestRealHDDStandby(t *testing.T) {
	for _, n := range []string{"1", "2"} {
		b := fixture(t, "real/smart-sata-hdd-"+n+"-standby.json")
		if r := parseSmart(b); r.State != SmartStateStandby || r.ExitStatus != 2 {
			t.Errorf("drive %s: state %s exit %d", n, r.State, r.ExitStatus)
		}
		for name, msg := range map[string]string{"other message": "Smartctl open device: /dev/sda failed: Permission denied", "empty message": ""} {
			other := strings.Replace(string(b), "Device is in STANDBY mode, exit(2)", msg, 1)
			if other == string(b) {
				t.Fatal("message not found in the sample")
			}
			if r := parseSmart([]byte(other)); r.State != SmartStateError || r.ExitStatus != 2 {
				t.Errorf("drive %s, %s: state %s exit %d, want a read error", n, name, r.State, r.ExitStatus)
			}
		}
	}

	e := realHDDEnv(t)
	e.smart(t, "", "/dev/sda", "real/smart-sata-hdd-1-standby.json")
	d := driveByID(t, e.svc.Status(context.Background()), "sda")
	if d.Smart.State != SmartStateStandby || d.Health.State != HealthUnknown || d.Temperature != nil || d.Type != TypeHDD {
		t.Errorf("drive %+v", d)
	}
	if e.r.count("/dev/sda") != 1 {
		t.Errorf("asked again: %v", e.r.calls)
	}
}

// smartctl -a has the logs as "summary" and "standard", -x as "extended".
func TestRealHDDLogs(t *testing.T) {
	for _, c := range []struct {
		file               string
		tests, interrupted int
	}{
		{"real/smart-sata-hdd-1.json", 21, 2},
		{"real/smart-sata-hdd-1-x.json", 18, 2},
		{"real/smart-sata-hdd-2.json", 21, 3},
		{"real/smart-sata-hdd-2-x.json", 18, 3},
	} {
		t.Run(strings.TrimPrefix(c.file, "real/"), func(t *testing.T) {
			r := parseSmart(fixture(t, c.file))
			if r.State != SmartStateOK {
				t.Fatalf("state %s", r.State)
			}
			det := detail(r.data)
			if det.ErrorLogCount == nil || *det.ErrorLogCount != 0 {
				t.Errorf("error log count %v, want 0", det.ErrorLogCount)
			}
			if len(det.SelfTests) != c.tests {
				t.Errorf("%d self-tests, want %d", len(det.SelfTests), c.tests)
			}
			n := 0
			for _, s := range det.SelfTests {
				switch {
				case s.Status == "Interrupted (host reset)":
					n++
					// No "passed": neither passed nor failed.
					if s.Passed != nil {
						t.Errorf("interrupted test has passed=%v", *s.Passed)
					}
				case s.Passed == nil || !*s.Passed || s.Hours == nil:
					t.Errorf("self-test %+v", s)
				}
			}
			if n != c.interrupted {
				t.Errorf("%d interrupted tests, want %d", n, c.interrupted)
			}
		})
	}
}

// Only one of the two logs is used: no test twice, and an empty extended log
// does not hide the standard one.
func TestSelfTestLogs(t *testing.T) {
	const a, b = `{"table":[{"type":{"string":"A"},"status":{"string":"Interrupted (host reset)"}}]}`, `{"table":[{"type":{"string":"B"},"status":{"string":"ok","passed":true}}]}`
	for logs, want := range map[string]string{
		`{"standard":` + a + `}`:                                "A",
		`{"extended":` + b + `}`:                                "B",
		`{"standard":` + a + `,"extended":` + b + `}`:           "B",
		`{"standard":` + a + `,"extended":{"revision":1}}`:      "A",
		`{"standard":{"revision":1},"extended":{"revision":1}}`: "",
		`{}`: "",
	} {
		r := parseSmart([]byte(`{"smart_status":{"passed":true},"ata_smart_self_test_log":` + logs + `}`))
		var got string
		for _, s := range detail(r.data).SelfTests {
			got += s.Type
		}
		if got != want {
			t.Errorf("%s: %q, want %q", logs, got, want)
		}
	}
}

// lifetime_min is 0 on one drive, which is no measured value, and the
// temperature history has null entries. Only the current temperature counts.
func TestRealHDDTemperature(t *testing.T) {
	for file, c := range map[string]struct{ current, lifetimeMin int }{
		"real/smart-sata-hdd-1-x.json": {32, 0},
		"real/smart-sata-hdd-2-x.json": {31, 18},
	} {
		b := fixture(t, file)
		var raw struct {
			Temperature struct {
				LifetimeMin *int `json:"lifetime_min"`
			} `json:"temperature"`
			History struct {
				Table []*int `json:"table"`
			} `json:"ata_sct_temperature_history"`
		}
		if err := json.Unmarshal(b, &raw); err != nil {
			t.Fatal(err)
		}
		nulls := 0
		for _, v := range raw.History.Table {
			if v == nil {
				nulls++
			}
		}
		if raw.Temperature.LifetimeMin == nil || *raw.Temperature.LifetimeMin != c.lifetimeMin || nulls == 0 {
			t.Fatalf("%s: lifetime_min %v, %d null entries: not the expected sample", file, raw.Temperature.LifetimeMin, nulls)
		}

		d := buildDrive(disk{Name: "sda", Path: "/dev/sda"}, parseSmart(b), nil, true)
		if d.Temperature == nil || *d.Temperature != c.current || d.Health.State != HealthOK {
			t.Errorf("%s: temperature %v health %+v", file, d.Temperature, d.Health)
		}
		out, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		// If a minimum is ever shown, 0 has to be left out.
		if s := string(out); strings.Contains(s, "lifetime") || strings.Contains(s, "min_temp") || strings.Contains(s, "temperature_min") {
			t.Errorf("%s: a minimum temperature is passed on: %s", file, s)
		}
	}
}

// 512e, no TRIM, SCT ERC 7 s, security "frozen", APM 128: normal for such a
// drive, so none of it may change the health or produce a message.
func TestRealHDDProperties(t *testing.T) {
	var raw struct {
		Logical  int `json:"logical_block_size"`
		Physical int `json:"physical_block_size"`
		Trim     struct {
			Supported *bool `json:"supported"`
		} `json:"trim"`
		ERC struct {
			Read  struct{ Deciseconds int } `json:"read"`
			Write struct{ Deciseconds int } `json:"write"`
		} `json:"ata_sct_erc"`
		Security struct {
			Frozen bool `json:"frozen"`
		} `json:"ata_security"`
		APM struct {
			Level int `json:"level"`
		} `json:"ata_apm"`
	}
	for _, file := range []string{"real/smart-sata-hdd-1-x.json", "real/smart-sata-hdd-2-x.json"} {
		b := fixture(t, file)
		if err := json.Unmarshal(b, &raw); err != nil {
			t.Fatal(err)
		}
		if raw.Logical != 512 || raw.Physical != 4096 || raw.Trim.Supported == nil || *raw.Trim.Supported ||
			raw.ERC.Read.Deciseconds != 70 || raw.ERC.Write.Deciseconds != 70 || !raw.Security.Frozen || raw.APM.Level != 128 {
			t.Fatalf("%s: not the expected sample: %+v", file, raw)
		}
		d := buildDrive(disk{Name: "sda", Path: "/dev/sda"}, parseSmart(b), nil, true)
		if d.Type != TypeHDD || d.Smart.State != SmartStateOK || d.Health.State != HealthOK || len(d.Detail.Messages) != 0 {
			t.Errorf("%s: type %s smart %+v health %+v messages %q", file, d.Type, d.Smart, d.Health, d.Detail.Messages)
		}
	}
}

// Sizes in bytes as numbers, rota as boolean, sector sizes.
func TestRealHDDLsblk(t *testing.T) {
	disks, err := parseLsblk(fixture(t, "lsblk-sata-hdd-path.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range disks {
		if d.Rota == nil {
			t.Fatalf("%s: rota unknown", d.Name)
		}
		got = append(got, fmt.Sprintf("%s %s %d rota=%v %s %d", d.Name, d.Model, d.Size, *d.Rota, d.Tran, len(d.Members)))
	}
	want := "sda WDC WD10JFCX-68N6GN0 1000204886016 rota=true sata 4\n" +
		"sdb WDC WD10JFCX-68N6GN0 1000204886016 rota=true sata 4\n" +
		"sdc TS480GMTS420S 480103981056 rota=false sata 8"
	if strings.Join(got, "\n") != want {
		t.Errorf("disks:\n%s\nwant:\n%s", strings.Join(got, "\n"), want)
	}

	// The captured file itself: same values, and the logical sector size.
	var raw struct {
		Blockdevices []candidateDev `json:"blockdevices"`
	}
	if err := json.Unmarshal(fixture(t, "real/lsblk-sata-hdd.json"), &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw.Blockdevices) != 3 {
		t.Fatalf("%d devices", len(raw.Blockdevices))
	}
	for _, d := range raw.Blockdevices {
		if !d.Size.ok || !d.Rota.ok || d.Rota.v != (d.Name != "sdc") || !d.LogSec.ok || d.LogSec.v != 512 || len(d.Children) == 0 {
			t.Errorf("%s: %+v", d.Name, d)
		}
	}
}

// A pool with by-partuuid paths is found on its drives; no by-id name needed.
func TestRealHDDPoolByPartUUID(t *testing.T) {
	const id1, id2 = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
	e := realHDDEnv(t)
	e.svc.eval = fakeDev(t, []string{"sda", "sda1", "sdb", "sdb1", "sdc"}, map[string]string{
		"disk/by-partuuid/" + id1: "../../sda1", "disk/by-partuuid/" + id2: "../../sdb1"})
	e.pools = PoolVdevsFromZFS(zfs.Status{Available: true, Pools: []zfs.Pool{{Name: "hdd-mirror-1tb", VdevGroups: []zfs.VdevGroup{
		{Class: "data", Vdevs: []zfs.Vdev{{Name: "mirror-0", Type: "mirror", Children: []zfs.Vdev{
			{Name: id1, Type: "disk", Path: "/dev/disk/by-partuuid/" + id1, State: "OFFLINE"},
			{Name: id2, Type: "disk", Path: "/dev/disk/by-partuuid/" + id2, State: "ONLINE"}}}}}}}}})
	st := e.svc.Status(context.Background())
	for id, want := range map[string]string{
		"sda": "hdd-mirror-1tb mirror-0 " + id1 + " OFFLINE", "sdb": "hdd-mirror-1tb mirror-0 " + id2 + " ONLINE", "sdc": "",
	} {
		var got string
		for _, p := range driveByID(t, st, id).Pools {
			got += p.Pool + " " + p.Vdev + " " + p.Device + " " + p.State
		}
		if got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
}
