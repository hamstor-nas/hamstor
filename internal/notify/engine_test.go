// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/drives"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// raisePool brings a degraded pool to an active alert and sends the mail.
func (e *env) raisePool() {
	e.setPool(zfs.HealthDegraded)
	e.after(0)
	e.after(Debounce)
	e.after(BatchWindow)
}

func contains(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%q missing in:\n%s", w, text)
		}
	}
}

func TestRaiseRemindClear(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.setPool(zfs.HealthDegraded)
	e.after(0)
	e.after(Debounce - time.Second)
	if e.alerts() != "" {
		t.Fatalf("alert before the debounce time: %s", e.alerts())
	}
	e.after(time.Second)
	if e.alerts() != "pool_state:tank:warning" {
		t.Fatalf("alerts %q", e.alerts())
	}
	e.after(BatchWindow - time.Second)
	e.mails(0)
	e.after(time.Second)
	m := e.mails(1)[0]
	if m.subject != "[hamstor nas] Warning: Pool tank is DEGRADED" {
		t.Errorf("subject %q", m.subject)
	}
	contains(t, m.body, "* New: Warning: Pool tank is DEGRADED", "The pool state is DEGRADED.", "Since: ")

	e.after(23 * time.Hour)
	e.mails(1)
	e.after(time.Hour)
	e.after(BatchWindow)
	if m := e.mails(2)[1]; m.subject != "[hamstor nas] Reminder: Warning: Pool tank is DEGRADED" {
		t.Errorf("subject %q", m.subject)
	}

	e.setPool(zfs.HealthOnline)
	e.after(time.Minute)
	e.after(BatchWindow)
	m = e.mails(3)[2]
	if m.subject != "[hamstor nas] Resolved: Pool tank is ONLINE again" {
		t.Errorf("subject %q", m.subject)
	}
	contains(t, m.body, "The pool is ONLINE again.", "From ")
	e.after(48 * time.Hour)
	e.mails(3)
	if e.alerts() != "" || e.eventTypes() != "raised mail_sent mail_sent cleared mail_sent" {
		t.Errorf("alerts %q events %q", e.alerts(), e.eventTypes())
	}
}

// A problem shorter than the debounce time leaves no trace.
func TestDebounceShortProblem(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.setPool(zfs.HealthDegraded)
	e.after(0)
	if d := e.svc.state.nextCheck(poolTypes, e.clock, PoolInterval); d != Debounce {
		t.Errorf("next check in %v, want the end of the debounce time", d)
	}
	e.setPool(zfs.HealthOnline)
	e.after(20 * time.Second)
	e.setPool(zfs.HealthDegraded)
	e.after(20 * time.Second) // starts over
	e.after(20 * time.Second)
	e.setPool(zfs.HealthOnline)
	e.after(20 * time.Second)
	e.after(time.Hour)
	e.mails(0)
	if e.eventTypes() != "" {
		t.Errorf("events %q", e.eventTypes())
	}
}

func TestBatchOneMail(t *testing.T) {
	e := newEnv(t)
	e.enable()
	for i := range 3 {
		e.pools.Pools = append(e.pools.Pools, zfs.Pool{Name: fmt.Sprintf("tank%d", i), Health: zfs.HealthFaulted})
	}
	e.after(0)
	e.after(Debounce)
	e.setDrive(drive("sda", drives.SmartStateOK, drives.HealthCritical, drives.Reason{Code: drives.ReasonSmartFailed, Severity: drives.HealthCritical}))
	e.after(5 * time.Second)
	e.after(Debounce) // the drive joins the same mail
	e.after(25 * time.Second)
	m := e.mails(1)[0]
	if m.subject != "[hamstor nas] 4 notifications" {
		t.Errorf("subject %q", m.subject)
	}
	contains(t, m.body, "Pool tank0", "Pool tank1", "Pool tank2", "Critical: S.M.A.R.T. assessment of drive sda is FAILED", "assessment is FAILED")
}

// Worse is news, a lower severity or rising counter is not.
func TestWorsened(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.raisePool()
	e.mails(1)
	e.setPool(zfs.HealthFaulted)
	e.after(time.Minute)
	if e.alerts() != "pool_state:tank:warning" {
		t.Errorf("worsening not debounced: %s", e.alerts())
	}
	e.after(Debounce)
	e.after(BatchWindow)
	contains(t, e.mails(2)[1].body, "* Worse: Critical: Pool tank is FAULTED", "FAULTED")
	e.setPool(zfs.HealthDegraded)
	e.after(time.Minute)
	e.after(time.Hour)
	e.mails(2)
	if e.alerts() != "pool_state:tank:warning" {
		t.Errorf("alerts %s", e.alerts())
	}
}

