// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"context"
	"strings"
	"testing"
)

func TestHandmadeList(t *testing.T) {
	e := handmade(t)
	st := e.svc.Status(context.Background())
	var ids []string
	for _, d := range st.Drives {
		ids = append(ids, d.ID)
	}
	// loop0, sr0 (rom) and zram0 are not drives.
	if strings.Join(ids, ",") != "sdb,sdc,sdd,sde,vda,nvme1n1" {
		t.Fatalf("drives %v", ids)
	}

	cases := []struct {
		id, smart, health, typ, reasons string
	}{
		{"sdb", SmartStateOK, HealthOK, TypeHDD, ""},
		{"sdc", SmartStateOK, HealthWarning, TypeHDD, "pending_sectors:warning,offline_uncorrectable:warning"},
		{"sdd", SmartStateStandby, HealthUnknown, TypeHDD, ""},
		// Exit status 192 (error log and self-test log bits) with valid JSON.
		{"sde", SmartStateOK, HealthOK, TypeHDD, ""},
		{"vda", SmartStateUnsupported, HealthUnknown, TypeHDD, ""},
		{"nvme1n1", SmartStateOK, HealthCritical, TypeNVMe,
			"smart_failed:critical,nvme_critical_warning:critical,nvme_media_errors:warning,nvme_percentage_used:warning,nvme_spare_low:critical"},
	}
	for _, c := range cases {
		d := driveByID(t, st, c.id)
		if d.Smart.State != c.smart || d.Health.State != c.health || d.Type != c.typ || reasonCodes(d.Health) != c.reasons {
			t.Errorf("%s: smart %s health %s type %s reasons %q", c.id, d.Smart.State, d.Health.State, d.Type, reasonCodes(d.Health))
		}
	}
	sdb := driveByID(t, st, "sdb")
	if sdb.Serial != "FAKE-0001" || sdb.Model != "WDC WD40EFRX-68N32N0" || *sdb.Temperature != 34 || *sdb.PowerOnHours != 12345 {
		t.Errorf("sdb %+v", sdb)
	}
}

func TestStandbyShowsNoValues(t *testing.T) {
	e := handmade(t)
	d := driveByID(t, e.svc.Status(context.Background()), "sdd")
	if d.Smart.State != SmartStateStandby || d.Temperature != nil || d.PowerOnHours != nil || d.Smart.Passed != nil || d.Smart.ExitStatus != 2 {
		t.Errorf("standby drive %+v", d)
	}
	// The drive was queried with -n standby (never woken).
	if e.r.count(" -n standby -d sat /dev/sdd") != 1 {
		t.Errorf("calls %v", e.r.calls)
	}
}

func TestExitStatusIsNotAnError(t *testing.T) {
	for _, tc := range []struct {
		file string
		exit int
		want string
	}{
		{"smart-exit-bits.json", 192, SmartStateOK},
		{"real/smart-sata-critical.json", 24, SmartStateOK},
		{"smart-nvme-critical-warning.json", 8, SmartStateOK},
		{"smart-standby.json", 2, SmartStateStandby},
		{"smart-qemu-no-smart.json", 4, SmartStateUnsupported},
	} {
		r := parseSmart(fixture(t, tc.file))
		if r.ExitStatus != tc.exit || r.State != tc.want {
			t.Errorf("%s: exit %d state %s, want %d %s", tc.file, r.ExitStatus, r.State, tc.exit, tc.want)
		}
	}
	// Only missing JSON, a command line error or a failed open without
	// data are errors.
	for in, want := range map[string]string{
		``:                               SmartStateError,
		`not json`:                       SmartStateError,
		`{"smartctl":{"exit_status":1}}`: SmartStateError,
		`{"smartctl":{"exit_status":2,"messages":[{"string":"Smartctl open device: /dev/sdz failed: No such device"}]}}`: SmartStateError,
		`{"smartctl":{"exit_status":0}}`: SmartStateNoData,
		// Supported but disabled, or objects without content: nothing to
		// judge, so neither "unsupported" nor healthy.
		`{"smartctl":{"exit_status":4},"smart_support":{"available":true,"enabled":false}}`:    SmartStateNoData,
		`{"smartctl":{"exit_status":4,"messages":[{"string":"SMART support is: Disabled"}]}}`:  SmartStateNoData,
		`{"smartctl":{"exit_status":4},"smart_status":{},"ata_smart_attributes":{"table":[]}}`: SmartStateNoData,
		`{"smartctl":{"exit_status":4},"nvme_smart_health_information_log":{}}`:                SmartStateNoData,
		`{"smartctl":{"exit_status":4},"smart_support":{"available":false}}`:                   SmartStateUnsupported,
		`{"smartctl":{"exit_status":64},"smart_status":{"passed":true}}`:                       SmartStateOK,
	} {
		if got := parseSmart([]byte(in)).State; got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

func TestHandmadeDetail(t *testing.T) {
	e := handmade(t)
	_, d := e.svc.Drive(context.Background(), "sde")
	if d == nil || d.Detail == nil {
		t.Fatal("no detail")
	}
	if len(d.Detail.SelfTests) != 2 || d.Detail.SelfTests[0].Status != "Completed: read failure" ||
		d.Detail.SelfTests[0].Passed == nil || *d.Detail.SelfTests[0].Passed || *d.Detail.ErrorLogCount != 3 {
		t.Errorf("detail %+v", d.Detail)
	}
	_, n := e.svc.Drive(context.Background(), "nvme1n1")
	if n.Detail.NVMe == nil || *n.Detail.NVMe.WarningTemp != 75 || *n.Detail.NVMe.CriticalTemp != 85 || len(n.Detail.SelfTests) != 1 {
		t.Errorf("nvme detail %+v", n.Detail)
	}
	_, q := e.svc.Drive(context.Background(), "vda")
	if q.Detail == nil || q.Smart.State != SmartStateUnsupported || q.Type != TypeHDD {
		t.Errorf("qemu drive %+v (type must follow lsblk rota, not SCSI rotation_rate 0)", q)
	}
}

func TestLsblkVariants(t *testing.T) {
	disks, err := parseLsblk(fixture(t, "lsblk-handmade.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range disks {
		if d.Name == "sdc" && (d.Rota == nil || !*d.Rota) {
			t.Error(`rota "1" (older lsblk) not read`)
		}
		if d.Name == "vda" && !strings.Contains(strings.Join(d.Members, " "), "/dev/mapper/vg-swap") {
			t.Errorf("vda members %v", d.Members)
		}
	}
	if _, err := parseLsblk([]byte("{")); err == nil {
		t.Error("invalid JSON accepted")
	}
	// Names and paths that do not fit are skipped.
	d, _ := parseLsblk([]byte(`{"blockdevices":[{"name":"sd a","path":"/dev/sd a","type":"disk"},{"name":"sdx","path":"/tmp/sdx","type":"disk"}]}`))
	if len(d) != 0 {
		t.Errorf("accepted %+v", d)
	}
}
