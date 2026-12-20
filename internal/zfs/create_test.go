// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

func TestValidNewPoolName(t *testing.T) {
	for _, n := range []string{"tank", "a", "Tank_1", "my-pool.2:x", "c", "cx1", "logs", "special1", "cache2", strings.Repeat("a", 64)} {
		if !ValidNewPoolName(n) {
			t.Errorf("%q refused", n)
		}
	}
	for _, n := range []string{"", " ", "-f", "--help", "1tank", "_tank", ".tank", "tank ", " tank", "my tank", "tank/data", "tank@x", "tank\n", "tank\x00",
		"tank;reboot", "$(id)", "`id`", "../etc", "tänk", "tank%41", "tank'", `tank"`, "tank*", "-o", "tank,x", "tank=1",
		"mirror", "mirror-0", "mirrors", "raidz", "raidz1", "raidz2", "raidz3", "draid", "draid2", "spare", "spares", "log", "cache", "special", "dedup",
		"c0", "c1t0d0", "c9x", strings.Repeat("a", 65)} {
		if ValidNewPoolName(n) {
			t.Errorf("%q accepted", n)
		}
	}
}

func TestValidMountpoint(t *testing.T) {
	for _, p := range []string{"/tank", "/mnt/tank", "/home/data", "/srv", "/srv/a/b", "/media/x", "/opt/data", "/usrdata", "/boots", "/mnt/a-b_c.d:e@f+g", "/mnt/..a", "/homes", "/var2"} {
		if !ValidMountpoint(p) {
			t.Errorf("%q refused", p)
		}
	}
	bad := []string{"", "tank", "./tank", "-o", "-f /x", "//", "//etc", "/tank/", "/a//b", "/..", "/mnt/..", "/mnt/../etc", "/mnt/./x", "/.", "/mnt/x/..",
		"/mnt/a b", "/mnt/a\nb", "/mnt/a\x00", "/mnt/$(id)", "/mnt/`id`", "/mnt/a;b", "/mnt/a'b", `/mnt/a"b`, `/mnt\x`, "/mnt/ä", "/mnt/%2e%2e", "~/x", "none", "legacy",
		"/mnt/" + strings.Repeat("a", 255)}
	bad = append(bad, mountForbiddenItself...)
	for _, f := range mountForbidden {
		bad = append(bad, f, f+"/x", f+"/x/y")
	}
	// The directories the owner asked for, in case a list above changes.
	for _, f := range []string{"/boot", "/etc", "/usr", "/var", "/proc", "/sys", "/dev", "/run", "/root"} {
		bad = append(bad, f, f+"/sub")
	}
	bad = append(bad, "/", "/home")
	for _, p := range bad {
		if ValidMountpoint(p) {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestMountpointState(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(dir+"/empty", 0o755))
	must(os.Mkdir(dir+"/full", 0o755))
	must(os.WriteFile(dir+"/full/x", nil, 0o644))
	must(os.WriteFile(dir+"/file", nil, 0o644))
	must(os.Mkdir(dir+"/system", 0o755))
	must(os.Symlink(dir+"/system", dir+"/link"))
	must(os.Symlink(dir+"/empty", dir+"/good-link"))
	must(os.Symlink(dir+"/nowhere", dir+"/dangling"))
	allowed := func(p string) bool { return p != dir+"/system" && !strings.HasPrefix(p, dir+"/system/") }
	for p, want := range map[string]string{
		"/empty": "", "/new": "", "/new/a/b": "", "/good-link": "", "/good-link/new": "",
		"/full": CodeMountpointNotEmpty, "/file": CodeMountpointNotEmpty, "/link": CodeInvalidMountpoint, "/link/new/x": CodeInvalidMountpoint,
		"/dangling": CodeInvalidMountpoint, "/dangling/x": CodeInvalidMountpoint, "/file/x": CodeInvalidMountpoint,
	} {
		if got := mountpointState(dir+p, allowed); got != want {
			t.Errorf("%s: %q, want %q", p, got, want)
		}
	}
	if got := mountpointState("/proc", func(string) bool { return true }); got != CodeMountpointInUse {
		t.Errorf("mount point: %q", got)
	}
}

func compatDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{
		"openzfs-2.1-linux": "# comment lacks nothing\nlz4_compress\nzstd_compress, large_dnode # x\n",
		"zol-0.8":           "lz4_compress\nlarge_dnode\n# zstd_compress\n",
		"grub2":             "lz4_compress\n",
		".hidden":           "lz4_compress\n", "-f": "lz4_compress\n", "a b": "x", "a,b": "x",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"ubuntu-22.04": "openzfs-2.1-linux", "broken": "nowhere"} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCompatibilitySets(t *testing.T) {
	got := []string{}
	for _, c := range compatibilitySets(compatDir(t)) {
		got = append(got, c.Name+":"+strings.Join(c.Missing, "+"))
	}
	if want := "grub2:zstd_compress+large_dnode openzfs-2.1-linux: ubuntu-22.04: zol-0.8:zstd_compress"; strings.Join(got, " ") != want {
		t.Errorf("%v, want %s", got, want)
	}
	if got := compatibilitySets("/nonexistent"); got == nil || len(got) != 0 {
		t.Errorf("missing directory: %v", got)
	}
}

func TestResolveOptions(t *testing.T) {
	sets := compatibilitySets(compatDir(t))
	o, ae := resolveOptions(CreateOptions{}, "tank", sets)
	if ae != nil || o != (CreateOptions{Ashift: 12, Compression: "lz4", Mountpoint: "/tank"}) {
		t.Errorf("defaults: %+v %v", o, ae)
	}
	for _, tc := range []struct {
		pool string
		o    CreateOptions
		want string
	}{
		{"tank", CreateOptions{Ashift: 13, Compression: "zstd", Autotrim: "on", Mountpoint: "/mnt/x", Compatibility: "openzfs-2.1-linux"}, ""},
		{"tank", CreateOptions{Compression: "off", Autotrim: "off", Compatibility: "zol-0.8"}, ""},
		{"tank", CreateOptions{Ashift: 9}, CodeInvalidOption},
		{"tank", CreateOptions{Ashift: -1}, CodeInvalidOption},
		{"tank", CreateOptions{Compression: "gzip"}, CodeInvalidOption},
		{"tank", CreateOptions{Compression: "lz4 -f"}, CodeInvalidOption},
		{"tank", CreateOptions{Autotrim: "yes"}, CodeInvalidOption},
		{"tank", CreateOptions{Mountpoint: "/etc/x"}, CodeInvalidMountpoint},
		// The default mountpoint is checked as well.
		{"home", CreateOptions{}, CodeInvalidMountpoint},
		{"usr", CreateOptions{}, CodeInvalidMountpoint},
		{"home", CreateOptions{Mountpoint: "/mnt/home"}, ""},
		{"tank", CreateOptions{Compatibility: "nosuch"}, CodeUnknownCompatibility},
		{"tank", CreateOptions{Compatibility: "../zol-0.8"}, CodeUnknownCompatibility},
		{"tank", CreateOptions{Compatibility: "zol-0.8,grub2"}, CodeUnknownCompatibility},
		{"tank", CreateOptions{Compatibility: "off"}, CodeUnknownCompatibility},
		{"tank", CreateOptions{Compatibility: "-f"}, CodeUnknownCompatibility},
		{"tank", CreateOptions{Compatibility: "grub2"}, CodeCompatibilityFeature},
		{"tank", CreateOptions{Compatibility: "zol-0.8", Compression: "zstd"}, CodeCompatibilityFeature},
	} {
		_, ae := resolveOptions(tc.o, tc.pool, sets)
		got := ""
		if ae != nil {
			got = ae.code
		}
		if got != tc.want {
			t.Errorf("%s %+v: %q, want %q", tc.pool, tc.o, got, tc.want)
		}
	}
}

func TestCreateArgs(t *testing.T) {
	const fixed = " -O acltype=posixacl -O xattr=sa -O dnodesize=auto -O atime=off "
	def := CreateOptions{Ashift: 12, Compression: "lz4", Autotrim: "off", Mountpoint: "/tank"}
	paths := []string{"/dev/disk/by-id/a", "/dev/disk/by-id/b"}
	for _, tc := range []struct {
		layout string
		o      CreateOptions
		want   string
	}{
		{"stripe", def, "create -o ashift=12 -o autotrim=off -O compression=lz4" + fixed + "-m /tank tank /dev/disk/by-id/a /dev/disk/by-id/b"},
		{"mirror", def, "create -o ashift=12 -o autotrim=off -O compression=lz4" + fixed + "-m /tank tank mirror /dev/disk/by-id/a /dev/disk/by-id/b"},
		{"raidz1", def, "create -o ashift=12 -o autotrim=off -O compression=lz4" + fixed + "-m /tank tank raidz1 /dev/disk/by-id/a /dev/disk/by-id/b"},
		{"raidz2", def, "create -o ashift=12 -o autotrim=off -O compression=lz4" + fixed + "-m /tank tank raidz2 /dev/disk/by-id/a /dev/disk/by-id/b"},
		{"raidz3", def, "create -o ashift=12 -o autotrim=off -O compression=lz4" + fixed + "-m /tank tank raidz3 /dev/disk/by-id/a /dev/disk/by-id/b"},
		{"mirror", CreateOptions{Ashift: 13, Compression: "zstd", Autotrim: "on", Mountpoint: "/mnt/t", Compatibility: "zol-0.8"},
			"create -o ashift=13 -o autotrim=on -o compatibility=zol-0.8 -O compression=zstd" + fixed + "-m /mnt/t tank mirror /dev/disk/by-id/a /dev/disk/by-id/b"},
		{"mirror", CreateOptions{Ashift: 12, Compression: "off", Autotrim: "off", Mountpoint: "/tank"},
			"create -o ashift=12 -o autotrim=off -O compression=off" + fixed + "-m /tank tank mirror /dev/disk/by-id/a /dev/disk/by-id/b"},
	} {
		args := createArgs("tank", tc.layout, tc.o, paths)
		if got := strings.Join(args, " "); got != tc.want {
			t.Errorf("%s:\n%s\nwant\n%s", tc.layout, got, tc.want)
		}
		if slices.Contains(args, "-f") {
			t.Error("forced")
		}
	}
	// Not set: dedup, encryption, normalization.
	all := strings.Join(createArgs("tank", "mirror", def, paths), " ")
	for _, no := range []string{"dedup", "encryption", "normalization"} {
		if strings.Contains(all, no) {
			t.Errorf("sets %s", no)
		}
	}
}

func TestAutotrimReason(t *testing.T) {
	ssd, nvme, hdd, unknown := Disk{Type: "ssd"}, Disk{Type: "nvme"}, Disk{Type: "hdd"}, Disk{Type: "unknown"}
	usbSSD, usbNVMe := Disk{Type: "ssd", USB: true}, Disk{Type: "nvme", USB: true}
	for _, tc := range []struct {
		disks []Disk
		want  string
	}{
		{[]Disk{ssd, ssd}, ""}, {[]Disk{nvme}, ""}, {[]Disk{ssd, nvme}, ""},
		{[]Disk{ssd, hdd}, AutotrimHDD}, {[]Disk{hdd, unknown}, AutotrimHDD}, {[]Disk{unknown, hdd}, AutotrimHDD},
		{[]Disk{ssd, unknown}, AutotrimUnknown}, {[]Disk{{}}, AutotrimUnknown}, {nil, AutotrimUnknown},
		{[]Disk{usbSSD}, AutotrimUSB}, {[]Disk{usbNVMe, ssd}, AutotrimUSB}, {[]Disk{hdd, usbSSD}, AutotrimUSB},
	} {
		if got := autotrimReason(tc.disks); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.disks, got, tc.want)
		}
	}
}

