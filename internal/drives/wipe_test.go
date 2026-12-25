// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/logging"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// One disk per case. The by-id name of sdX is ata-FAKE_SERIAL-sdX.
const wipeLsblk = `{"blockdevices":[
{"name":"sda","path":"/dev/sda","type":"disk","size":4294967296,"pttype":"gpt","serial":"SERIAL-sda","children":[
 {"name":"sda1","path":"/dev/sda1","type":"part","fstype":"ext4","mountpoints":["/"]}]},
{"name":"sdb","path":"/dev/sdb","type":"disk","size":4294967296,"pttype":"gpt","model":"FAKE DISK","serial":"SERIAL-sdb","children":[
 {"name":"sdb1","path":"/dev/sdb1","type":"part","fstype":"zfs_member","label":"oldpool","mountpoints":[null]},
 {"name":"sdb9","path":"/dev/sdb9","type":"part","mountpoints":[null]}]},
{"name":"sdc","path":"/dev/sdc","type":"disk","size":4294967296,"fstype":"ext4","label":"private label","serial":"SERIAL-sdc","mountpoints":[]},
{"name":"sdd","path":"/dev/sdd","type":"disk","size":4294967296,"pttype":"dos","children":[
 {"name":"sdd1","path":"/dev/sdd1","type":"part","fstype":"xfs","mountpoints":["/mnt/data"]}]},
{"name":"sde","path":"/dev/sde","type":"disk","size":4294967296,"pttype":"dos","children":[
 {"name":"sde1","path":"/dev/sde1","type":"part","fstype":"swap","mountpoints":["[SWAP]"]}]},
{"name":"sdf","path":"/dev/sdf","type":"disk","size":4294967296,"pttype":"gpt","children":[
 {"name":"sdf1","path":"/dev/sdf1","type":"part","fstype":"zfs_member","label":"tank","mountpoints":[null]}]},
{"name":"sdg","path":"/dev/sdg","type":"disk","size":4294967296,"fstype":"LVM2_member","children":[
 {"name":"vg-lv","path":"/dev/mapper/vg-lv","type":"lvm","fstype":"ext4","mountpoints":[null]}]},
{"name":"sdh","path":"/dev/sdh","type":"disk","size":4294967296,"pttype":"gpt","children":[
 {"name":"sdh1","path":"/dev/sdh1","type":"part","fstype":"linux_raid_member","children":[
  {"name":"md0","path":"/dev/md0","type":"raid1","mountpoints":[null]}]}]},
{"name":"sdi","path":"/dev/sdi","type":"disk","size":4294967296,"tran":"usb","fstype":"vfat","serial":"SERIAL-sdi"},
{"name":"sdj","path":"/dev/sdj","type":"disk","size":4294967296,"pttype":"gpt","children":[
 {"name":"sdj1","path":"/dev/sdj1","type":"part","fstype":"vfat","parttype":"c12a7328-f81f-11d2-ba4b-00a0c93ec93b","partuuid":"11111111-2222-3333-4444-555555555555"}]},
{"name":"sdk","path":"/dev/sdk","type":"disk","size":4294967296,"pttype":"dos","children":[
 {"name":"sdk1","path":"/dev/sdk1","type":"part","fstype":"crypto_LUKS","children":[
  {"name":"secret","path":"/dev/mapper/secret","type":"crypt","mountpoints":[null]}]}]},
{"name":"sdl","path":"/dev/sdl","type":"disk","size":4294967296,"ro":true,"fstype":"ext4"},
{"name":"sdm","path":"/dev/sdm","type":"disk","size":0},
{"name":"sdn","path":"/dev/sdn","type":"disk","size":16777216,"fstype":"ext4"},
{"name":"sdo","path":"/dev/sdo","type":"disk","size":4294967296,"fstype":"ext4"},
{"name":"sdp","path":"/dev/sdp","type":"disk","size":4294967296,"pttype":"dos","children":[
 {"name":"sdp1","path":"/dev/sdp1","type":"part","fstype":"crypto_LUKS","parttype":"0x83"},
 {"name":"sdp2","path":"/dev/sdp2","type":"part","parttype":"0x5"},
 {"name":"sdp5","path":"/dev/sdp5","type":"part","fstype":"linux_raid_member","parttype":"0xfd"},
 {"name":"sdp6","path":"/dev/sdp6","type":"part","fstype":"LVM2_member","parttype":"0x8e"}]},
{"name":"sdq","path":"/dev/sdq","type":"disk","size":4294967296,"mountpoints":{"a":1}},
{"name":"sdr","path":"/dev/sdr","type":"disk","size":4294967296,"pttype":"dos","children":[
 {"name":"sdr1","path":"/dev/sdr1","type":"part","fstype":"vfat","mountpoints":["/boot/efi"]}]},
{"name":"sds","path":"/dev/sds","type":"disk","size":4294967296,"pttype":"dos","children":[
 {"name":"sds1","path":"/dev/sds1","type":"part","fstype":"ext4"}]}]}`

