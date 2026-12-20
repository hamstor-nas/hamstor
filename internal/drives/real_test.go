// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"context"
	"strings"
	"testing"
)

// Tests with the real, sanitized outputs in testdata/real/. The SATA file
// and lsblk-real.json describe the same device (sda): a USB stick that
// smartctl reports as SATA SSD behind a bridge ("[SAT]").

func realEnv(t *testing.T) *testEnv {
	e := newEnv(t)
	e.lsblk(fixture(t, "real/lsblk-real.json"))
	// No scan output of this machine exists; this scan entry mirrors the
	// devices of its smartctl outputs (/dev/sda type sat, /dev/nvme0 type
	// nvme). A real scan of another machine is in real/scan-sata-ssd-nvme.json.
	e.scan([]byte(`{"devices":[{"name":"/dev/sda","type":"sat","protocol":"ATA"},{"name":"/dev/nvme0","type":"nvme","protocol":"NVMe"}]}`))
	e.smart(t, "sat", "/dev/sda", "real/smart-sata-critical.json")
	e.smart(t, "nvme", "/dev/nvme0", "real/smart-nvme-healthy.json")
	return e
}

func TestRealLsblk(t *testing.T) {
	disks, err := parseLsblk(fixture(t, "real/lsblk-real.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(disks) != 2 || disks[0].Name != "sda" || disks[1].Name != "nvme0n1" {
		t.Fatalf("disks %+v", disks)
	}
	sda, nvme := disks[0], disks[1]
	if sda.Tran != "usb" || sda.Rota == nil || !*sda.Rota || sda.Size != 256087425024 || sda.Model != "Extreme Pro" {
		t.Errorf("sda %+v", sda)
	}
	// Children are walked recursively (part -> crypt -> lvm); pkname dm-0
	// of the lvm devices is not needed.
	members := strings.Join(nvme.Members, " ")
	for _, want := range []string{"/dev/nvme0n1p3", "/dev/mapper/lvmlmde", "/dev/mapper/lvmlmde-root", "/dev/mapper/lvmlmde-swap"} {
		if !strings.Contains(members, want) {
			t.Errorf("nvme0n1 members lack %s: %s", want, members)
		}
	}
}

func TestRealSATACriticalUSB(t *testing.T) {
	e := realEnv(t)
	st := e.svc.Status(context.Background())
	if !st.Available || st.Error != "" || len(st.Drives) != 2 {
		t.Fatalf("status %+v", st)
	}
	d := driveByID(t, st, "sda")
	// Exit status 24 with complete JSON: a result, not an error.
	if d.Smart.State != SmartStateOK || d.Smart.ExitStatus != 24 || d.Smart.Passed == nil || *d.Smart.Passed {
		t.Errorf("smart %+v", d.Smart)
	}
	if d.Health.State != HealthCritical {
		t.Errorf("health %+v, want critical", d.Health)
	}
	codes := reasonCodes(d.Health)
	for _, want := range []string{"smart_failed:critical", "attribute_failing:critical", "reallocated_sectors:warning"} {
		if !strings.Contains(codes, want) {
			t.Errorf("reasons %s lack %s", codes, want)
		}
	}
	var failing string
	for _, r := range d.Health.Reasons {
		if r.Code == ReasonAttributeFailing {
			failing = r.Attribute
		}
	}
	if failing != "Perc_Avail_Resrvd_Space" {
		t.Errorf("failing attribute %q, want 232 Perc_Avail_Resrvd_Space", failing)
	}
	// Type from rotation_rate 0 (SSD), although lsblk says rota=true.
	if d.Type != TypeSSD || !d.USB || d.Transport != "usb" {
		t.Errorf("type %q usb %v transport %q", d.Type, d.USB, d.Transport)
	}
	// 8 °C is shown but does not change the state; power-on hours are a
	// real 0, not missing.
	if d.Temperature == nil || *d.Temperature != 8 || strings.Contains(codes, ReasonTemperature) {
		t.Errorf("temperature %v reasons %s", d.Temperature, codes)
	}
	if d.PowerOnHours == nil || *d.PowerOnHours != 0 {
		t.Errorf("power-on hours %v, want a real 0", d.PowerOnHours)
	}
	// Joined by path with lsblk: same size and model from lsblk.
	if d.Size != 256087425024 || d.Model != "Extreme Pro" || d.Path != "/dev/sda" {
		t.Errorf("join %+v", d)
	}
	if d.Detail != nil {
		t.Error("list contains details")
	}
}

func TestRealSATADetail(t *testing.T) {
	e := realEnv(t)
	_, d := e.svc.Drive(context.Background(), "sda")
	if d == nil || d.Detail == nil {
		t.Fatal("no detail")
	}
	var temp *Attribute
	for i := range d.Detail.Attributes {
		if d.Detail.Attributes[i].ID == 194 {
			temp = &d.Detail.Attributes[i]
		}
	}
	// The raw string is shown, never the packed 48-bit raw value.
	if temp == nil || temp.Raw != "8 (Min/Max 0/33)" || strings.Contains(temp.Raw, "141733920776") {
		t.Errorf("attribute 194 %+v", temp)
	}
	if d.Detail.Protocol != "ATA" || d.Detail.RotationRate == nil || *d.Detail.RotationRate != 0 || len(d.Detail.Attributes) != 15 {
		t.Errorf("detail %+v", d.Detail)
	}
}

func TestRealNVMeHealthy(t *testing.T) {
	e := realEnv(t)
	st := e.svc.Status(context.Background())
	d := driveByID(t, st, "nvme0n1")
	// num_err_log_entries is 2398 on this healthy drive ("Invalid Field in
	// Command"); it must not affect the health.
	if d.Health.State != HealthOK || len(d.Health.Reasons) != 0 {
		t.Errorf("health %+v", d.Health)
	}
	if d.Type != TypeNVMe || d.Temperature == nil || *d.Temperature != 40 || d.PowerOnHours == nil || *d.PowerOnHours != 1027 {
		t.Errorf("drive %+v", d)
	}
	// The NVMe namespace nvme0n1 is queried through its controller
	// /dev/nvme0 from the scan.
	if e.r.count(e.smartCmd("nvme", "/dev/nvme0")) != 1 {
		t.Errorf("calls %v", e.r.calls)
	}
	_, det := e.svc.Drive(context.Background(), "nvme0n1")
	if det.Detail.NVMe == nil || *det.Detail.NVMe.ErrorLogEntries != 2398 || *det.Detail.ErrorLogCount != 2398 {
		t.Errorf("nvme detail %+v", det.Detail.NVMe)
	}
}
