// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/sysinfo"
)

// afterMemory moves the clock, then checks the memory and sends.
func (e *env) afterMemory(d time.Duration) {
	e.clock = e.clock.Add(d)
	e.svc.checkMemory()
	e.svc.sendDue(e.t.Context())
}

func n(v uint64) *uint64 { return &v }

// setMemory sets the counters of mc0, mc1, ...; nil is a counter that
// cannot be read.
func (e *env) setMemory(uncorrectable ...*uint64) {
	e.memory = sysinfo.ECC{Detected: len(uncorrectable) > 0, Controllers: []sysinfo.MemoryController{}}
	for i, ue := range uncorrectable {
		e.memory.Controllers = append(e.memory.Controllers, sysinfo.MemoryController{
			Name: "mc" + string(rune('0'+i)), Corrected: n(7), Uncorrectable: ue, Modules: []sysinfo.MemoryModule{}})
	}
}

func TestMemoryAlert(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.setMemory(n(0), n(0))
	e.afterMemory(time.Minute)
	if a := e.alerts(); a != "" {
		t.Fatalf("alerts %s", a)
	}

	// Corrected errors are only shown; an uncorrectable one is critical,
	// after the usual 30 seconds, and mailed once.
	e.setMemory(n(0), n(2))
	e.afterMemory(time.Minute)
	if a := e.alerts(); a != "" {
		t.Fatalf("before the debounce: %s", a)
	}
	for range 30 {
		e.afterMemory(time.Minute)
	}
	if a := e.alerts(); a != "memory_errors:mc1:critical" {
		t.Fatalf("alerts %q", a)
	}
	e.afterMemory(BatchWindow)
	m := e.mails(1)[0]
	if m.subject != "[hamstor nas] Critical: Memory controller mc1 reports 2 uncorrectable errors" ||
		!strings.Contains(m.body, "2 uncorrectable memory errors since the system started.") {
		t.Errorf("%s\n%s", m.subject, m.body)
	}

	// The same number again is no news; one more error is, once.
	for range 60 {
		e.afterMemory(time.Minute)
	}
	e.mails(1)
	e.setMemory(n(0), n(3))
	for range 5 {
		e.afterMemory(time.Minute)
	}
	e.afterMemory(BatchWindow)
	if m := e.mails(2)[1]; m.subject != "[hamstor nas] Critical: Memory controller mc1 reports 3 uncorrectable errors" ||
		!strings.Contains(m.body, "* Worse: Critical: Memory controller mc1 reports 3 uncorrectable errors") {
		t.Errorf("%s\n%s", m.subject, m.body)
	}
	for range 60 {
		e.afterMemory(time.Minute)
	}
	e.mails(2)

	// A counter that cannot be read, or a list that cannot be read, ends
	// nothing.
	e.setMemory(n(0), nil)
	for range 10 {
		e.afterMemory(time.Minute)
	}
	e.memory = sysinfo.ECC{Unreadable: true, Controllers: []sysinfo.MemoryController{}}
	for range 10 {
		e.afterMemory(time.Minute)
	}
	if a := e.alerts(); a != "memory_errors:mc1:critical" {
		t.Fatalf("alerts %q", a)
	}

	// After a reboot the counter is 0: resolved, with a word of caution.
	e.setMemory(n(0), n(0))
	e.afterMemory(time.Minute)
	e.afterMemory(BatchWindow)
	m = e.mails(3)[2]
	if m.subject != "[hamstor nas] Resolved: Memory controller mc1 reports no uncorrectable errors any more" ||
		!strings.Contains(m.body, "after a restart this does not mean that the memory is fine") {
		t.Errorf("%s\n%s", m.subject, m.body)
	}
	if got := e.eventTypes(); got != "raised mail_sent worsened mail_sent cleared mail_sent" {
		t.Errorf("events %s", got)
	}
	if strings.Contains(e.log.String(), "level=ERROR") {
		t.Errorf("%s", e.log)
	}
}

// Counters start at 0 with every boot: an error already counted at the
// first check is an alert, and a restart of hamstor with an active alert
// sends nothing new.
func TestMemoryAlertAtStart(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.setMemory(n(1))
	for range 3 {
		e.afterMemory(time.Minute)
	}
	e.afterMemory(BatchWindow)
	if m := e.mails(1)[0]; m.subject != "[hamstor nas] Critical: Memory controller mc0 reports 1 uncorrectable error" {
		t.Errorf("%s", m.subject)
	}
	e.restart()
	for range 30 {
		e.afterMemory(time.Minute)
	}
	e.mails(1)
	if a := e.alerts(); a != "memory_errors:mc0:critical" {
		t.Errorf("alerts %q", a)
	}

	// The EDAC driver is gone: no longer present.
	e.setMemory()
	e.afterMemory(time.Minute)
	e.afterMemory(time.Minute)
	e.afterMemory(BatchWindow)
	m := e.mails(2)[1]
	if m.subject != "[hamstor nas] No longer present: Memory controller mc0 (reported uncorrectable errors)" ||
		!strings.Contains(m.body, "no longer reported by EDAC") {
		t.Errorf("%s\n%s", m.subject, m.body)
	}
}

// The group can be switched off; settings saved before it existed have it on.
func TestMemoryAlertGroup(t *testing.T) {
	e := newEnv(t)
	e.enable(func(m map[string]any) { m["groups"] = map[string]bool{"memory": false} })
	e.setMemory(n(1))
	for range 5 {
		e.afterMemory(time.Minute)
	}
	e.mails(0)
	if e.alerts() == "" {
		t.Error("no alert")
	}

	path := filepath.Join(e.dir, SettingsFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Replace(string(data), "\"snapshots\": true,\n    \"memory\": false", "\"snapshots\": true", 1)
	if old == string(data) {
		t.Fatalf("%s", data)
	}
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	e.restart()
	var s SettingsResponse
	if err := json.Unmarshal(e.do(http.MethodGet, "/api/notifications/settings", "").Body.Bytes(), &s); err != nil || !s.Groups.Memory || !s.Enabled {
		t.Errorf("%+v %v", s, err)
	}
}

func TestObserveMemory(t *testing.T) {
	if list, ok := observeMemory(sysinfo.ECC{Unreadable: true}); ok || list != nil {
		t.Error("unreadable list")
	}
	list, ok := observeMemory(sysinfo.ECC{Detected: true, Controllers: []sysinfo.MemoryController{
		{Name: "mc0", Corrected: n(100), Uncorrectable: n(0)},
		{Name: "mc1", Uncorrectable: n(5)},
		{Name: "mc2", Corrected: n(1)},
	}})
	if !ok || len(list) != 3 || list[0].result != isClear || list[1].result != isActive || list[2].result != isUnknown ||
		list[1].Severity != SeverityCritical || list[1].Key != "mc1" || memoryErrors(list[1].Reasons) != 5 {
		t.Errorf("%+v", list)
	}
}