func TestDriveHealthNewReason(t *testing.T) {
	e := newEnv(t)
	e.enable()
	r := func(code string, v int64) drives.Reason {
		return drives.Reason{Code: code, Severity: drives.HealthWarning, Value: i64(v)}
	}
	set := func(rs ...drives.Reason) {
		e.setDrive(drive("sda", drives.SmartStateOK, drives.HealthWarning, rs...))
		e.after(10 * time.Minute)
		e.after(Debounce)
		e.after(BatchWindow)
	}
	set(r(drives.ReasonReallocated, 8))
	contains(t, e.mails(1)[0].body, "8 reallocated sectors.", "Model: Model X", "Position: no pool known", "Serial number, last 4 characters: ...5sda")
	set(r(drives.ReasonReallocated, 16)) // only the counter rises
	e.mails(1)
	set(r(drives.ReasonReallocated, 16), r(drives.ReasonPending, 1))
	contains(t, e.mails(2)[1].body, "Worse", "16 reallocated", "1 sector pending")
	e.noLeak()
}

// Temperature is an alert of its own: it does not hide or end another one.
func TestTemperatureSeparate(t *testing.T) {
	e := newEnv(t)
	e.enable()
	hot := drives.Reason{Code: drives.ReasonTemperature, Severity: drives.HealthCritical, Value: i64(58), Limit: i64(55)}
	pending := drives.Reason{Code: drives.ReasonPending, Severity: drives.HealthWarning, Value: i64(1)}
	e.setDrive(drive("sda", drives.SmartStateOK, drives.HealthCritical, pending, hot))
	e.after(0)
	e.after(Debounce)
	if e.alerts() != "drive_health:sda:warning" { // not waiting for the temperature
		t.Errorf("alerts %q", e.alerts())
	}
	e.after(TempDebounce - Debounce)
	if e.alerts() != "drive_temperature:sda:critical drive_health:sda:warning" {
		t.Errorf("alerts %q", e.alerts())
	}
	e.after(BatchWindow)
	contains(t, e.mails(1)[0].body, "Temperature 58 °C is at or above 55 °C.")
	e.setDrive(drive("sda", drives.SmartStateOK, drives.HealthWarning, pending))
	e.after(time.Minute)
	if e.alerts() != "drive_health:sda:warning" {
		t.Errorf("alerts %q", e.alerts())
	}
}

// A spike of 5 minutes raises nothing, 10 minutes do.
func TestTemperatureDebounce(t *testing.T) {
	temp := func(v int64, severity string) drives.Drive {
		if severity == drives.HealthOK {
			return drive("sda", drives.SmartStateOK, severity)
		}
		return drive("sda", drives.SmartStateOK, severity, drives.Reason{Code: drives.ReasonTemperature, Severity: severity, Value: i64(v), Limit: i64(45)})
	}
	e := newEnv(t)
	e.enable()
	// minutes checks once a minute, as the drive loop does meanwhile.
	minutes := func(n int, d drives.Drive) {
		e.setDrive(d)
		for range n {
			e.after(time.Minute)
		}
	}
	e.setDrive(temp(50, drives.HealthWarning))
	e.after(0)
	if d := e.svc.state.nextCheck(driveTypes, e.clock, 24*time.Hour); d != time.Minute {
		t.Errorf("next check in %v, want 1 minute", d)
	}
	minutes(5, temp(50, drives.HealthWarning))
	minutes(5, temp(0, drives.HealthOK))
	// The second spike starts over; both together last 10 minutes.
	minutes(6, temp(50, drives.HealthWarning))
	minutes(10, temp(0, drives.HealthOK))
	e.mails(0)
	if e.alerts() != "" || e.eventTypes() != "" {
		t.Fatalf("alerts %q events %q after short spikes", e.alerts(), e.eventTypes())
	}

	minutes(10, temp(50, drives.HealthWarning)) // 9 minutes after the first reading
	if e.alerts() != "" {
		t.Errorf("raised after less than 10 minutes: %q", e.alerts())
	}
	minutes(1, temp(50, drives.HealthWarning))
	if e.alerts() != "drive_temperature:sda:warning" {
		t.Errorf("alerts %q after 10 minutes", e.alerts())
	}
	minutes(1, temp(50, drives.HealthWarning))
	e.mails(1)

	// The critical limit needs 10 minutes of its own.
	minutes(6, temp(58, drives.HealthCritical))
	minutes(1, temp(50, drives.HealthWarning))
	minutes(10, temp(58, drives.HealthCritical))
	if e.alerts() != "drive_temperature:sda:warning" {
		t.Errorf("worse after less than 10 minutes: %q", e.alerts())
	}
	minutes(1, temp(58, drives.HealthCritical))
	if e.alerts() != "drive_temperature:sda:critical" {
		t.Errorf("alerts %q", e.alerts())
	}
	minutes(1, temp(0, drives.HealthOK)) // ends at once
	if e.alerts() != "" {
		t.Errorf("alerts %q", e.alerts())
	}
}