func byIDOf(dev string) string { return ByIDDir + "/ata-FAKE_SERIAL-" + dev }

func idOf(dev string) string { return opaqueID(byIDOf(dev)) }

type wipeEnv struct {
	t     *testing.T
	w     *Wiper
	log   *strings.Builder
	mu    sync.Mutex
	calls []string
	// lsblk is the answer before, after the one after a wipe.
	lsblk, after string
	// probe maps a device to what wipefs lists ("type" or "type=label").
	probe      map[string][]string
	probeAfter []string
	fail       map[string]error // by a part of the command line
	hang       chan struct{}    // hung dd, ignoring the timeout
	st         zfs.Status
	refreshed  int
	locked     map[string]bool
	inUse      error
}

func newWipeEnv(t *testing.T) *wipeEnv {
	t.Helper()
	e := &wipeEnv{t: t, lsblk: wipeLsblk, log: &strings.Builder{}, locked: map[string]bool{}, fail: map[string]error{},
		probe: map[string][]string{"sdb": {"gpt", "gpt", "PMBR"}, "sdb1": {"zfs_member=oldpool", "zfs_member=oldpool"}, "sdc": {"ext4=private label"}, "sdi": {"vfat"}}}
	// Every disk but the system disk looks clean afterwards.
	e.after = `{"blockdevices":[{"name":"sdb","path":"/dev/sdb","type":"disk","size":4294967296},
{"name":"sdc","path":"/dev/sdc","type":"disk","size":4294967296},{"name":"sdi","path":"/dev/sdi","type":"disk","size":4294967296}]}`
	e.st = zfs.Status{Available: true, Pools: []zfs.Pool{{Name: "tank", VdevGroups: []zfs.VdevGroup{{Class: zfs.ClassData,
		Vdevs: []zfs.Vdev{{Name: "x", Type: "disk", State: "ONLINE", Path: byIDOf("sdf") + "-part1"}}}}}}}

	links := map[string]string{}
	for _, c := range "abcdefghijklmnpqrst" { // sdo has no by-id name
		d := "sd" + string(c)
		links["ata-FAKE_SERIAL-"+d] = "/dev/" + d
		for _, p := range "1 2 5 6 9" {
			links["ata-FAKE_SERIAL-"+d+"-part"+string(p)] = "/dev/" + d + string(p)
		}
	}
	delete(links, "ata-FAKE_SERIAL-sds-part1") // a partition without one
	svc := newEnv(t).svc
	svc.runner = e
	svc.boot = bootPart{}
	svc.byIDList = func() ([]string, error) {
		var n []string
		for l := range links {
			n = append(n, l)
		}
		return n, nil
	}
	svc.eval = func(p string) (string, error) {
		if l, ok := strings.CutPrefix(p, ByIDDir+"/"); ok {
			if links[l] == "" {
				return "", errors.New("no such link")
			}
			return links[l], nil
		}
		return p, nil
	}
	logs := logging.New(e.log, slog.LevelDebug)
	e.w = NewWiper(svc, WiperOptions{
		Pools: func(context.Context) zfs.Status { return e.st },
		Lock: func(id string) (func(), bool) {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.locked[id] {
				return nil, false
			}
			e.locked[id] = true
			return func() { e.mu.Lock(); delete(e.locked, id); e.mu.Unlock() }, true
		},
		Refresh: func() { e.mu.Lock(); e.refreshed++; e.mu.Unlock() },
		Audit:   audit.New(logs), Log: logs.App,
	})
	e.w.runner = e
	e.w.exclusive = func(string) error { return e.inUse }
	e.w.identify = func(*http.Request) (string, string) { return "alice", "192.0.2.10" }
	return e
}

func (e *wipeEnv) Run(ctx context.Context, path string, args ...string) ([]byte, error) {
	key := strings.Join(append([]string{path}, args...), " ")
	e.mu.Lock()
	e.calls = append(e.calls, key)
	wiped := slices.ContainsFunc(e.calls, func(c string) bool { return strings.HasPrefix(c, BlockdevPath) })
	e.mu.Unlock()
	for part, err := range e.fail {
		if strings.Contains(key, part) {
			return nil, err
		}
	}
	switch {
	case path == LsblkPath && wiped:
		return []byte(e.after), nil
	case path == LsblkPath:
		return []byte(e.lsblk), nil
	case path == DDPath && e.hang != nil:
		<-e.hang
	case path == WipefsPath && args[0] == "--json":
		// Like the real wipefs: a device is named like the given path.
		type sig struct {
			Device string  `json:"device"`
			Type   string  `json:"type"`
			Label  *string `json:"label"`
		}
		out := []sig{}
		for _, p := range args[3:] {
			name := filepath.Base(p)
			dev := strings.Replace(strings.TrimPrefix(name, "ata-FAKE_SERIAL-"), "-part", "", 1)
			list := e.probe[dev]
			if wiped {
				list = e.probeAfter
			}
			for _, s := range list {
				typ, label, ok := strings.Cut(s, "=")
				v := sig{Device: name, Type: typ}
				if ok {
					v.Label = &label
				}
				out = append(out, v)
			}
		}
		return json.Marshal(map[string]any{"signatures": out})
	}
	return nil, nil
}

