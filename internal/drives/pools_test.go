// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// fakeDev builds a fake /dev tree in a temp dir with real symlinks and
// returns an eval function that maps /dev/... into it and back, using the
// real filepath.EvalSymlinks.
func fakeDev(t *testing.T, files []string, links map[string]string) func(string) (string, error) {
	t.Helper()
	root := t.TempDir()
	for _, f := range files {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range links {
		p := filepath.Join(root, link)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}
	return func(p string) (string, error) {
		if !strings.HasPrefix(p, "/dev/") {
			return filepath.EvalSymlinks(p)
		}
		r, err := filepath.EvalSymlinks(filepath.Join(root, strings.TrimPrefix(p, "/dev/")))
		if err != nil {
			return "", err
		}
		return "/dev/" + strings.TrimPrefix(r, root+"/"), nil
	}
}

func TestPoolMapping(t *testing.T) {
	eval := fakeDev(t,
		[]string{"sdb", "sdb1", "sdb9", "sdc", "sdc1", "nvme1n1", "dm-0"},
		map[string]string{
			"disk/by-id/ata-WDC_FAKE-0001-part1": "../../sdb1",
			"disk/by-id/ata-WDC_FAKE-0002":       "../../sdc",
			"disk/by-id/nvme-FAKE-0003":          "../../nvme1n1",
			"mapper/vda5_crypt":                  "../dm-0",
			"disk/by-id/ata-GONE-part1":          "../../sdz1", // missing device
		})
	disks, err := parseLsblk(fixture(t, "lsblk-handmade.json"))
	if err != nil {
		t.Fatal(err)
	}
	vdevs := []PoolVdev{
		{Pool: "tank", Class: "data", Vdev: "mirror-0", Path: "/dev/disk/by-id/ata-WDC_FAKE-0001-part1", State: "ONLINE"},
		{Pool: "tank", Class: "data", Vdev: "mirror-0", Path: "/dev/disk/by-id/ata-WDC_FAKE-0002", State: "ONLINE"},
		{Pool: "tank", Class: "log", Vdev: "nvme-FAKE-0003", Path: "/dev/disk/by-id/nvme-FAKE-0003", State: "ONLINE"},
		{Pool: "secure", Class: "data", Vdev: "vda5_crypt", Path: "/dev/mapper/vda5_crypt", State: "ONLINE"},
		{Pool: "tank", Class: "data", Vdev: "mirror-0", Path: "/dev/disk/by-id/ata-GONE-part1", State: "UNAVAIL"},
		{Pool: "files", Class: "data", Vdev: "mirror-0", Path: "/var/tmp/zdisk-a", State: "ONLINE"},
	}
	uses := mapPools(disks, vdevs, eval)
	check := func(id, want string) {
		t.Helper()
		var got []string
		for _, u := range uses[id] {
			got = append(got, u.Pool+"/"+u.Class+"/"+u.Vdev+"/"+u.Device)
		}
		if strings.Join(got, ",") != want {
			t.Errorf("%s: %v, want %s", id, got, want)
		}
	}
	check("sdb", "tank/data/mirror-0/ata-WDC_FAKE-0001-part1")
	check("sdc", "tank/data/mirror-0/ata-WDC_FAKE-0002")
	check("nvme1n1", "tank/log/nvme-FAKE-0003/nvme-FAKE-0003")
	check("vda", "secure/data/vda5_crypt/vda5_crypt") // mapper device below a partition
	check("sdd", "")
	// File-backed and missing vdevs belong to no drive.
	total := 0
	for _, u := range uses {
		total += len(u)
	}
	if total != 4 {
		t.Errorf("%d uses, want 4: %+v", total, uses)
	}
}

func TestPoolVdevsFromZFS(t *testing.T) {
	st := zfs.Status{Available: true, Pools: []zfs.Pool{{Name: "tank", VdevGroups: []zfs.VdevGroup{
		{Class: "data", Vdevs: []zfs.Vdev{{Name: "mirror-0", Type: "mirror", Children: []zfs.Vdev{
			{Name: "a", Type: "disk", Path: "/dev/disk/by-id/a-part1", State: "ONLINE"},
			{Name: "replacing-1", Type: "replacing", Children: []zfs.Vdev{
				{Name: "b", Type: "disk", Path: "/dev/disk/by-id/b-part1", State: "ONLINE"},
				{Name: "c", Type: "disk", Path: "/dev/disk/by-id/c-part1", State: "ONLINE"}}}}}}},
		{Class: "cache", Vdevs: []zfs.Vdev{{Name: "d", Type: "disk", Path: "/dev/nvme0n1", State: "ONLINE"}}},
	}}}}
	got := PoolVdevsFromZFS(st)
	var s []string
	for _, v := range got {
		s = append(s, v.Class+":"+v.Vdev+":"+v.Path)
	}
	want := "data:mirror-0:/dev/disk/by-id/a-part1,data:mirror-0:/dev/disk/by-id/b-part1,data:mirror-0:/dev/disk/by-id/c-part1,cache:d:/dev/nvme0n1"
	if strings.Join(s, ",") != want {
		t.Errorf("got %v", s)
	}
	if PoolVdevsFromZFS(zfs.Status{Available: true, Error: "command_failed", Pools: st.Pools}) != nil {
		t.Error("stale pool data used for the mapping")
	}
}

func TestStatusShowsPools(t *testing.T) {
	e := handmade(t)
	e.svc.eval = fakeDev(t, []string{"sdb1"}, map[string]string{"disk/by-id/ata-WDC_FAKE-0001-part1": "../../sdb1"})
	e.pools = []PoolVdev{{Pool: "tank", Class: "data", Vdev: "mirror-0", Path: "/dev/disk/by-id/ata-WDC_FAKE-0001-part1", State: "ONLINE"}}
	d := driveByID(t, e.svc.Status(context.Background()), "sdb")
	if len(d.Pools) != 1 || d.Pools[0].Pool != "tank" || d.Pools[0].Vdev != "mirror-0" {
		t.Errorf("pools %+v", d.Pools)
	}
}