// All other types keep the short debounce time.
func TestDebounceOf(t *testing.T) {
	for _, typ := range append(append([]string{}, poolTypes...), driveTypes...) {
		want := 30 * time.Second
		if typ == TypeDriveTemp {
			want = 10 * time.Minute
		}
		if got := debounceOf(typ); got != want {
			t.Errorf("%s: %v, want %v", typ, got, want)
		}
	}
}

func TestUnreadable(t *testing.T) {
	for _, state := range []string{drives.SmartStateNoData, drives.SmartStateError} {
		e := newEnv(t)
		e.enable()
		// Never readable: no alert, also not after a restart.
		e.setDrive(drive("sda", state, drives.HealthUnknown))
		e.after(0)
		e.after(time.Hour)
		e.restart()
		e.after(0)
		e.after(time.Hour)
		if e.alerts() != "" {
			t.Errorf("%s: alert for a drive that was never readable: %s", state, e.alerts())
		}
		e.setDrive(drive("sda", drives.SmartStateOK, drives.HealthOK))
		e.after(time.Minute)
		e.restart() // "was readable" survives the restart
		e.setDrive(drive("sda", state, drives.HealthUnknown))
		e.after(0)
		e.after(Debounce)
		e.after(BatchWindow)
		if e.alerts() != "drive_unreadable:sda:warning" {
			t.Errorf("%s: alerts %q", state, e.alerts())
		}
		e.mails(1)
		// Asleep or "unsupported" does not mean readable again.
		for _, s := range []string{drives.SmartStateStandby, drives.SmartStateUnsupported, drives.SmartStatePending} {
			e.setDrive(drive("sda", s, drives.HealthUnknown))
			e.after(time.Hour)
			if e.alerts() != "drive_unreadable:sda:warning" {
				t.Errorf("%s ended the alert", s)
			}
		}
		e.setDrive(drive("sda", drives.SmartStateOK, drives.HealthOK))
		e.after(time.Minute)
		e.after(BatchWindow)
		contains(t, e.mails(2)[1].body, "* Resolved: S.M.A.R.T. data of drive sda can be read again", "can be read again")
		e.noLeak()
	}
}

// A drive that falls asleep or becomes unreadable keeps its health alert.
func TestHealthKeptWithoutData(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.setDrive(drive("sda", drives.SmartStateOK, drives.HealthWarning, drives.Reason{Code: drives.ReasonPending, Severity: drives.HealthWarning, Value: i64(1)}))
	e.after(0)
	e.after(Debounce)
	for _, s := range []string{drives.SmartStateStandby, drives.SmartStateError} {
		e.setDrive(drive("sda", s, drives.HealthUnknown))
		e.after(time.Minute)
		contains(t, e.alerts(), "drive_health:sda:warning")
	}
}

// The alert follows the drive, not the kernel name.
func TestDriveRenamed(t *testing.T) {
	e := newEnv(t)
	e.enable()
	bad := drives.Reason{Code: drives.ReasonPending, Severity: drives.HealthWarning, Value: i64(1)}
	a, b := drive("sda", drives.SmartStateOK, drives.HealthWarning, bad), drive("sdb", drives.SmartStateOK, drives.HealthOK)
	e.drives.Drives = []drives.Drive{a, b}
	e.after(0)
	e.after(Debounce)
	a.ID, b.ID = "sdb", "sda"
	e.drives.Drives = []drives.Drive{a, b}
	e.restart()
	e.after(time.Minute)
	if e.alerts() != "drive_health:sdb:warning" || e.eventTypes() != "raised mail_sent" {
		t.Errorf("alerts %q events %q", e.alerts(), e.eventTypes())
	}
}