// writes are the commands that change something (or belong to them).
func (e *wipeEnv) writes() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, c := range e.calls {
		if !strings.HasPrefix(c, LsblkPath) && !strings.HasPrefix(c, WipefsPath+" --json") {
			out = append(out, c)
		}
	}
	return out
}

func (e *wipeEnv) post(id, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	e.w.Routes(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/drives/"+id+"/wipe", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func (e *wipeEnv) wipe(dev string) *httptest.ResponseRecorder {
	return e.post(idOf(dev), `{"confirm":true,"confirm_name":"`+dev+`","usb_confirmed":true}`)
}

func wipeAnswer(t *testing.T, rec *httptest.ResponseRecorder) wipeError {
	t.Helper()
	var we wipeError
	if err := json.Unmarshal(rec.Body.Bytes(), &we); err != nil {
		t.Fatalf("%s: %v", rec.Body, err)
	}
	return we
}

// audits returns the audit entries and checks that no by-id name, serial
// number or file system label is in any log line.
func (e *wipeEnv) audits() []string {
	e.t.Helper()
	var out []string
	for _, l := range strings.Split(e.log.String(), "\n") {
		for _, bad := range []string{"SERIAL", "by-id", "ata-", "private"} {
			if strings.Contains(l, bad) {
				e.t.Errorf("%q in the log: %s", bad, l)
			}
		}
		if strings.Contains(l, "log_type=audit") {
			out = append(out, l)
		}
	}
	return out
}

func TestWipeEligibility(t *testing.T) {
	want := map[string]string{
		"sda": NotSystemDisk, "sdb": "", "sdc": "", "sdd": NotMounted, "sde": NotSwap, "sdf": NotInPool + ":tank",
		"sdg": NotInUse + ":lvm", "sdh": NotInUse + ":raid1", "sdi": "", "sdj": "", "sdk": NotInUse + ":crypt", "sdl": NotReadOnly,
		"sdm": NotMedium, "sdn": NotLargeEnough, "sdo": NotByID, "sdp": "", "sdq": NotKnown, "sdr": NotSystemDisk, "sds": NotByID,
	}
	e := newWipeEnv(t)
	tr, err := e.w.svc.readTree(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	uses := mapPools(tr.disks, PoolVdevsFromZFS(e.st), e.w.svc.eval)
	if len(tr.disks) != len(want) {
		t.Errorf("%d disks, want %d", len(tr.disks), len(want))
	}
	for _, dk := range tr.disks {
		w := e.w.svc.wipeInfo(tr, dk, uses[dk.Name], true)
		if got := strings.TrimSuffix(w.Reason+":"+w.Detail, ":"); got != want[dk.Name] || w.Allowed != (want[dk.Name] == "") {
			t.Errorf("%s: %q (allowed %v), want %q", dk.Name, got, w.Allowed, want[dk.Name])
		}
		if dk.Name != "sdo" && w.ID != idOf(dk.Name) || strings.Contains(w.ID, "sd") {
			t.Errorf("%s: ID %q", dk.Name, w.ID)
		}
		// Every disk here has something on it, is unreadable or has no medium.
		if w.Empty {
			t.Errorf("%s: empty (found %v)", dk.Name, w.Found)
		}
		// Pools not readable: nothing can be wiped.
		if w := e.w.svc.wipeInfo(tr, dk, nil, false); w.Allowed {
			t.Errorf("%s: allowed without the state of the pools", dk.Name)
		}
	}
	if w := e.w.svc.wipeInfo(nil, tr.disks[1], nil, true); w.Allowed || w.Reason != NotKnown || w.Empty {
		t.Errorf("unreadable: %+v", w)
	}
}

// "Empty" is what lsblk shows now: no partition table, partition,
// signature or holder, and no pool. It changes nothing about wiping.
func TestWipeEmpty(t *testing.T) {
	e := newWipeEnv(t)
	e.lsblk = strings.TrimSuffix(e.after, "]}") + `,
{"name":"sdt","path":"/dev/sdt","type":"disk","size":4294967296,"children":[{"name":"dm-0","path":"/dev/mapper/x","type":"crypt","size":4294967296}]}]}`
	tr, err := e.w.svc.readTree(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, dk := range tr.disks {
		w := e.w.svc.wipeInfo(tr, dk, nil, true)
		got[dk.Name] = fmt.Sprintf("empty=%v allowed=%v", w.Empty, w.Allowed)
		if dk.Name == "sdb" {
			if w := e.w.svc.wipeInfo(tr, dk, []PoolUse{{Pool: "tank"}}, true); w.Empty {
				t.Error("empty, but in a pool")
			}
			// Without the state of the pools it is not known.
			if w := e.w.svc.wipeInfo(tr, dk, nil, false); w.Empty || w.Allowed {
				t.Errorf("pools unknown: %+v", w)
			}
		}
	}
	want := map[string]string{"sdb": "empty=true allowed=true", "sdc": "empty=true allowed=true", "sdi": "empty=true allowed=true",
		"sdt": "empty=false allowed=false"}
	if !maps.Equal(got, want) {
		t.Errorf("%v", got)
	}
	// The confirmation is the same as for any other drive.
	usb := strings.Replace(e.lsblk, `"name":"sdi","path":"/dev/sdi","type":"disk"`, `"name":"sdi","path":"/dev/sdi","type":"disk","tran":"usb"`, 1)
	if usb == e.lsblk {
		t.Fatal("no sdi")
	}
	e.lsblk = usb
	for _, c := range []struct{ dev, body, code string }{
		{"sdb", `{}`, zfs.CodeConfirmationRequired},
		{"sdb", `{"confirm":true}`, zfs.CodeConfirmationRequired},
		{"sdb", `{"confirm":true,"confirm_name":"sdc"}`, zfs.CodeConfirmationMismatch},
		{"sdi", `{"confirm":true,"confirm_name":"sdi"}`, zfs.CodeUSBNotConfirmed},
	} {
		if rec := e.post(idOf(c.dev), c.body); rec.Code != http.StatusBadRequest || wipeAnswer(t, rec).Code != c.code {
			t.Errorf("%s %s: %d %s, want %s", c.dev, c.body, rec.Code, rec.Body, c.code)
		}
	}
	if w := e.writes(); len(w) != 0 {
		t.Errorf("ran %v", w)
	}
	if rec := e.wipe("sdb"); rec.Code != http.StatusOK {
		t.Errorf("with confirmation: %d %s", rec.Code, rec.Body)
	}
}

// Refused wipes change nothing, whatever the reason, and are audited.
func TestWipeRefused(t *testing.T) {
	for dev, reason := range map[string]string{
		"sda": NotSystemDisk, "sdd": NotMounted, "sde": NotSwap, "sdf": NotInPool, "sdg": NotInUse, "sdh": NotInUse, "sdk": NotInUse,
		"sdl": NotReadOnly, "sdm": NotMedium, "sdn": NotLargeEnough, "sdq": NotKnown, "sdr": NotSystemDisk, "sds": NotByID,
	} {
		e := newWipeEnv(t)
		for _, rec := range []*httptest.ResponseRecorder{e.post(idOf(dev), `{"dry_run":true}`), e.wipe(dev)} {
			if we := wipeAnswer(t, rec); rec.Code != http.StatusConflict || we.Code != CodeNotWipeable || we.Reason != reason || we.Device != dev {
				t.Errorf("%s: %d %s, want %s", dev, rec.Code, rec.Body, reason)
			}
		}
		// Not even a reading command on the drive itself.
		if len(e.writes()) != 0 || slices.ContainsFunc(e.calls, func(c string) bool { return strings.Contains(c, ByIDDir) }) {
			t.Errorf("%s: ran %v", dev, e.calls)
		}
		if a := e.audits(); len(a) != 1 || !strings.Contains(a[0], "action=drive.wipe target="+dev+" ") || !strings.Contains(a[0], "result=refused") || !strings.Contains(a[0], reason) {
			t.Errorf("%s: audit %v", dev, a)
		}
		if len(e.locked) != 0 {
			t.Errorf("%s: still locked", dev)
		}
	}
}

func TestWipeRequests(t *testing.T) {
	id := idOf("sdc")
	for _, tc := range []struct {
		name, id, body string
		status         int
		code           string
		audited        bool
	}{
		{"kernel name", "sdc", `{"dry_run":true}`, 400, CodeInvalidID, false},
		{"by-id name", "ata-FAKE_SERIAL-sdc", `{"dry_run":true}`, 400, CodeInvalidID, false},
		{"path", "%2Fdev%2Fsdc", `{"dry_run":true}`, 400, CodeInvalidID, false},
		{"unknown ID", "0123456789abcdef", `{"confirm":true,"confirm_name":"sdc"}`, 404, CodeNotFound, true},
		{"path in the body", id, `{"confirm":true,"confirm_name":"sdc","path":"/dev/sdc"}`, 400, "bad_request", false},
		{"no JSON", id, `x`, 400, "bad_request", false},
		{"not confirmed", id, `{"confirm_name":"sdc"}`, 400, zfs.CodeConfirmationRequired, true},
		{"nothing typed", id, `{"confirm":true}`, 400, zfs.CodeConfirmationRequired, true},
		{"other name typed", id, `{"confirm":true,"confirm_name":"sdb"}`, 400, zfs.CodeConfirmationMismatch, true},
		{"USB not confirmed", idOf("sdi"), `{"confirm":true,"confirm_name":"sdi"}`, 400, zfs.CodeUSBNotConfirmed, true},
	} {
		e := newWipeEnv(t)
		rec := e.post(tc.id, tc.body)
		if we := wipeAnswer(t, rec); rec.Code != tc.status || we.Code != tc.code {
			t.Errorf("%s: %d %s, want %d %s", tc.name, rec.Code, rec.Body, tc.status, tc.code)
		}
		if a := e.audits(); len(e.writes()) != 0 || (len(a) == 1) != tc.audited || len(e.locked) != 0 {
			t.Errorf("%s: ran %v, audit %v, locked %v", tc.name, e.writes(), a, e.locked)
		}
	}
	// The kernel holds the drive in a way lsblk does not show.
	for err, reason := range map[error]string{syscall.EBUSY: NotInUse, syscall.EIO: NotKnown} {
		e := newWipeEnv(t)
		e.inUse = err
		if we := wipeAnswer(t, e.wipe("sdc")); we.Reason != reason || len(e.writes()) != 0 {
			t.Errorf("%v: %+v, ran %v", err, we, e.writes())
		}
	}
	e := newWipeEnv(t)
	e.locked[id] = true
	if rec := e.wipe("sdc"); rec.Code != http.StatusConflict || wipeAnswer(t, rec).Code != zfs.CodeActionInProgress || len(e.calls) != 0 {
		t.Errorf("locked: %d %s, ran %v", rec.Code, rec.Body, e.calls)
	}
	e = newWipeEnv(t)
	e.st = zfs.Status{Available: true, Error: zfs.ErrorCommandFailed}
	if we := wipeAnswer(t, e.wipe("sdc")); we.Reason != NotKnown || len(e.writes()) != 0 {
		t.Errorf("pools unknown: %+v", we)
	}
}

// The commands for a former pool disk, in their order.
func wantCommands(dev string) []string {
	p := byIDOf(dev)
	return []string{
		"/usr/sbin/zpool labelclear -f " + p + "-part1",
		"/usr/sbin/wipefs --all " + p + "-part1",
		"/usr/sbin/wipefs --all " + p + "-part9",
		"/usr/bin/udevadm settle --timeout=10",
		"/usr/sbin/wipefs --all " + p,
		"/usr/bin/dd if=/dev/zero of=" + p + " bs=1M count=16 seek=0 oflag=seek_bytes conv=nocreat,fsync status=none",
		"/usr/bin/dd if=/dev/zero of=" + p + " bs=1M count=16 seek=4278190080 oflag=seek_bytes conv=nocreat,fsync status=none",
		"/usr/bin/udevadm settle --timeout=10",
		"/usr/sbin/blockdev --rereadpt " + p,
		"/usr/bin/udevadm settle --timeout=10",
	}
}

func TestWipeDryRun(t *testing.T) {
	e := newWipeEnv(t)
	rec := e.post(idOf("sdb"), `{"dry_run":true}`)
	var p WipePreview
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if p.Device != "sdb" || p.Model != "FAKE DISK" || p.Size != 4294967296 || p.USB || p.Confirm != zfs.ConfirmTyped {
		t.Errorf("preview %+v", p)
	}
	if want := []Signature{{"sdb", "gpt", ""}, {"sdb1", "zfs_member", "oldpool"}, {"sdb9", "partition", ""}}; !slices.Equal(p.Found, want) {
		t.Errorf("found %+v, want %+v", p.Found, want)
	}
	want := wantCommands("sdb")
	if !slices.Equal(p.Commands, want) {
		t.Errorf("commands\n%s\nwant\n%s", strings.Join(p.Commands, "\n"), strings.Join(want, "\n"))
	}
	if len(e.writes()) != 0 || len(e.audits()) != 0 || e.refreshed != 0 {
		t.Errorf("dry run: ran %v, audit %v", e.writes(), e.audits())
	}
	// By-id names are in the commands only.
	p.Commands = nil
	if b, _ := json.Marshal(p); strings.Contains(string(b), "SERIAL") {
		t.Errorf("serial number or by-id name in %s", b)
	}
}

func TestWipe(t *testing.T) {
	e := newWipeEnv(t)
	rec := e.wipe("sdb")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "SERIAL") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := e.writes(); !slices.Equal(got, wantCommands("sdb")) {
		t.Errorf("ran\n%s", strings.Join(got, "\n"))
	}
	if a := e.audits(); len(a) != 1 || !strings.HasSuffix(a[0], "user=alice source_ip=192.0.2.10 action=drive.wipe target=sdb signatures=gpt,zfs_member,partition result=success") {
		t.Errorf("audit %v", a)
	}
	if e.refreshed != 1 || len(e.locked) != 0 {
		t.Errorf("refreshed %d, locked %v", e.refreshed, e.locked)
	}

	// A whole-disk file system on a USB drive, without ZFS on the system.
	e = newWipeEnv(t)
	e.st = zfs.Status{Available: false, Reason: zfs.ReasonZpoolMissing}
	e.probe["sdi"] = []string{"zfs_member=oldpool"}
	if rec := e.wipe("sdi"); rec.Code != http.StatusOK || !slices.Equal(e.writes(), wantCommands("sdi")[4:]) {
		t.Errorf("%d %s, ran %v", rec.Code, rec.Body, e.writes())
	}
}

func cmdErr(stderr string) error {
	return &sysexec.CommandError{Command: "x " + byIDOf("sdb"), ExitCode: 1, Stderr: stderr, Err: errors.New("exit status 1")}
}

func TestWipeFailures(t *testing.T) {
	all := wantCommands("sdb")
	for _, tc := range []struct {
		name, fail, stderr string
		status, ran        int
		code, message      string
	}{
		{"first command", "wipefs --all " + byIDOf("sdb") + "-part1", "wipefs: error: " + byIDOf("sdb") + "-part1: probing initialization failed: Device or resource busy",
			500, 2, CodeWipeFailed, "wipefs: error: /dev/sdb-part1: probing initialization failed: Device or resource busy"},
		{"active pool", "labelclear", byIDOf("sdb") + "-part1 is a member (ACTIVE) of pool \"x\"", 500, 1, CodeWipeFailed, `/dev/sdb-part1 is a member (ACTIVE) of pool "x"`},
		{"dd", "seek=4278190080", "dd: error writing '" + byIDOf("sdb") + "': I/O error (SERIAL-sdb)", 500, 7, CodeWipeFailed, "dd: error writing '/dev/sdb': I/O error (...-sdb)"},
		{"no text", "seek=0", "", 500, 6, CodeWipeFailed, "exit status 1"},
		{"no readable label", "labelclear", "failed to read label from " + byIDOf("sdb") + "-part1", 200, len(all), "", ""},
		{"settle", "udevadm", "", 200, len(all), "", ""},
		{"reread", "rereadpt", "blockdev: ioctl error on BLKRRPART: Device or resource busy", 200, len(all) + 2, "", ""},
	} {
		e := newWipeEnv(t)
		e.fail[tc.fail] = cmdErr(tc.stderr)
		rec := e.wipe("sdb")
		if we := wipeAnswer(t, rec); rec.Code != tc.status || we.Code != tc.code || we.Message != tc.message || len(e.writes()) != tc.ran {
			t.Errorf("%s: %d %s after %d commands", tc.name, rec.Code, rec.Body, len(e.writes()))
		}
		result := "result=success"
		if tc.status != 200 {
			result = "result=error"
		}
		if a := e.audits(); len(a) != 1 || !strings.Contains(a[0], result) || e.refreshed != 1 || len(e.locked) != 0 {
			t.Errorf("%s: audit %v, refreshed %d, locked %v", tc.name, a, e.refreshed, e.locked)
		}
	}
}

// Whatever is left is an error that names it.
func TestWipeVerification(t *testing.T) {
	left := `{"blockdevices":[{"name":"sdb","path":"/dev/sdb","type":"disk","size":4294967296,"pttype":"gpt","children":[
 {"name":"sdb1","path":"/dev/sdb1","type":"part"}]}]}`
	for _, tc := range []struct {
		name, lsblk string
		probe       []string
		message     string
	}{
		{"partitions", left, nil, "still there: sdb gpt, sdb1 partition"},
		{"signature only wipefs sees", "", []string{"linux_raid_member=host:0"}, "still there: sdb linux_raid_member"},
	} {
		e := newWipeEnv(t)
		if tc.lsblk != "" {
			e.after = tc.lsblk
		}
		e.probeAfter = tc.probe
		rec := e.wipe("sdb")
		if we := wipeAnswer(t, rec); rec.Code != 500 || we.Code != CodeWipeIncomplete || we.Message != tc.message || len(we.Left) == 0 {
			t.Errorf("%s: %d %s", tc.name, rec.Code, rec.Body)
		}
		if a := e.audits(); len(a) != 1 || !strings.Contains(a[0], "result=error") {
			t.Errorf("%s: audit %v", tc.name, a)
		}
	}
	e := newWipeEnv(t)
	e.after = `{"blockdevices":[]}`
	if rec := e.wipe("sdb"); rec.Code != 500 || wipeAnswer(t, rec).Code != CodeWipeFailed {
		t.Errorf("drive gone: %d %s", rec.Code, rec.Body)
	}
}

func TestWipeTimeout(t *testing.T) {
	e := newWipeEnv(t)
	e.w.timeout, e.w.grace = 20*time.Millisecond, 20*time.Millisecond
	e.hang = make(chan struct{})
	id := idOf("sdb")
	if rec := e.wipe("sdb"); rec.Code != http.StatusGatewayTimeout || wipeAnswer(t, rec).Code != CodeWipeTimeout {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := e.wipe("sdb"); rec.Code != http.StatusConflict || wipeAnswer(t, rec).Code != zfs.CodeActionInProgress {
		t.Errorf("not locked while hung: %d %s", rec.Code, rec.Body)
	}
	if a := e.audits(); len(a) != 2 || !strings.Contains(a[0], "result=error") {
		t.Errorf("audit %v", a)
	}
	ran := len(e.writes())
	close(e.hang)
	for i := 0; ; i++ {
		e.mu.Lock()
		busy := e.locked[id]
		e.mu.Unlock()
		if !busy {
			break
		}
		if i > 200 {
			t.Fatal("still locked")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The hung command ends well, but the time is up: nothing else starts.
	if got := len(e.writes()); got != ran {
		t.Errorf("%d commands after the timeout", got-ran)
	}
}

func TestSignatures(t *testing.T) {
	dev := func(s string) (d candidateDev) {
		if err := json.Unmarshal([]byte(s), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, tc := range []struct{ name, dev, probe, want string }{
		{"clean", `{"name":"sdb"}`, ``, "none"},
		{"ext4", `{"name":"sdb","fstype":"ext4"}`, `ext4`, "ext4"},
		{"GPT", `{"name":"sdb","pttype":"gpt"}`, `PMBR gpt gpt`, "gpt"},
		{"only wipefs knows", `{"name":"sdb"}`, `linux_raid_member ext4`, "linux_raid_member,ext4"},
		{"PMBR alone", `{"name":"sdb"}`, `PMBR`, "PMBR"},
		{"odd names", `{"name":"sdb","fstype":"a b\n"}`, `../x`, "unknown"},
	} {
		raw := `{"signatures":[`
		for i, p := range strings.Fields(tc.probe) {
			if i > 0 {
				raw += ","
			}
			raw += `{"device":"ata-X","type":"` + p + `","label":null}`
		}
		probe, err := parseWipefs([]byte(raw+"]}"), wipeDevice{name: "sdb", byID: ByIDDir + "/ata-X"})
		if err != nil {
			t.Fatal(err)
		}
		if got := signatureTypes(signatures(dev(tc.dev), probe)); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	// LUKS, md and LVM on partitions; an extended partition is no entry.
	e := newWipeEnv(t)
	tr, _ := e.w.svc.readTree(context.Background())
	if got := signatureTypes(signatures(tr.devs["sdp"], nil)); got != "dos,crypto_LUKS,linux_raid_member,LVM2_member" {
		t.Errorf("partitions: %s", got)
	}
	// A pool name is only taken if it is one.
	if s := signature("sdb1", sigZFS, "no pool\nname"); s.Pool != "" {
		t.Errorf("pool %q", s.Pool)
	}
	for _, bad := range []string{``, `garbage`, `{"signatures":[{"device":"other","type":"ext4"}]}`} {
		if _, err := parseWipefs([]byte(bad), wipeDevice{name: "sdb", byID: ByIDDir + "/ata-X"}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestBootPartition(t *testing.T) {
	const uuid = "11111111-2222-3333-4444-555555555555"
	// An entry as the firmware stores it: attributes, length, name, a PCI
	// node, the hard drive node, the file, the end.
	entry := make([]byte, 10)
	for _, c := range "debian\x00" {
		entry = binary.LittleEndian.AppendUint16(entry, uint16(c))
	}
	entry = append(entry, 1, 1, 6, 0, 0, 0)
	hd := make([]byte, 42)
	hd[0], hd[1], hd[2], hd[40], hd[41] = 4, 1, 42, 2, 2
	copy(hd[24:], []byte{0x11, 0x11, 0x11, 0x11, 0x22, 0x22, 0x33, 0x33, 0x44, 0x44, 0x55, 0x55, 0x55, 0x55, 0x55, 0x55})
	entry = append(entry, hd...)
	entry = append(entry, 0x7f, 0xff, 4, 0)
	if got := bootEntryPart(entry); got != uuid {
		t.Fatalf("partition %q", got)
	}
	for i := range entry { // cut off anywhere: unknown or right, no panic
		if got := bootEntryPart(entry[:i]); got != "" && got != uuid {
			t.Errorf("cut at %d: %q", i, got)
		}
	}

	dir := t.TempDir()
	if b := readBootPart(filepath.Join(dir, "missing")); b.efi {
		t.Error("EFI without its directory")
	}
	if b := readBootPart(dir); !b.efi || b.uuid != "" {
		t.Errorf("no variables: %+v", b)
	}
	if err := os.Mkdir(filepath.Join(dir, "efivars"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"BootCurrent": {7, 0, 0, 0, 0x1a, 0}, "Boot001A": entry} {
		if err := os.WriteFile(filepath.Join(dir, "efivars", name+efiGUID), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	known := readBootPart(dir)
	if known.uuid != uuid {
		t.Errorf("boot partition %+v", known)
	}

	other := `{"name":"sdt","path":"/dev/sdt","type":"disk","size":4294967296,"pttype":"gpt","children":[
 {"name":"sdt1","path":"/dev/sdt1","type":"part","fstype":"vfat","parttype":"` + espGPT + `","partuuid":"99999999-2222-3333-4444-555555555555"}]},`
	for _, tc := range []struct {
		name     string
		boot     bootPart
		replace  [2]string // in the output of lsblk
		sdj, sdt string
	}{
		// Not started via UEFI: no EFI rule, but a mounted one is in use.
		{"no UEFI", readBootPart(filepath.Join(dir, "missing")), [2]string{}, "", ""},
		{"no UEFI, mounted", bootPart{}, [2]string{`"partuuid":"1111`, `"mountpoints":["/mnt/esp"],"partuuid":"1111`}, NotMounted, ""},
		{"no UEFI, at /boot/efi", bootPart{}, [2]string{`"partuuid":"1111`, `"mountpoints":["/boot/efi"],"partuuid":"1111`}, NotSystemDisk, ""},
		// The boot partition is known: only its drive, and mounted ones.
		{"known", known, [2]string{}, NotEFI, ""},
		{"known, upper case", bootPart{efi: true, uuid: strings.ToUpper("99999999-2222-3333-4444-555555555555")}, [2]string{}, "", NotEFI},
		{"known, not marked as EFI partition", known, [2]string{`"parttype":"` + espGPT + `","partuuid":"1111`, `"partuuid":"1111`}, NotEFI, ""},
		{"known, another one mounted", known, [2]string{`"partuuid":"9999`, `"mountpoints":["/mnt/esp"],"partuuid":"9999`}, NotEFI, NotMounted},
		{"known, another one without GUID", known, [2]string{`"partuuid":"99999999-2222-3333-4444-555555555555"`, `"partuuid":null`}, NotEFI, NotEFIUnknown},
		// Not known: every drive with an EFI partition.
		{"entry not readable", bootPart{efi: true}, [2]string{}, NotEFIUnknown, NotEFIUnknown},
		{"partition of the entry not found", bootPart{efi: true, uuid: "77777777-2222-3333-4444-555555555555"}, [2]string{}, NotEFIUnknown, NotEFIUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newWipeEnv(t)
			e.w.svc.boot = tc.boot
			e.lsblk = strings.Replace(wipeLsblk, `{"name":"sdj"`, other+`{"name":"sdj"`, 1)
			if tc.replace[0] != "" {
				if !strings.Contains(e.lsblk, tc.replace[0]) {
					t.Fatal("nothing to replace")
				}
				e.lsblk = strings.Replace(e.lsblk, tc.replace[0], tc.replace[1], 1)
			}
			for dev, want := range map[string]string{"sdj": tc.sdj, "sdt": tc.sdt, "sdc": "", "sda": NotSystemDisk} {
				if we := wipeAnswer(t, e.post(idOf(dev), `{"dry_run":true}`)); we.Reason != want {
					t.Errorf("%s: %q, want %q", dev, we.Reason, want)
				}
				if want != "" {
					if rec := e.wipe(dev); rec.Code != http.StatusConflict {
						t.Errorf("%s: wipe answered %d", dev, rec.Code)
					}
				}
			}
			if w := e.writes(); len(w) > 0 {
				t.Errorf("commands: %v", w)
			}
		})
	}
}

// The list for a new pool offers the wipe only where it can help.
func TestCandidatesWipeable(t *testing.T) {
	e := newWipeEnv(t)
	e.lsblk = strings.Replace(wipeLsblk, `"mountpoints":{"a":1}`, `"mountpoints":[]`, 1)
	e.w.svc.boot = bootPart{efi: true}
	disks, err := e.w.svc.Disks(context.Background(), e.st)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range disks {
		if d.Wipeable {
			got = append(got, d.Name)
		}
	}
	// Not sdh and sdk (active md, open LUKS) nor sdj (EFI partition).
	if strings.Join(got, " ") != "sdb sdc sdi sdp" {
		t.Errorf("wipeable: %v", got)
	}
}

func TestOpenExclusive(t *testing.T) {
	if err := openExclusive(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("missing device accepted")
	}
}