func TestCreateWarnings(t *testing.T) {
	const gib = 1 << 30
	for _, tc := range []struct {
		layout string
		disks  []Disk
		want   string
	}{
		{"mirror", []Disk{{Size: gib}, {Size: gib + 16<<20}}, ""},
		{"mirror", []Disk{{Size: gib}, {Size: gib + 16<<20 + 1}}, WarnSizesRefused},
		{"raidz1", []Disk{{Size: 2 * gib}, {Size: gib}, {Size: 2 * gib}}, WarnSizesRefused},
		{"stripe", []Disk{{Size: 100 * gib}, {Size: 96 * gib}}, WarnNoRedundancy},
		{"stripe", []Disk{{Size: 100 * gib}, {Size: 94 * gib}}, WarnNoRedundancy + " " + WarnSizes},
		{"stripe", []Disk{{Size: gib}}, WarnNoRedundancy},
		{"mirror", []Disk{{Size: gib, LogicalSector: 512}, {Size: gib, LogicalSector: 4096}}, WarnSectors},
		{"mirror", []Disk{{Size: gib, LogicalSector: 512}, {Size: gib}}, ""},
	} {
		if got := strings.Join(createWarnings(tc.layout, tc.disks), " "); got != tc.want {
			t.Errorf("%s %+v: %q, want %q", tc.layout, tc.disks, got, tc.want)
		}
	}
}

