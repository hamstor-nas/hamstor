// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/zfs"
)

func policy() zfs.PolicyStatus {
	return zfs.PolicyStatus{Policy: zfs.Policy{ID: "0123456789abcdef", Dataset: "tank/a", Enabled: true, Keep: zfs.Keep{Hourly: 1}}}
}

func missing(result, code, detail string) zfs.PolicyStatus {
	p := policy()
	p.Missing, p.LastRun = true, &zfs.PolicyRun{Result: result, Code: code, Detail: detail}
	return p
}

// afterPolicies moves the clock, then checks the policies and sends.
func (e *env) afterPolicies(d time.Duration) {
	e.clock = e.clock.Add(d)
	e.svc.checkPolicies()
	e.svc.sendDue(e.t.Context())
}

func TestPolicyAlerts(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.policies = []zfs.PolicyStatus{policy()}
	e.afterPolicies(time.Minute)
	if a := e.alerts(); a != "" {
		t.Errorf("alerts %s", a)
	}

	// Skipped: one mail, then the reminder; not one per hour.
	e.policies[0] = missing(zfs.RunSkipped, zfs.CodeLowSpace, "4")
	for range 5 * 60 {
		e.afterPolicies(time.Minute)
	}
	m := e.mails(1)[0]
	if e.alerts() != "snapshot_missing:tank/a:warning" || m.subject != "[hamstor nas] Warning: Automatic snapshot of tank/a skipped: only 4 % of the pool is free" ||
		!strings.Contains(m.body, "Skipped: only 4 % of the pool is free; at least 5 % are needed.") {
		t.Errorf("%s: %s\n%s", e.alerts(), m.subject, m.body)
	}
	e.afterPolicies(20 * time.Hour)
	e.afterPolicies(2 * time.Minute)
	if m = e.mails(2)[1]; !strings.Contains(m.subject, "Reminder") {
		t.Errorf("%s", m.subject)
	}
	// Another reason is news.
	e.policies[0] = missing(zfs.RunFailed, zfs.CodeNoSpace, "cannot create snapshot: out of space")
	for range 4 {
		e.afterPolicies(time.Minute)
	}
	if m = e.mails(3)[2]; !strings.Contains(m.body, "Worse") || !strings.Contains(m.body, "Failed: cannot create snapshot: out of space") {
		t.Errorf("%s\n%s", m.subject, m.body)
	}
	e.policies[0] = policy()
	e.afterPolicies(time.Minute)
	e.afterPolicies(time.Minute)
	if m = e.mails(4)[3]; !strings.Contains(m.subject, "Resolved") || !strings.Contains(m.body, "No automatic snapshot is missing any more.") {
		t.Errorf("%s\n%s", m.subject, m.body)
	}
	if got := e.eventTypes(); got != "raised mail_sent mail_sent worsened mail_sent cleared mail_sent" {
		t.Errorf("events %s", got)
	}
}

// Snapshots that cannot be deleted are reported once each, without reminders.
func TestPolicyAlertRetention(t *testing.T) {
	e := newEnv(t)
	e.enable()
	p := policy()
	p.Blocked = []zfs.BlockedSnapshot{{Snapshot: "tank/a@hamstor-auto-1", Code: zfs.CodeSnapshotHasHolds}}
	e.policies = []zfs.PolicyStatus{p}
	for range 100 {
		e.afterPolicies(time.Hour)
	}
	if m := e.mails(1)[0]; !strings.Contains(m.body, "tank/a@hamstor-auto-1 has a hold.") {
		t.Errorf("%s", m.body)
	}
	p.Blocked = append(p.Blocked, zfs.BlockedSnapshot{Snapshot: "tank/a@hamstor-auto-2", Code: zfs.CodeSnapshotHasClones},
		zfs.BlockedSnapshot{Snapshot: "tank/a@hamstor-auto-3", Code: zfs.CodeActionFailed, Message: "cannot destroy snapshot"})
	e.policies = []zfs.PolicyStatus{p}
	for range 100 {
		e.afterPolicies(time.Hour)
	}
	if m := e.mails(2)[1]; !strings.Contains(m.body, "tank/a@hamstor-auto-2 has clones.") || !strings.Contains(m.body, "tank/a@hamstor-auto-3: cannot destroy snapshot") {
		t.Errorf("%s", m.body)
	}
	// Many: the list ends at some point.
	for i := range 50 {
		p.Blocked = append(p.Blocked, zfs.BlockedSnapshot{Snapshot: fmt.Sprintf("tank/a@x%d", i), Code: zfs.CodeSnapshotHasHolds})
	}
	o := observePolicies([]zfs.PolicyStatus{p})
	if r := o[1].Reasons; len(r) != maxSnapshots+1 || r[maxSnapshots].Params["count"] != "43" {
		t.Errorf("%+v", r)
	}
	// Gone with the policy.
	e.policies = nil
	for range 4 {
		e.afterPolicies(time.Minute)
	}
	if m := e.mails(3)[2]; !strings.Contains(m.body, "The policy was switched off or removed, or its dataset no longer exists.") || e.alerts() != "" {
		t.Errorf("%s", m.body)
	}
}

