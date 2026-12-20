// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// candidateEnv answers lsblk from a fixture; links maps by-id names to
// devices.
func candidateEnv(t *testing.T, lsblk []byte, links map[string]string) *testEnv {
	t.Helper()
	e := newEnv(t)
	e.r.set(LsblkPath+" "+strings.Join(lsblkArgs, " "), lsblk, 0)
	e.svc.byIDList = func() ([]string, error) {
		var n []string
		for l := range links {
			n = append(n, l)
		}
		return n, nil
	}
	e.svc.eval = func(p string) (string, error) {
		if l, ok := strings.CutPrefix(p, ByIDDir+"/"); ok {
			if d, ok := links[l]; ok {
				return d, nil
			}
			return "", errors.New("no such link")
		}
		return p, nil
	}
	return e
}

func reasonsOf(t *testing.T, e *testEnv, st zfs.Status) map[string]string {
	t.Helper()
	disks, err := e.svc.Disks(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range disks {
		got[d.Name] = strings.TrimSuffix(d.Reason+":"+d.Detail, ":")
	}
	return got
}

// Real lsblk: the USB stick with Ventoy partitions and the NVMe drive with
// LUKS (the system disk).
func TestCandidatesReal(t *testing.T) {
	e := candidateEnv(t, fixture(t, "real/lsblk-real.json"), map[string]string{
		"usb-FAKE_STICK-0:0": "/dev/sda", "nvme-FAKE_DRIVE": "/dev/nvme0n1",
	})
	got := reasonsOf(t, e, zfs.Status{Available: true})
	if len(got) != 2 || got["sda"] != NotMounted || got["nvme0n1"] != NotSystemDisk {
		t.Errorf("reasons %v", got)
	}
}

// The same real devices without any mountpoint still are not eligible.
func TestCandidatesRealUnmounted(t *testing.T) {
	s := string(fixture(t, "real/lsblk-real.json"))
	for _, m := range []string{"/media/user/Ventoy", "/boot/efi", "/boot", "/", "[SWAP]"} {
		s = strings.ReplaceAll(s, `"`+m+`"`, "null")
	}
	e := candidateEnv(t, []byte(s), map[string]string{"usb-FAKE": "/dev/sda", "nvme-FAKE": "/dev/nvme0n1"})
	got := reasonsOf(t, e, zfs.Status{Available: true})
	if got["sda"] != NotPartitions || got["nvme0n1"] != NotEncrypted {
		t.Errorf("reasons %v", got)
	}
}

func TestCandidatesHandmade(t *testing.T) {
	links := map[string]string{}
	for _, d := range "abcdfghijkl" { // sde has no by-id name
		links["ata-FAKE_sd"+string(d)] = "/dev/sd" + string(d)
	}
	links["ata-FAKE_sdd-part1"] = "/dev/sdd1"
	e := candidateEnv(t, fixture(t, "lsblk-candidates-handmade.json"), links)
	st := zfs.Status{Available: true, Pools: []zfs.Pool{{Name: "tank", VdevGroups: []zfs.VdevGroup{{Class: zfs.ClassData,
		Vdevs: []zfs.Vdev{{Name: "x", Type: "disk", State: "ONLINE", Path: ByIDDir + "/ata-FAKE_sdd-part1"}}}}}}}
	want := map[string]string{
		"sda": NotSystemDisk, "sdb": "", "sdc": NotZFSLabel, "sdd": NotInPool + ":tank", "sde": NotByID,
		"sdf": NotPartitions, "sdg": NotSignature + ":ext4", "sdh": NotPartitionTable, "sdi": NotMedium,
		"sdj": NotEncrypted, "sdk": NotReadOnly, "sdl": NotInUse,
	}
	got := reasonsOf(t, e, st)
	if len(got) != len(want) {
		t.Errorf("%d disks, want %d", len(got), len(want))
	}
	for n, w := range want {
		if got[n] != w {
			t.Errorf("%s: %q, want %q", n, got[n], w)
		}
	}
	// Not imported: the label alone rules it out.
	if got := reasonsOf(t, e, zfs.Status{Available: true}); got["sdd"] != NotZFSLabel {
		t.Errorf("exported pool disk: %q", got["sdd"])
	}
}

func TestCandidatesByID(t *testing.T) {
	links := map[string]string{
		"ata-FAKE_A": "/dev/sda", "wwn-0x5000": "/dev/sda", "wwn-0x5000-part1": "/dev/sda1",
		"nvme-eui.0011": "/dev/nvme0n1", "nvme-FAKE_B": "/dev/nvme0n1",
		"dm-name-x": "/dev/sdb", "lvm-pv-uuid-x": "/dev/sdb",
		"ata-bad name": "/dev/sdc", "ata-q'uote": "/dev/sdc",
	}
	var names []string
	for n := range links {
		names = append(names, n)
	}
	eval := func(p string) (string, error) { return links[strings.TrimPrefix(p, ByIDDir+"/")], nil }
	got := byIDNames(ByIDDir, names, eval)
	if len(got) != 2 || got["/dev/sda"] != ByIDDir+"/wwn-0x5000" || got["/dev/nvme0n1"] != ByIDDir+"/nvme-FAKE_B" {
		t.Errorf("names %v", got)
	}
}

// Unusable answers are errors, never "clean".
func TestCandidatesFailSafe(t *testing.T) {
	for _, out := range []string{``, `garbage`,
		`{"blockdevices":[{"name":"sdb","path":"/dev/sdb","type":"disk","size":1,"mountpoints":{"a":1}}]}`} {
		e := candidateEnv(t, []byte(out), nil)
		if d, err := e.svc.Disks(context.Background(), zfs.Status{Available: true}); err == nil {
			t.Errorf("%q: %+v", out, d)
		}
	}
	e := candidateEnv(t, fixture(t, "lsblk-candidates-handmade.json"), nil)
	e.svc.byIDList = func() ([]string, error) { return nil, errors.New("io") }
	if _, err := e.svc.Disks(context.Background(), zfs.Status{Available: true}); err == nil {
		t.Error("by-id failure ignored")
	}
}

func TestCandidatesType(t *testing.T) {
	const lsblk = `{"blockdevices":[
 {"name":"sda","path":"/dev/sda","type":"disk","size":9,"rota":false,"tran":"sata","log-sec":512},
 {"name":"sdb","path":"/dev/sdb","type":"disk","size":9,"rota":true,"tran":"sata","log-sec":4096},
 {"name":"sdc","path":"/dev/sdc","type":"disk","size":9,"rota":false,"tran":"usb"},
 {"name":"sdd","path":"/dev/sdd","type":"disk","size":9,"tran":"sata"},
 {"name":"sde","path":"/dev/sde","type":"disk","size":9,"rota":true,"tran":"sata"},
 {"name":"nvme0n1","path":"/dev/nvme0n1","type":"disk","size":9,"rota":false,"tran":"nvme","log-sec":"512"},
 {"name":"mmcblk0","path":"/dev/mmcblk0","type":"disk","size":9,"rota":false,"tran":"mmc"}]}`
	e := candidateEnv(t, []byte(lsblk), nil)
	// sde: smartctl says SSD, the kernel says it rotates.
	rate := 0
	sd := &smartJSON{}
	sd.RotationRate, sd.Device.Protocol = &rate, "ATA"
	e.svc.cache["sde"] = &cacheEntry{res: smartResult{State: SmartStateOK, data: sd}}
	disks, err := e.svc.Disks(context.Background(), zfs.Status{Available: true})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]zfs.Disk{
		"sda": {Type: "ssd", LogicalSector: 512}, "sdb": {Type: "hdd", LogicalSector: 4096}, "sdc": {Type: "ssd", USB: true},
		"sdd": {Type: "unknown"}, "sde": {Type: "unknown"}, "nvme0n1": {Type: "nvme", LogicalSector: 512}, "mmcblk0": {Type: "unknown"},
	}
	for _, d := range disks {
		if w := want[d.Name]; d.Type != w.Type || d.USB != w.USB || d.LogicalSector != w.LogicalSector {
			t.Errorf("%s: type %s usb %v sector %d, want %+v", d.Name, d.Type, d.USB, d.LogicalSector, w)
		}
	}
	if len(disks) != len(want) || e.r.count("smartctl") != 0 {
		t.Errorf("%d disks, %d smartctl calls", len(disks), e.r.count("smartctl"))
	}
}

// Swap on a partition and an EFI partition (mounted or not) rule a disk out.
func TestCandidatesSwapAndEFI(t *testing.T) {
	const disk = `{"blockdevices":[{"name":"sda","path":"/dev/sda","type":"disk","size":9,"children":[
 {"name":"sda1","path":"/dev/sda1","type":"part","size":8,"fstype":"%f","mountpoints":[%m]}]}]}`
	for _, tc := range []struct{ fstype, mount, want string }{
		{"swap", `"[SWAP]"`, NotSystemDisk},
		{"vfat", `"/boot/efi"`, NotSystemDisk},
		{"vfat", `null`, NotPartitions},
		{"ext4", `"/mnt/data"`, NotMounted},
	} {
		out := strings.NewReplacer("%f", tc.fstype, "%m", tc.mount).Replace(disk)
		e := candidateEnv(t, []byte(out), map[string]string{"ata-FAKE": "/dev/sda"})
		if got := reasonsOf(t, e, zfs.Status{Available: true}); got["sda"] != tc.want {
			t.Errorf("%s at %s: %q, want %q", tc.fstype, tc.mount, got["sda"], tc.want)
		}
	}
}
