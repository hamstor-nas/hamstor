// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/drives"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// Made-up names; none of them may leave the NAS.
const (
	fakeSerialA = "FAKESERIAL00A1B2"
	fakeSerialB = "FAKE007" // too short: nothing of it may be shown
	fakeNameA   = "ata-FAKE_MODEL_" + fakeSerialA
	fakeNameB   = "wwn-0x5000000000000001"
)

// checkIdentities fails if a mail (also as sent, encoded), the log, an API answer
// or a file of the service has a full serial number, by-id name or WWN.
func (e *env) checkIdentities() {
	e.t.Helper()
	places := map[string]string{"log": e.log.String()}
	for _, m := range e.smtp.received() {
		places["mail: "+m.subject] = m.subject + "\n" + m.body
	}
	for _, p := range []string{"/api/alerts/active", "/api/event-log"} {
		places[p] = e.do(http.MethodGet, p, "").Body.String()
	}
	for _, f := range []string{stateFile, eventFile} {
		data, _ := os.ReadFile(filepath.Join(e.dir, EventDir, f))
		places[f] = string(data)
	}
	for where, text := range places {
		for _, s := range []string{fakeSerialA, fakeSerialB, "E007", "by-id", "ata-", "wwn-", "5000000000000001", testSerial} {
			if strings.Contains(text, s) {
				e.t.Errorf("%s contains %q:\n%s", where, s, text)
			}
		}
	}
}

func fakeMirror(stateA string) []zfs.Pool {
	return []zfs.Pool{{Name: "tank", Health: zfs.HealthDegraded, VdevGroups: []zfs.VdevGroup{{Class: zfs.ClassData, Vdevs: []zfs.Vdev{{
		Name: "mirror-0", Type: "mirror", State: zfs.HealthDegraded, Children: []zfs.Vdev{
			{Name: fakeNameA, Path: "/dev/disk/by-id/" + fakeNameA + "-part1", GUID: "1", Type: "disk", State: stateA, ReadErrors: u64(3)},
			{Name: fakeNameB, Path: "/dev/disk/by-id/" + fakeNameB + "-part1", GUID: "2", Type: "disk", State: "UNAVAIL"},
		}}}}}}}
}

func fakeDrives() []drives.Drive {
	a := drive("sda", drives.SmartStateOK, drives.HealthCritical, drives.Reason{Code: drives.ReasonPending, Severity: drives.HealthCritical, Value: i64(8)})
	a.Serial, a.Pools = fakeSerialA, []drives.PoolUse{{Pool: "tank", Class: zfs.ClassData, Vdev: "mirror-0", Device: fakeNameA + "-part1"}}
	b := drive("sdb", drives.SmartStateOK, drives.HealthCritical, drives.Reason{Code: drives.ReasonTemperature, Severity: drives.HealthCritical, Value: i64(70), Limit: i64(55)})
	b.Serial, b.Pools = fakeSerialB, []drives.PoolUse{{Pool: "tank", Class: zfs.ClassData, Vdev: fakeNameB, Device: fakeNameB + "-part1"}}
	return []drives.Drive{a, b}
}

func TestMailsNeverNameADriveFully(t *testing.T) {
	for lang, want := range map[string][]string{
		"en": {"Drive sda has 8 sectors", "Position: pool tank, mirror-0\n", "Serial number, last 4 characters: ...A1B2\n", "Position: pool tank\n",
			"    mirror-0: DEGRADED\n", "    sda (device 1 of mirror-0, serial number ...A1B2): FAULTED\n", "    sdb (device 2 of mirror-0): UNAVAIL\n",
			"    sda (device 1 of mirror-0, serial number ...A1B2): 3 read, 0 write, 0 checksum\n"},
		"de": {"Laufwerk sda hat 8 Sektoren", "Position: Pool tank, mirror-0\n", "Seriennummer, letzte 4 Zeichen: ...A1B2\n", "Position: Pool tank\n",
			"    sda (Gerät 1 von mirror-0, Seriennummer ...A1B2): FAULTED\n", "    sdb (Gerät 2 von mirror-0): UNAVAIL\n",
			"    sda (Gerät 1 von mirror-0, Seriennummer ...A1B2): 3 beim Lesen, 0 beim Schreiben, 0 Prüfsummen\n"},
	} {
		t.Run(lang, func(t *testing.T) {
			e := newEnv(t)
			e.enable(func(m map[string]any) { m["language"] = lang })
			e.drives.Drives, e.pools.Pools = fakeDrives(), fakeMirror("FAULTED")
			e.policies = []zfs.PolicyStatus{missing(zfs.RunFailed, zfs.CodeActionFailed, "cannot open '/dev/disk/by-id/"+fakeNameA+"': "+fakeNameB)}
			e.after(0)
			e.svc.checkPolicies()
			for range 12 {
				e.after(time.Minute)
				e.svc.checkPolicies()
			}
			var all string
			for _, m := range e.smtp.received() {
				all += m.subject + "\n" + strings.ReplaceAll(m.body, "\r\n", "\n")
			}
			contains(t, all, want...)
			contains(t, all, "cannot open '[device]': [device]")
			e.checkIdentities()

			// The drive disappears, hamstor restarts, and a reminder is due: the
			// drive is still named.
			e.drives.Drives = nil
			e.restart()
			n := len(e.smtp.received())
			e.after(25 * time.Hour)
			e.after(BatchWindow)
			all = ""
			for _, m := range e.smtp.received()[n:] {
				all += strings.ReplaceAll(m.body, "\r\n", "\n")
			}
			contains(t, all, want[len(want)-1])

			// Everything is fine again.
			e.pools.Pools = []zfs.Pool{{Name: "tank", Health: zfs.HealthOnline}}
			e.after(time.Minute)
			e.after(BatchWindow)
			e.checkIdentities()
		})
	}
}