func TestPolicyAlertOrphaned(t *testing.T) {
	e := newEnv(t)
	e.enable(func(m map[string]any) { m["language"] = "de" })
	p := policy()
	p.Orphaned, p.Missing, p.LastRun = true, true, &zfs.PolicyRun{Code: zfs.CodeLowSpace}
	off := policy()
	off.ID, off.Enabled, off.Orphaned = "ffffffffffffffff", false, true
	e.policies = []zfs.PolicyStatus{p, off}
	for range 100 {
		e.afterPolicies(time.Hour)
	}
	if m := e.mails(1)[0]; e.alerts() != "snapshot_orphaned:tank/a:warning" || !strings.Contains(m.body, "Dataset tank/a mit Snapshot-Richtlinie fehlt") {
		t.Errorf("%s\n%s", e.alerts(), m.body)
	}
	// A restart does not report it again.
	e.restart()
	for range 5 {
		e.afterPolicies(time.Hour)
	}
	e.mails(1)
}

// The group can be switched off; settings saved before it existed have it on.
func TestPolicyAlertGroup(t *testing.T) {
	e := newEnv(t)
	e.enable(func(m map[string]any) { m["groups"] = map[string]bool{"snapshots": false} })
	e.policies = []zfs.PolicyStatus{missing(zfs.RunSkipped, zfs.CodePoolReadOnly, "")}
	for range 5 {
		e.afterPolicies(time.Minute)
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
	old := strings.Replace(string(data), "\"smart_unreadable\": true,\n    \"snapshots\": false", "\"smart_unreadable\": true", 1)
	if old == string(data) {
		t.Fatalf("%s", data)
	}
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	e.restart()
	var s SettingsResponse
	if err := json.Unmarshal(e.do(http.MethodGet, "/api/notifications/settings", "").Body.Bytes(), &s); err != nil || !s.Groups.Snapshots || !s.Enabled {
		t.Errorf("%+v %v", s, err)
	}
}

// Every reason has a text in both languages, without a placeholder left, and
// nothing can add a line to the header.
func TestPolicyTexts(t *testing.T) {
	var reasons []Reason
	for _, code := range []string{zfs.CodeLowSpace, zfs.CodePoolNotOnline, zfs.CodePoolReadOnly, zfs.CodePoolNotFound, zfs.CodeActionInProgress,
		zfs.CodeUnavailable, zfs.CodeCommandFailed, zfs.CodeActionTimeout, "anything"} {
		reasons = append(reasons, missingReason(&zfs.PolicyRun{Code: code, Detail: "7"}), missingReason(&zfs.PolicyRun{Code: code}))
	}
	for _, code := range []string{zfs.CodeSnapshotHasHolds, zfs.CodeSnapshotHasClones, zfs.CodeActionFailed} {
		reasons = append(reasons, blockedReason(zfs.BlockedSnapshot{Snapshot: "tank/a@x", Code: code}))
	}
	reasons = append(reasons, Reason{Code: "snapshot_more_blocked", Params: map[string]string{"count": "3"}}, Reason{Code: "snapshot_dataset_missing"})
	for lang, l := range locales {
		tr := translator(l)
		for _, r := range reasons {
			if text := tr.reason(r); strings.HasPrefix(text, "reason.") || strings.ContainsAny(text, "{}") {
				t.Errorf("%s %s: %s", lang, r.Code, text)
			}
		}
		for _, typ := range policyTypes {
			for _, key := range []string{"headline.", "headline.cleared.", "headline.gone.", "cleared."} {
				if text := tr.t(key+typ, "object", "tank"); strings.HasPrefix(text, key) || strings.ContainsAny(text, "{}") {
					t.Errorf("%s %s: %s", lang, typ, text)
				}
			}
		}
		c := condition{Alert: Alert{Type: TypeSnapshotMissing, Object: "tank/a\r\nBcc: x@example.org", Severity: SeverityWarning}}
		msg := string(message(DefaultSettings(), "id", tr.subject(outMail{Items: []item{{Kind: KindRaised, Condition: c}}}, "nas"), "", time.Unix(0, 0)))
		if strings.Contains(msg, "\nBcc:") {
			t.Errorf("header injection: %s", msg)
		}
	}
}