func TestDriveKeys(t *testing.T) {
	d := func(id, serial string) drives.Drive { return drives.Drive{ID: id, Serial: serial, Size: 5} }
	k := driveKeys([]drives.Drive{d("sda", "S1"), d("sdb", "same"), d("sdc", "same"), d("sdd", "")}, nil)
	seen := map[string]bool{}
	for _, key := range k {
		if seen[key] || strings.Contains(key, "S1") || strings.Contains(key, "same") {
			t.Errorf("keys %v", k)
		}
		seen[key] = true
	}
	// The serial number is missing while the drive cannot be read.
	readable := map[string]knownDrive{k[0]: {Device: "sda", Size: 5}}
	if got := driveKeys([]drives.Drive{d("sda", "")}, readable); got[0] != k[0] {
		t.Error("drive without serial number not recognized")
	}
	if got := driveKeys([]drives.Drive{d("sda", ""), d("sdb", "S1")}, readable); got[0] == k[0] {
		t.Error("key of another present drive reused")
	}
}

func TestGone(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.raisePool()
	e.pools.Pools = nil
	e.after(time.Minute)
	if e.alerts() == "" {
		t.Error("missing pool not debounced")
	}
	e.after(Debounce)
	e.after(BatchWindow)
	contains(t, e.mails(2)[1].body, "No longer present: Pool tank", "The problem may still exist.")
	if e.alerts() != "" {
		t.Errorf("alerts %q", e.alerts())
	}
}

// While the state cannot be read, alerts neither start nor end.
func TestStateNotReadable(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.raisePool()
	stale := e.clock
	for _, st := range []zfs.Status{
		{Available: false, Reason: zfs.ReasonModuleNotLoaded},
		{Available: true, Error: zfs.ErrorCommandFailed},
		{Available: true, Error: zfs.ErrorCommandFailed, StaleSince: &stale, Pools: []zfs.Pool{{Name: "tank", Health: zfs.HealthOnline}}},
		{Available: true, Pools: []zfs.Pool{{Name: "tank", Health: zfs.HealthUnknown}}},
	} {
		e.pools = st
		e.after(time.Minute)
		e.after(time.Minute)
		if e.alerts() != "pool_state:tank:warning" {
			t.Errorf("%+v: alerts %q", st, e.alerts())
		}
	}
	e.mails(1)
}

func TestPoolErrors(t *testing.T) {
	e := newEnv(t)
	e.enable()
	leaf := zfs.Vdev{Name: "disk1", State: zfs.HealthOnline, WriteErrors: u64(2), ChecksumErrors: u64(5)}
	e.pools.Pools = []zfs.Pool{{Name: "tank", Health: zfs.HealthOnline, VdevGroups: []zfs.VdevGroup{{Class: zfs.ClassData,
		Vdevs: []zfs.Vdev{{Name: "mirror-0", State: zfs.HealthOnline, Children: []zfs.Vdev{leaf, {Name: "disk2", State: zfs.HealthOnline}}}}}}}}
	e.after(0)
	e.after(Debounce)
	e.after(BatchWindow)
	contains(t, e.mails(1)[0].body, "Warning: Pool tank has device errors", "0 read, 2 write, 5 checksum", "    Unknown drive (device 1 of mirror-0): 0 read, 2 write, 5 checksum")
	// Device names can contain serial numbers.
	if ev := e.do("GET", "/api/event-log", "").Body.String() + e.do("GET", "/api/alerts/active", "").Body.String() + e.log.String(); strings.Contains(ev, "disk1") {
		t.Error("device name outside the mail")
	}
	e.pools.Pools[0].DataErrors = u64(3)
	e.after(time.Minute)
	e.after(Debounce)
	e.after(BatchWindow)
	contains(t, e.mails(2)[1].body, "Worse: Critical: Pool tank has device errors and data errors", "3 known data errors")

	// Errors counted at a raidz group only.
	o := poolErrors(zfs.Pool{Name: "p", VdevGroups: []zfs.VdevGroup{{Vdevs: []zfs.Vdev{{Name: "raidz1-0", ChecksumErrors: u64(4), Children: []zfs.Vdev{{Name: "d"}}}}}}}, nil)
	if o.result != isActive || o.Reasons[0].Params["checksum"] != "4" {
		t.Errorf("group errors: %+v", o)
	}
}