// The disks of createEnv. The by-id names carry a serial number on purpose.
const (
	byIDA = "/dev/disk/by-id/ata-FAKE_FAKE-SERIAL-9"
	byIDB = "/dev/disk/by-id/ata-FAKE_FAKE-SERIAL-91"
)

func createDisks() []Disk {
	const size = 4e12
	return []Disk{
		{Name: "sda", Model: "SYSTEM", Size: size, ID: "system", ByID: "/dev/disk/by-id/ata-SYS", Reason: "system_disk"},
		{Name: "sdb", Model: "FAKE", Serial: fakeSerial, Size: size, Type: "ssd", ID: "a", ByID: byIDA},
		{Name: "sdc", Model: "FAKE", Serial: fakeSerial + "1", Size: size, Type: "ssd", ID: "b", ByID: byIDB},
		{Name: "sdd", Model: "FAKE", Size: size, Type: "hdd", ID: "c", ByID: "/dev/disk/by-id/wwn-0x3"},
		{Name: "sde", Size: size, Type: "ssd", USB: true, ID: "usb", ByID: "/dev/disk/by-id/usb-FAKE"},
		{Name: "sdf", Size: size, ID: "mounted", ByID: "/dev/disk/by-id/ata-M", Reason: "mounted"},
		{Name: "sdg", Size: size, ID: "ext4", ByID: "/dev/disk/by-id/ata-E", Reason: "has_signature", Detail: "ext4"},
		{Name: "sdh", Size: size, Reason: "no_by_id"},
		{Name: "sdi", Size: size, ID: "badpath", ByID: "/dev/sdi"},
	}
}