// A drive that is not known is named by its position only, whatever zpool calls it.
func TestUnknownDevice(t *testing.T) {
	tr := translator(locales["en"])
	p := zfs.Pool{Name: "tank", Health: zfs.HealthDegraded, VdevGroups: []zfs.VdevGroup{
		{Class: zfs.ClassData, Vdevs: []zfs.Vdev{{Name: fakeNameA, State: "FAULTED"}, {Name: "disk-" + fakeSerialA, State: "FAULTED"}, {Name: "sdc1", State: "FAULTED"}, {Name: "/srv/a.img", Type: "file", State: "FAULTED"}}},
		{Class: zfs.ClassLog, Vdevs: []zfs.Vdev{{Name: fakeNameB, State: "FAULTED"}}}}}
	var got []string
	for _, d := range poolState(p, nil).Devices {
		got = append(got, tr.device(d))
	}
	want := "Unknown drive (device 1 of the pool): FAULTED\nUnknown drive (device 2 of the pool): FAULTED\nsdc1 (device 3 of the pool): FAULTED\n" +
		"/srv/a.img (device 4 of the pool): FAULTED\nUnknown drive (device 1 of log): FAULTED"
	if s := strings.Join(got, "\n"); s != want {
		t.Errorf("got\n%s\nwant\n%s", s, want)
	}
}

// A state file of an earlier version with full names: nothing of it is mailed.
func TestOldStateFile(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.setPool(zfs.HealthDegraded)
	old := `{"version":1,"conditions":{},"readable_drives":{},"outbox":[{"id":"x","created":"2026-01-01T00:00:00Z","next_attempt":"2026-01-01T00:00:00Z","items":[` +
		`{"kind":"raised","condition":{"type":"drive_health","severity":"warning","object":"sda","reasons":[{"code":"pending_sectors","params":{"value":"8"}}],"key":"k","serial":"` + fakeSerialA + `","details":["` + fakeNameA + `: FAULTED"]}}]}]}`
	if err := os.WriteFile(filepath.Join(e.dir, EventDir, stateFile), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	e.restart()
	e.after(0)
	contains(t, e.mails(1)[0].body, "Drive sda has 8 sectors")
	e.checkIdentities()
}

func TestTestMailNamesNoDrive(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.drives.Drives, e.pools.Pools = fakeDrives(), fakeMirror("FAULTED")
	e.after(0)
	e.after(Debounce)
	n := len(e.smtp.received())
	if rec := e.do(http.MethodPost, "/api/notifications/test", ""); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	m := e.mails(n + 1)[n]
	contains(t, m.subject, "Test mail")
	for _, s := range []string{"sda", "sdb", "A1B2"} {
		if strings.Contains(m.subject+m.body, s) {
			t.Errorf("test mail contains %q", s)
		}
	}
	e.checkIdentities()
}

// Messages of commands in the logs, whoever writes them.
func TestLogsNeverNameADriveFully(t *testing.T) {
	e := newEnv(t)
	err := errors.New("zpool status: cannot open '/dev/disk/by-id/" + fakeNameA + "-part1' or " + fakeNameB)
	e.svc.log.Error("reading failed", "error", err, "detail", fakeNameA)
	e.svc.o.Audit.Record(audit.Entry{User: "admin", Action: "zfs.pool.export", Target: "usb-backup", Err: err})
	e.svc.o.Audit.Record(audit.Entry{User: "admin", Action: "zfs.pool.export", Target: "usb-backup", Err: err, Refused: true})
	contains(t, e.log.String(), "target=usb-backup", "[device]")
	e.checkIdentities()
}