func TestSwitches(t *testing.T) {
	bad := drive("sda", drives.SmartStateOK, drives.HealthWarning, drives.Reason{Code: drives.ReasonPending, Severity: drives.HealthWarning, Value: i64(1)})
	usb := bad
	usb.USB = true
	for _, c := range []struct {
		name  string
		mod   func(map[string]any)
		drive drives.Drive
		mails int
	}{
		{"all on", func(map[string]any) {}, bad, 1},
		{"drives off", func(m map[string]any) { m["groups"] = map[string]bool{"drives": false} }, bad, 0},
		{"USB, default", func(map[string]any) {}, usb, 0},
		{"USB included", func(m map[string]any) { m["include_usb"] = true }, usb, 1},
		{"off", func(m map[string]any) { m["enabled"] = false }, bad, 0},
	} {
		e := newEnv(t)
		if rec := e.enable(c.mod); rec.Code != 200 {
			t.Fatal(rec.Body)
		}
		e.setDrive(c.drive)
		e.after(0)
		e.after(Debounce)
		e.after(BatchWindow)
		if n := len(e.smtp.received()); n != c.mails {
			t.Errorf("%s: %d mails, want %d", c.name, n, c.mails)
		}
		// The UI shows the alert in any case.
		if e.alerts() != "drive_health:sda:warning" {
			t.Errorf("%s: alerts %q", c.name, e.alerts())
		}
	}
}

// Alerts from before mail was switched on are mailed then.
func TestEnableLater(t *testing.T) {
	e := newEnv(t)
	e.raisePool()
	e.after(48 * time.Hour)
	e.enable()
	e.after(5 * time.Second)
	e.after(BatchWindow)
	contains(t, e.mails(1)[0].body, "* New: Warning: Pool tank is DEGRADED")
}

func TestHourlyLimit(t *testing.T) {
	e := newEnv(t)
	e.enable()
	// A pool that changes all the time: raised and resolved in turn.
	for i := 0; len(e.smtp.received()) < MaxMailsPerHour; i++ {
		if i > 100 {
			t.Fatal("limit never reached")
		}
		e.flap()
	}
	first := e.clock
	before := len(e.svc.state.Sent)
	for range 5 {
		e.flap()
	}
	if before != MaxMailsPerHour || e.svc.state.Suppressed != 10 {
		t.Fatalf("sent %d, suppressed %d", before, e.svc.state.Suppressed)
	}
	e.mails(MaxMailsPerHour)
	if n := strings.Count(e.eventTypes(), EventMailSuppressed); n != 1 {
		t.Errorf("%d suppressed events, want 1", n)
	}
	e.restart() // the limit survives a restart
	e.after(time.Second)
	e.mails(MaxMailsPerHour)
	e.after(time.Hour - e.clock.Sub(first))
	e.after(0)
	e.after(BatchWindow)
	m := e.mails(MaxMailsPerHour + 1)[MaxMailsPerHour]
	if m.subject != "[hamstor nas] 10 more notifications suppressed" {
		t.Errorf("subject %q", m.subject)
	}
	contains(t, m.body, "10 more suppressed: the limit of 20 mails per hour")
}

// Mails about worse alerts and missing objects count toward the limit and
// are suppressed beyond it like all others.
func TestHourlyLimitAllKinds(t *testing.T) {
	e := newEnv(t)
	e.enable()
	start := e.clock
	kinds := map[string]int{}
	// Each round makes three mails: new, worse, no longer present.
	round := func() {
		for _, pools := range [][]zfs.Pool{
			{{Name: "tank", Health: zfs.HealthDegraded}}, {{Name: "tank", Health: zfs.HealthFaulted}}, nil,
		} {
			e.pools.Pools = pools
			e.after(0)
			e.after(Debounce)
			e.after(BatchWindow)
		}
	}
	for i := range 6 {
		round()
		e.mails(3 * (i + 1))
	}
	if n := len(e.svc.state.Sent); n != 18 {
		t.Errorf("%d mails counted, want 18", n)
	}
	round() // two more mails; "no longer present" is the 21st
	round() // all suppressed
	if e.clock.Sub(start) >= time.Hour {
		t.Fatal("test takes longer than the hour it is about")
	}
	for _, m := range e.mails(MaxMailsPerHour) {
		for _, k := range []string{"New: ", "Worse: ", "No longer present: "} {
			if strings.Contains(m.body, "* "+k) {
				kinds[k]++
			}
		}
	}
	if kinds["New: "] != 7 || kinds["Worse: "] != 7 || kinds["No longer present: "] != 6 || e.svc.state.Suppressed != 4 {
		t.Errorf("mails %v, suppressed %d", kinds, e.svc.state.Suppressed)
	}
	if n := strings.Count(e.eventTypes(), KindGone); n != 8 {
		t.Errorf("%d events for missing pools, want all 8", n)
	}
}