func createEnv(t *testing.T) *actionEnv {
	t.Helper()
	e := newActionEnv(t, "real/healthy")
	e.actions.compatDir = compatDir(t)
	e.actions.mountState = func(string) string { return "" }
	e.actions.SetDisks(func(context.Context, Status) ([]Disk, error) { return createDisks(), nil })
	return e
}

// createBody is a request for a mirror of a and b, changed by mod.
func createBody(t *testing.T, mod func(map[string]any)) string {
	t.Helper()
	m := map[string]any{"name": "data", "layout": "mirror", "devices": []string{"a", "b"}, "confirm": true, "confirm_name": "data"}
	if mod != nil {
		mod(m)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (e *actionEnv) create(t *testing.T, mod func(map[string]any)) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(http.MethodPost, "/api/pools", createBody(t, mod))
}

func (e *actionEnv) createCalls() []string {
	e.runner.mu.Lock()
	defer e.runner.mu.Unlock()
	var c []string
	for _, call := range e.runner.calls {
		if strings.Contains(call, " create ") {
			c = append(c, call)
		}
	}
	return c
}

var mirrorArgs = createArgs("data", "mirror", CreateOptions{Ashift: 12, Compression: "lz4", Autotrim: "on", Mountpoint: "/data"}, []string{byIDA, byIDB})

func TestCreateDryRun(t *testing.T) {
	e := createEnv(t)
	rec := e.create(t, func(m map[string]any) {
		m["dry_run"] = true
		delete(m, "confirm")
		delete(m, "confirm_name")
	})
	var p CreatePreview
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if p.Command != preview(e.zpool, mirrorArgs) || p.Confirm != ConfirmTyped || p.Pool != "data" || p.Options.Autotrim != "on" || len(p.Devices) != 2 || p.Devices[1].Device != "sdc" {
		t.Errorf("preview %+v", p)
	}
	if c := e.createCalls(); len(c) != 0 || e.audit.Len() != 0 {
		t.Errorf("dry run ran %v, audit %s", c, e.audit)
	}
	// Outside the command: no serial numbers, no by-id names.
	p.Command = ""
	if b, _ := json.Marshal(p); strings.Contains(string(b), "FAKE-SERIAL") || strings.Contains(string(b), "by-id") {
		t.Errorf("preview names the disk: %s", b)
	}
}

func TestCreateRun(t *testing.T) {
	e := createEnv(t)
	e.runner.set(e.zpool, mirrorArgs, nil, nil)
	refreshed := 0
	e.actions.SetRefresh(func() { refreshed++ })
	rec := e.create(t, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "warning") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if c := e.createCalls(); len(c) != 1 || c[0] != commandName(e.zpool, mirrorArgs) {
		t.Errorf("ran %v", c)
	}
	wantAudit(t, e, "action=zfs.pool.create target=data layout=mirror devices=sdb,sdc ashift=12 autotrim=on compatibility=unset compression=lz4 "+
		"acltype=posixacl xattr=sa dnodesize=auto atime=off mountpoint=/data result=success")
	noDeviceIDs(t, e)
	if refreshed != 1 || len(e.actions.busy) != 0 {
		t.Errorf("refreshed %d times, locks %v", refreshed, e.actions.busy)
	}
}

func TestCreateRefusals(t *testing.T) {
	opt := func(k string, v any) func(map[string]any) {
		return func(m map[string]any) { m["options"] = map[string]any{k: v} }
	}
	set := func(k string, v any) func(map[string]any) { return func(m map[string]any) { m[k] = v } }
	for _, tc := range []struct {
		name    string
		mod     func(map[string]any)
		status  int
		code    string
		device  string
		audited bool
	}{
		{"unknown field with a path", set("paths", []string{"/dev/sdb"}), 400, "bad_request", "", false},
		{"invalid name", set("name", "-f"), 400, CodeInvalidPoolName, "", false},
		{"reserved name", set("name", "cache"), 400, CodeInvalidPoolName, "", false},
		{"existing pool", func(m map[string]any) { m["name"], m["confirm_name"] = "tank", "tank" }, 409, CodePoolNameConflict, "", true},
		{"unknown layout", set("layout", "draid"), 400, CodeInvalidLayout, "", true},
		{"mirror of one", set("devices", []string{"a"}), 400, CodeNotEnoughDisks, "", true},
		{"raidz1 of two", set("layout", "raidz1"), 400, CodeNotEnoughDisks, "", true},
		{"no disks", set("devices", []string{}), 400, CodeNotEnoughDisks, "", true},
		{"same disk twice", set("devices", []string{"a", "a"}), 400, CodeDuplicateDevice, "", true},
		{"by-id path", set("devices", []string{"a", byIDB}), 404, CodeDeviceNotFound, "", true},
		{"kernel name", set("devices", []string{"a", "sdc"}), 404, CodeDeviceNotFound, "", true},
		{"kernel path", set("devices", []string{"a", "/dev/sdc"}), 404, CodeDeviceNotFound, "", true},
		{"empty ID (no by-id)", set("devices", []string{"a", ""}), 404, CodeDeviceNotFound, "", true},
		{"system disk", set("devices", []string{"a", "system"}), 409, CodeDeviceNotEligible, "sda", true},
		{"mounted", set("devices", []string{"a", "mounted"}), 409, CodeDeviceNotEligible, "sdf", true},
		{"filesystem", set("devices", []string{"a", "ext4"}), 409, CodeDeviceNotEligible, "sdg", true},
		{"path outside by-id", set("devices", []string{"a", "badpath"}), 409, CodeDeviceNotEligible, "sdi", true},
		{"USB not confirmed", set("devices", []string{"a", "usb"}), 400, CodeUSBNotConfirmed, "", true},
		{"ashift", opt("ashift", 9), 400, CodeInvalidOption, "", true},
		{"mountpoint", opt("mountpoint", "/etc"), 400, CodeInvalidMountpoint, "", true},
		{"option that is not offered", opt("dedup", "on"), 400, "bad_request", "", false},
		{"default mountpoint", func(m map[string]any) { m["name"], m["confirm_name"] = "home", "home" }, 400, CodeInvalidMountpoint, "", true},
		{"compatibility set without a needed feature", opt("compatibility", "grub2"), 400, CodeCompatibilityFeature, "", true},
		{"compatibility", opt("compatibility", "../x"), 400, CodeUnknownCompatibility, "", true},
		{"not confirmed", set("confirm", false), 400, CodeConfirmationRequired, "", true},
		{"no name typed", set("confirm_name", ""), 400, CodeConfirmationRequired, "", true},
		{"wrong name typed", set("confirm_name", "Data"), 400, CodeConfirmationMismatch, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := createEnv(t)
			rec := e.create(t, tc.mod)
			var b CreateErrorBody
			if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || rec.Code != tc.status || b.Error != tc.code || b.Device != tc.device {
				t.Errorf("%d %s, want %d %s %q", rec.Code, rec.Body, tc.status, tc.code, tc.device)
			}
			if tc.audited {
				wantAudit(t, e, "action=zfs.pool.create", "result=refused", tc.code)
			} else if e.audit.Len() != 0 {
				t.Errorf("audited: %s", e.audit)
			}
			if c := e.createCalls(); len(c) != 0 || len(e.actions.busy) != 0 {
				t.Errorf("ran %v, locks %v", c, e.actions.busy)
			}
			noDeviceIDs(t, e)
		})
	}
}