// flap raises and resolves a pool alert within one batch window.
func (e *env) flap() {
	e.setPool(zfs.HealthDegraded)
	e.after(0)
	e.after(Debounce)
	e.setPool(zfs.HealthOnline)
	e.after(time.Second)
	e.after(BatchWindow)
}

func TestRetry(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.smtp.set(func() { e.smtp.fail = 2 })
	e.raisePool()
	start := e.clock
	e.after(3*time.Minute - time.Second)
	if e.smtp.connections() != 1 {
		t.Errorf("%d attempts before the first wait is over", e.smtp.connections())
	}
	e.after(time.Second)
	e.mails(0)
	e.after(6 * time.Minute)
	e.mails(1)
	if e.smtp.connections() != 3 || e.clock.Sub(start) > 10*time.Minute {
		t.Errorf("%d attempts in %v", e.smtp.connections(), e.clock.Sub(start))
	}
	if e.eventTypes() != "raised mail_sent" {
		t.Errorf("events %q", e.eventTypes())
	}
}

func TestDeliveryGivenUp(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.smtp.set(func() { e.smtp.fail = 3 })
	e.raisePool()
	for range 20 {
		e.after(time.Minute)
	}
	e.mails(0)
	if e.smtp.connections() != 3 || e.eventTypes() != "raised mail_failed" {
		t.Errorf("%d attempts, events %q", e.smtp.connections(), e.eventTypes())
	}
	last := e.svc.events.Events[1]
	if last.Error != SendRejected || last.Message != "451 try later" {
		t.Errorf("event %+v", last)
	}
	contains(t, e.log.String(), "sending a notification mail failed")
	// Saving the settings gives the alert a new chance.
	e.enable()
	e.after(5 * time.Second)
	e.after(BatchWindow)
	contains(t, e.mails(1)[0].body, "New: Warning: Pool tank")
}

func TestPersistence(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.setPool(zfs.HealthDegraded)
	e.after(0)
	e.after(Debounce)
	e.restart() // before the batch is sent
	if e.alerts() != "pool_state:tank:warning" {
		t.Fatalf("alerts %q", e.alerts())
	}
	e.smtp.set(func() { e.smtp.fail = 1 })
	e.after(BatchWindow)
	e.restart() // between two attempts
	e.after(3 * time.Minute)
	e.mails(1)
	e.restart()
	e.after(time.Hour)
	e.after(BatchWindow)
	e.mails(1) // not raised again
	e.after(23 * time.Hour)
	e.after(BatchWindow)
	e.mails(2) // the reminder is on time
	if e.eventTypes() != "raised mail_sent mail_sent" {
		t.Errorf("events %q", e.eventTypes())
	}
	for path, want := range map[string]os.FileMode{
		SettingsFile: 0o600, EventDir: 0o700 | os.ModeDir,
		filepath.Join(EventDir, stateFile): 0o600, filepath.Join(EventDir, eventFile): 0o600,
	} {
		fi, err := os.Stat(filepath.Join(e.dir, path))
		if err != nil || fi.Mode() != want {
			t.Errorf("%s: %v %v, want %v", path, fi.Mode(), err, want)
		}
	}
}

// A problem seen once before a restart starts its debounce time again.
func TestRestartWhileDebouncing(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.setPool(zfs.HealthDegraded)
	e.after(0)
	e.restart()
	e.after(time.Hour)
	if e.alerts() != "" {
		t.Errorf("alerts %q", e.alerts())
	}
}

func TestDamagedFiles(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.raisePool()
	files := []string{SettingsFile, filepath.Join(EventDir, stateFile), filepath.Join(EventDir, eventFile)}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(e.dir, f), []byte("{broken"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.restart()
	if e.svc.settings.Enabled || e.alerts() != "" || e.eventTypes() != "" {
		t.Error("damaged files used")
	}
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(e.dir, f+".invalid")); err != nil {
			t.Errorf("%s not kept: %v", f, err)
		}
	}
	if n := strings.Count(e.log.String(), "level=ERROR"); n != 3 {
		t.Errorf("%d errors logged", n)
	}
}

// A clock that was ahead must not silence reminders and mails.
func TestClockSetBack(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.raisePool()
	e.clock = e.clock.Add(-365 * 24 * time.Hour)
	e.restart()
	e.after(24 * time.Hour)
	e.after(BatchWindow)
	e.mails(2)
}

func TestEventLogLimit(t *testing.T) {
	e := newEnv(t)
	for range 120 {
		e.flap()
	}
	ev := e.svc.events.Events
	if len(ev) != maxEvents || ev[len(ev)-1].ID != 240 || ev[0].ID != 41 {
		t.Errorf("%d events, %d to %d", len(ev), ev[0].ID, ev[len(ev)-1].ID)
	}
	e.restart()
	if e.svc.Live().LastEvent != 240 {
		t.Errorf("last event %d after restart", e.svc.Live().LastEvent)
	}
}

func TestLocales(t *testing.T) {
	en, de := locales["en"], locales["de"]
	for k, v := range en {
		if de[k] == "" {
			t.Errorf("German text %s missing", k)
		}
		// Same placeholders in both languages.
		for _, part := range strings.Split(v, "{")[1:] {
			name, _, _ := strings.Cut(part, "}")
			if !strings.Contains(de[k], "{"+name+"}") {
				t.Errorf("German text %s lacks {%s}", k, name)
			}
		}
	}
	// A text with a number also has one for "1", unless it fits that, too.
	fits := []string{"subject.many", "suppressed", "headline.drive_health", "headline.reason.temperature_high",
		"headline.reason.nvme_percentage_used", "headline.reason.nvme_spare_low", "reason.nvme_critical_warning", "reason.nvme_percentage_used", "reason.nvme_spare_low", "reason.temperature_high"}
	for k, v := range en {
		if strings.HasSuffix(k, ".one") || !strings.Contains(v, "{count}") && !strings.Contains(v, "{value}") {
			continue
		}
		if has := en[k+".one"] != ""; has == slices.Contains(fits, k) {
			t.Errorf("text %s: singular %v", k, has)
		}
	}
	for tr, want := range map[string][2]string{"en": {"1 reallocated sector.", "21 reallocated sectors."}, "de": {"1 umgelagerter Sektor.", "21 umgelagerte Sektoren."}} {
		for i, n := range []string{"1", "21"} {
			if got := translator(locales[tr]).reason(Reason{Code: drives.ReasonReallocated, Params: map[string]string{"value": n}}); got != want[i] {
				t.Errorf("%s: %q", tr, got)
			}
		}
	}
	if len(de) != len(en) {
		t.Errorf("%d German, %d English texts", len(de), len(en))
	}
	for _, code := range []string{
		drives.ReasonSmartFailed, drives.ReasonAttributeFailing, drives.ReasonAttributeFailedPast, drives.ReasonReallocated,
		drives.ReasonPending, drives.ReasonOfflineUncorrectable, drives.ReasonCRCErrors, drives.ReasonNVMeCriticalWarning,
		drives.ReasonNVMeMediaErrors, drives.ReasonNVMeWearHigh, drives.ReasonNVMeSpareLow, drives.ReasonTemperature,
		"pool_state", "device_errors", "data_errors", "smart_" + drives.SmartStateNoData, "smart_" + drives.SmartStateError,
	} {
		if en["reason."+code] == "" {
			t.Errorf("no text for reason %s", code)
		}
	}
}

func TestGermanMail(t *testing.T) {
	e := newEnv(t)
	e.enable(func(m map[string]any) { m["language"] = "de" })
	e.raisePool()
	m := e.mails(1)[0]
	if m.subject != "[hamstor nas] Warnung: Pool tank ist DEGRADED" {
		t.Errorf("subject %q", m.subject)
	}
	contains(t, m.body, "* Neu: Warnung: Pool tank ist DEGRADED", "Der Zustand des Pools ist DEGRADED.", "Seite „Ereignisse“")
}