func TestCreateUSBConfirmed(t *testing.T) {
	e := createEnv(t)
	args := createArgs("data", "mirror", CreateOptions{Ashift: 12, Compression: "lz4", Autotrim: "off", Mountpoint: "/data"}, []string{byIDA, "/dev/disk/by-id/usb-FAKE"})
	e.runner.set(e.zpool, args, nil, nil)
	rec := e.create(t, func(m map[string]any) { m["devices"], m["usb_confirmed"] = []string{"a", "usb"}, true })
	if rec.Code != http.StatusOK || !e.ran(args...) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// A disk that was free in the preview is checked again under the lock.
func TestCreateRechecks(t *testing.T) {
	e := createEnv(t)
	disks := createDisks()
	var locked bool
	e.actions.SetDisks(func(context.Context, Status) ([]Disk, error) {
		locked = len(e.actions.busy) == 2
		return disks, nil
	})
	if rec := e.create(t, func(m map[string]any) { m["dry_run"] = true }); rec.Code != http.StatusOK || locked {
		t.Fatalf("dry run: %d %s, locked %v", rec.Code, rec.Body, locked)
	}
	disks[2].Reason = "in_pool"
	rec := e.create(t, nil)
	if rec.Code != http.StatusConflict || errorCode(t, rec).Message != "in_pool" || !locked {
		t.Errorf("%d %s, locked %v", rec.Code, rec.Body, locked)
	}
	wantAudit(t, e, "devices=sdb,sdc", `reason="device_not_eligible: in_pool"`)

	// zpool would refuse a used mountpoint only after partitioning the
	// disks, so it must not run at all.
	for _, code := range []string{CodeMountpointNotEmpty, CodeMountpointInUse, CodeInvalidMountpoint} {
		e = createEnv(t)
		e.actions.mountState = func(string) string { return code }
		if rec := e.create(t, nil); rec.Code != http.StatusConflict || errorCode(t, rec).Error != code || len(e.createCalls()) != 0 {
			t.Errorf("mountpoint: %d %s", rec.Code, rec.Body)
		}
	}
}

func TestCreateFailSafe(t *testing.T) {
	e := createEnv(t)
	e.actions.SetDisks(func(context.Context, Status) ([]Disk, error) { return nil, errors.New("lsblk: " + byIDA) })
	if rec := e.create(t, nil); rec.Code != http.StatusInternalServerError || errorCode(t, rec).Error != CodeDevicesUnavailable {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	noDeviceIDs(t, e)
	// The pool list cannot be read: a name conflict is not known.
	e = createEnv(t)
	e.runner.set(e.zpool, listArgs, nil, errors.New("broken"))
	if rec := e.create(t, nil); rec.Code != http.StatusInternalServerError || errorCode(t, rec).Error != CodeCommandFailed || len(e.createCalls()) != 0 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// createHook answers `zpool create` with a function.
type createHook struct {
	*fakeRunner
	run func(ctx context.Context) ([]byte, error)
}

func (h *createHook) Run(ctx context.Context, path string, args ...string) ([]byte, error) {
	if len(args) > 0 && args[0] == "create" {
		return h.run(ctx)
	}
	return h.fakeRunner.Run(ctx, path, args...)
}

func TestCreateConcurrent(t *testing.T) {
	e := createEnv(t)
	started, release := make(chan struct{}), make(chan struct{})
	e.svc.runner = &createHook{fakeRunner: e.runner, run: func(context.Context) ([]byte, error) {
		close(started)
		<-release
		return nil, nil
	}}
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- e.create(t, nil) }()
	<-started
	for name, mod := range map[string]func(map[string]any){
		"same name":                   func(m map[string]any) { m["devices"] = []string{"a", "c"} },
		"other name, maybe same disk": func(m map[string]any) { m["name"], m["confirm_name"] = "other", "other" },
	} {
		if rec := e.create(t, mod); rec.Code != http.StatusConflict || errorCode(t, rec).Error != CodeActionInProgress {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	close(release)
	if rec := <-done; rec.Code != http.StatusOK {
		t.Errorf("first: %d %s", rec.Code, rec.Body)
	}
	if len(e.actions.busy) != 0 {
		t.Errorf("locks left: %v", e.actions.busy)
	}
}

func TestCreateStuck(t *testing.T) {
	old, oldGrace := createTimeout, actionGrace
	createTimeout, actionGrace = 20*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { createTimeout, actionGrace = old, oldGrace })
	e := createEnv(t)
	release := make(chan struct{})
	e.svc.runner = &createHook{fakeRunner: e.runner, run: func(context.Context) ([]byte, error) { <-release; return nil, nil }}
	rec := e.create(t, nil)
	if rec.Code != http.StatusGatewayTimeout || errorCode(t, rec).Error != CodeActionTimeout {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	wantAudit(t, e, "action=zfs.pool.create", "result=error", CodeActionTimeout)
	if rec := e.create(t, nil); rec.Code != http.StatusConflict {
		t.Errorf("while stuck: %d %s", rec.Code, rec.Body)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		e.actions.mu.Lock()
		n := len(e.actions.busy)
		e.actions.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("locks not released")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Messages as printed by OpenZFS 2.3.9.
func TestCreateZpoolErrors(t *testing.T) {
	const invalid = "invalid vdev specification\nuse '-f' to override the following errors:\n"
	for _, tc := range []struct {
		stderr, code, message string
		status                int
	}{
		{invalid + "mirror contains devices of different sizes", CodeSizesDiffer, "mirror contains devices of different sizes", 409},
		{invalid + byIDB + " contains a filesystem of type 'ext4'", CodeDeviceNotClean, "/dev/sdc contains a filesystem of type 'ext4'", 409},
		{byIDA + " is in use and contains a unknown filesystem.", CodeDeviceInUse, "/dev/sdb is in use and contains a unknown filesystem.", 409},
		{"cannot create 'data': pool already exists", CodePoolNameConflict, "cannot create 'data': pool already exists", 409},
		{"mountpoint '/data' exists and is not empty\nuse '-m' option to provide a different default", CodeMountpointNotEmpty, "mountpoint '/data' exists and is not empty", 409},
		{"cannot create 'data': operation not supported on this type of pool", CodeActionFailed, "cannot create 'data': operation not supported on this type of pool", 500},
		{"cannot open '/dev/disk/by-id/ata-OTHER_FAKE-SERIAL-9': I/O error", CodeActionFailed, "cannot open '[device]': I/O error", 500},
	} {
		e := createEnv(t)
		e.runner.set(e.zpool, mirrorArgs, nil, &CommandError{Command: "zpool create " + byIDA, ExitCode: 1, Stderr: tc.stderr, Err: errors.New("exit status 1")})
		rec := e.create(t, nil)
		if b := errorCode(t, rec); rec.Code != tc.status || b.Error != tc.code || b.Message != tc.message {
			t.Errorf("%q: %d %s", tc.stderr, rec.Code, rec.Body)
		}
		noDeviceIDs(t, e)
	}
}

// zpool exits 1 when the new pool cannot be mounted: the pool is there.
func TestCreateZpoolWarning(t *testing.T) {
	const msg = "cannot mount '/data': failed to create mountpoint: Read-only file system"
	e := createEnv(t)
	e.svc.runner = &createHook{fakeRunner: e.runner, run: func(context.Context) ([]byte, error) {
		for _, a := range [][]string{listArgs, statusArgs} {
			out, _ := e.runner.Run(context.Background(), e.zpool, a...)
			e.runner.set(e.zpool, a, []byte(strings.ReplaceAll(string(out), `"tank"`, `"data"`)), nil)
		}
		return nil, &CommandError{Command: "zpool", ExitCode: 1, Stderr: msg, Err: errors.New("exit status 1")}
	}}
	rec := e.create(t, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"warning":"`+msg) {
		t.Errorf("not mounted: %d %s", rec.Code, rec.Body)
	}
	wantAudit(t, e, "result=success", "warning=")

	// Exit 0 with a message on stderr.
	e = createEnv(t)
	e.svc.runner = &createHook{fakeRunner: e.runner, run: func(ctx context.Context) ([]byte, error) {
		sysexec.NoteStderr(ctx, "warning: "+byIDB+" is slow")
		return nil, nil
	}}
	rec = e.create(t, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "warning: /dev/sdc is slow") {
		t.Errorf("warning: %d %s", rec.Code, rec.Body)
	}
	noDeviceIDs(t, e)
}

func TestCreateCandidates(t *testing.T) {
	e := createEnv(t)
	rec := e.do(http.MethodGet, "/api/pools/create/candidates", "")
	var l CreateCandidates
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	available := []string{}
	for _, d := range l.Disks {
		if d.Available {
			available = append(available, d.Device)
		}
	}
	if strings.Join(available, " ") != "sdb sdc sdd sde" || len(l.Disks) != 9 || len(l.Layouts) != 5 || len(l.Compatibility) != 4 {
		t.Errorf("%+v", l)
	}
	if !l.Disks[1].Autotrim || l.Disks[3].AutotrimReason != AutotrimHDD || l.Disks[4].AutotrimReason != AutotrimUSB || l.Disks[6].Detail != "ext4" {
		t.Errorf("%+v", l.Disks)
	}
	for _, bad := range []string{"by-id", "FAKE-SERIAL", "serial"} {
		if strings.Contains(rec.Body.String(), bad) {
			t.Errorf("answer contains %q", bad)
		}
	}
	if err := os.Remove(e.zpool); err != nil {
		t.Fatal(err)
	}
	if rec := e.do(http.MethodGet, "/api/pools/create/candidates", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("without zpool: %d %s", rec.Code, rec.Body)
	}
	if rec := e.create(t, nil); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("create without zpool: %d %s", rec.Code, rec.Body)
	}
}

// Disks zpool would refuse without -f: the preview warns, and zpool does not
// run. A stripe may have disks of any size.
func TestCreateSizesDiffer(t *testing.T) {
	for _, tc := range []struct {
		layout string
		differ uint64
		code   string
	}{
		{"mirror", 16<<20 + 512, CodeSizesDiffer},
		{"mirror", 16 << 20, ""},
		{"stripe", 1 << 30, ""},
	} {
		e := createEnv(t)
		disks := createDisks()
		for i := range disks {
			if disks[i].ID == "b" {
				disks[i].Size -= tc.differ
			}
		}
		e.actions.SetDisks(func(context.Context, Status) ([]Disk, error) { return disks, nil })
		dry := e.create(t, func(m map[string]any) { m["layout"], m["dry_run"] = tc.layout, true })
		if dry.Code != http.StatusOK || strings.Contains(dry.Body.String(), WarnSizesRefused) != (tc.code != "") {
			t.Errorf("%s %d: preview %d %s", tc.layout, tc.differ, dry.Code, dry.Body)
		}
		rec := e.create(t, func(m map[string]any) { m["layout"] = tc.layout })
		if tc.code == "" {
			if len(e.createCalls()) != 1 {
				t.Errorf("%s %d: not run, %d %s", tc.layout, tc.differ, rec.Code, rec.Body)
			}
			continue
		}
		if rec.Code != http.StatusConflict || errorCode(t, rec).Error != tc.code || len(e.createCalls()) != 0 || len(e.actions.busy) != 0 {
			t.Errorf("%s %d: %d %s, ran %v", tc.layout, tc.differ, rec.Code, rec.Body, e.createCalls())
		}
		wantAudit(t, e, "devices=sdb,sdc", "result=refused", "reason=sizes_differ")
	}
}

// A drive is either wiped or used for a pool, never both at once.
func TestLockDisk(t *testing.T) {
	e := createEnv(t)
	a := e.actions
	unlock, ok := a.LockDisk("b")
	if !ok {
		t.Fatal("not locked")
	}
	if _, again := a.LockDisk("b"); again {
		t.Error("locked twice")
	}
	if rec := e.create(t, nil); rec.Code != http.StatusConflict || errorCode(t, rec).Error != CodeActionInProgress || len(e.createCalls()) != 0 {
		t.Errorf("creation with a drive being wiped: %d %s", rec.Code, rec.Body)
	}
	if other, ok := a.LockDisk("a"); !ok { // the failed creation released its locks
		t.Error("another drive is locked too")
	} else {
		other()
	}
	unlock()
	if !a.lock(diskLock) {
		t.Fatal("disk lock")
	}
	if _, ok := a.LockDisk("b"); ok {
		t.Error("wipe during a creation or replace")
	}
	a.unlock(diskLock)
	if rec := e.create(t, nil); len(e.createCalls()) != 1 {
		t.Errorf("after the wipe: %d %s", rec.Code, rec.Body)
	}
}
