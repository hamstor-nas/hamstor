// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// GUIDs of the real file-backed import samples.
const (
	guidHealthy = "18399987758952074305"
	guidMissing = "14917544975521175050"
	guidOther   = "9843321266909843628"
)

func TestValidGUID(t *testing.T) {
	for s, want := range map[string]bool{
		guidHealthy: true, guidOther: true, "1": true,
		"18446744073709551615": true, // max uint64
		"18446744073709551616": false, "0": false, "": false, "012": false, "-1": false, "+1": false,
		"1e5": false, " 1": false, "1 ": false, "0x1f": false, "tank": false, "1;rm": false,
		"123456789012345678901": false,
	} {
		if got := ValidGUID(s); got != want {
			t.Errorf("ValidGUID(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestParseImportReal(t *testing.T) {
	recs, skipped, err := parseImport(fixture(t, "real/import-file-backed.txt"))
	if err != nil || skipped != 0 || len(recs) != 2 {
		t.Fatalf("recs %d, skipped %d, err %v", len(recs), skipped, err)
	}
	missing, healthy := toImportable(recs[0]), toImportable(recs[1])
	if missing.Name != "missing" || missing.GUID != guidMissing || missing.State != HealthDegraded ||
		!missing.MissingDevices || !missing.Importable || missing.NeedsForce || missing.OtherSystem {
		t.Errorf("missing: %+v", missing)
	}
	if !strings.HasPrefix(missing.Action, "The pool can be imported despite missing or damaged devices.") ||
		!strings.Contains(missing.Action, "\nfault tolerance") || missing.Status != "One or more devices are missing from the system." {
		t.Errorf("missing texts: %q / %q", missing.Status, missing.Action)
	}
	wantDevs := []ImportDevice{
		{Name: "missing", State: HealthDegraded, Depth: 0},
		{Name: "mirror-0", State: HealthDegraded, Depth: 1},
		{Name: "/srv/pools/b1", State: HealthOnline, Depth: 2},
		{Name: "/srv/pools/b2", State: HealthUnavail, Depth: 2, Note: "cannot open"},
	}
	if len(missing.Devices) != len(wantDevs) {
		t.Fatalf("devices %+v", missing.Devices)
	}
	for i, d := range wantDevs {
		if missing.Devices[i] != d {
			t.Errorf("device %d: %+v, want %+v", i, missing.Devices[i], d)
		}
	}
	if healthy.Name != "healthy" || healthy.GUID != guidHealthy || healthy.State != HealthOnline ||
		healthy.MissingDevices || !healthy.Importable || healthy.NeedsForce || healthy.Status != "" || len(healthy.Devices) != 4 {
		t.Errorf("healthy: %+v", healthy)
	}

	recs, _, err = parseImport(fixture(t, "real/import-other-system.txt"))
	if err != nil || len(recs) != 1 {
		t.Fatalf("other: %d %v", len(recs), err)
	}
	other := toImportable(recs[0])
	if other.Name != "other" || other.GUID != guidOther || !other.OtherSystem || !other.NeedsForce ||
		!other.Importable || other.MissingDevices || other.Status != "The pool was last accessed by another system." {
		t.Errorf("other: %+v", other)
	}
}

func TestParseImportTolerant(t *testing.T) {
	for _, tc := range []struct {
		name    string
		in      string
		recs    int
		skipped int
		err     bool
	}{
		{"empty", "", 0, 0, false},
		{"blank lines", "\n\n  \n", 0, 0, false},
		{"garbage", "something unexpected\n", 0, 0, true},
		{"invalid pool name", "   pool: mirror\n     id: 123\n  state: ONLINE\n", 0, 1, false},
		{"invalid id", "   pool: tank\n     id: 0123\n  state: ONLINE\n", 0, 1, false},
		{"id with injection", "   pool: tank\n     id: 1 -f\n  state: ONLINE\n", 0, 1, false},
		{"missing id", "   pool: tank\n  state: ONLINE\n", 0, 1, false},
		{"unknown keys and state", "   pool: tank\n     id: 42\n  state: WEIRD\n  color: blue\nconfig:\n\n\ttank  WEIRD\n", 1, 0, false},
		{"CRLF", "   pool: tank\r\n     id: 42\r\n  state: ONLINE\r\n", 1, 0, false},
	} {
		recs, skipped, err := parseImport([]byte(tc.in))
		if len(recs) != tc.recs || skipped != tc.skipped || (err != nil) != tc.err {
			t.Errorf("%s: recs %d, skipped %d, err %v", tc.name, len(recs), skipped, err)
		}
	}
	recs, _, _ := parseImport([]byte("   pool: tank\n     id: 42\n  state: WEIRD\n"))
	if p := toImportable(recs[0]); p.State != HealthUnknown || p.Importable {
		t.Errorf("unknown state: %+v", p)
	}
	recs, _, _ = parseImport([]byte("   pool: tank\n     id: 42\n  state: UNAVAIL\n action: The pool cannot be imported due to damaged devices or data.\n"))
	if p := toImportable(recs[0]); p.Importable {
		t.Errorf("unavailable pool importable: %+v", p)
	}
}

func TestImportArgs(t *testing.T) {
	for _, tc := range []struct {
		ro, force bool
		want      string
	}{
		{false, false, "import -d /srv/a -d /srv/b 42"},
		{true, false, "import -d /srv/a -d /srv/b -o readonly=on 42"},
		{false, true, "import -d /srv/a -d /srv/b -f 42"},
		{true, true, "import -d /srv/a -d /srv/b -o readonly=on -f 42"},
	} {
		if got := strings.Join(importArgs([]string{"/srv/a", "/srv/b"}, "42", tc.ro, tc.force), " "); got != tc.want {
			t.Errorf("%v %v: %q", tc.ro, tc.force, got)
		}
	}
}

func TestCheckImport(t *testing.T) {
	ok := ImportablePool{Name: "tank", Importable: true}
	foreign := ImportablePool{Name: "tank", Importable: true, NeedsForce: true, OtherSystem: true}
	for _, tc := range []struct {
		name     string
		p        ImportablePool
		force    bool
		imported map[string]bool
		want     string
	}{
		{"plain", ok, false, nil, ""},
		{"force not needed", ok, true, nil, CodeForceNotNeeded},
		{"foreign without force", foreign, false, nil, CodeForceRequired},
		{"foreign with force", foreign, true, nil, ""},
		{"name conflict", ok, false, map[string]bool{"tank": true}, CodePoolNameConflict},
		{"name conflict wins over force", foreign, true, map[string]bool{"tank": true}, CodePoolNameConflict},
		{"not importable", ImportablePool{Name: "tank"}, false, nil, CodePoolNotImportable},
	} {
		if got := checkImport(tc.p, tc.force, tc.imported); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// importEnv: no pools imported (real empty list), search paths
// <tmp>/pools and <tmp>/foreign answering with the real samples.
type importEnv struct {
	*actionEnv
	pools, foreign string
}

func newImportEnv(t *testing.T) *importEnv {
	t.Helper()
	e := newActionEnv(t, "real/healthy")
	dir := t.TempDir()
	pools, foreign := filepath.Join(dir, "pools"), filepath.Join(dir, "foreign")
	for _, d := range []string{pools, foreign} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.actions.imp.paths = []string{pools, foreign}
	e.runner.set(e.zpool, listArgs, fixture(t, "real/list-no-pools.json"), nil)
	e.runner.set(e.zpool, statusArgs, fixture(t, "real/status-no-pools.json"), nil)
	e.runner.set(e.zpool, []string{"import", "-d", pools}, fixture(t, "real/import-file-backed.txt"), nil)
	e.runner.set(e.zpool, []string{"import", "-d", foreign}, fixture(t, "real/import-other-system.txt"), nil)
	return &importEnv{actionEnv: e, pools: pools, foreign: foreign}
}

func (e *importEnv) scan(t *testing.T) ImportScan {
	t.Helper()
	rec := e.do(http.MethodPost, "/api/zfs/import/scan", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("scan: %d %s", rec.Code, rec.Body)
	}
	var s ImportScan
	if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRealNoPools(t *testing.T) {
	e := newImportEnv(t)
	st := e.svc.Status(context.Background())
	if !st.Available || st.Error != "" || len(st.Pools) != 0 {
		t.Fatalf("status %+v", st)
	}
}

func TestImportScan(t *testing.T) {
	e := newImportEnv(t)
	missingDir := filepath.Join(t.TempDir(), "gone")
	e.actions.imp.paths = append(e.actions.imp.paths, missingDir)
	s := e.scan(t)
	if len(s.Paths) != 3 || s.Paths[0].Error != "" || s.Paths[1].Error != "" || s.Paths[2].Error != ScanPathNotFound {
		t.Errorf("paths %+v", s.Paths)
	}
	if len(s.Pools) != 3 {
		t.Fatalf("pools %+v", s.Pools)
	}
	byName := map[string]ImportablePool{}
	for _, p := range s.Pools {
		byName[p.Name] = p
	}
	if p := byName["other"]; !p.NeedsForce || len(p.SearchPaths) != 1 || p.SearchPaths[0] != e.foreign {
		t.Errorf("other %+v", p)
	}
	if p := byName["healthy"]; p.NeedsForce || p.NameConflict || p.SearchPaths[0] != e.pools {
		t.Errorf("healthy %+v", p)
	}
	if e.audit.Len() != 0 {
		t.Errorf("scan audited: %s", e.audit)
	}
	// The scan is an explicit POST; GET is not allowed.
	for _, m := range []string{http.MethodGet, http.MethodPut} {
		if rec := e.do(m, "/api/zfs/import/scan", ""); rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST" {
			t.Errorf("%s scan: %d %s", m, rec.Code, rec.Body)
		}
	}
}

func TestImportScanPathFailure(t *testing.T) {
	e := newImportEnv(t)
	e.runner.set(e.zpool, []string{"import", "-d", e.foreign}, nil, &CommandError{
		Command: "zpool import", ExitCode: 1, Stderr: "cannot open device\n"})
	s := e.scan(t)
	if s.Paths[1].Error != ScanPathFailed || s.Paths[1].Message != "cannot open device" || len(s.Pools) != 2 {
		t.Errorf("scan %+v", s)
	}
	if !strings.Contains(e.app.String(), "scanning for importable pools failed") {
		t.Errorf("app %s", e.app)
	}
}

func TestImportScanMergesByGUID(t *testing.T) {
	e := newImportEnv(t)
	e.runner.set(e.zpool, []string{"import", "-d", e.foreign}, fixture(t, "real/import-file-backed.txt"), nil)
	s := e.scan(t)
	if len(s.Pools) != 2 || len(s.Pools[0].SearchPaths) != 2 {
		t.Errorf("pools %+v", s.Pools)
	}
	e.runner.set(e.zpool, []string{"import", "-d", e.pools, "-d", e.foreign, guidHealthy}, nil, nil)
	if rec := e.do(http.MethodPost, "/api/zfs/import/"+guidHealthy, `{"confirm":true}`); rec.Code != http.StatusOK {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestImportPreview(t *testing.T) {
	e := newImportEnv(t)
	if rec := e.do(http.MethodGet, "/api/zfs/import/"+guidHealthy, ""); rec.Code != http.StatusConflict || errorCode(t, rec).Error != CodeScanRequired {
		t.Fatalf("before scan: %d %s", rec.Code, rec.Body)
	}
	e.scan(t)
	rec := e.do(http.MethodGet, "/api/zfs/import/"+guidHealthy+"?read_only=true", "")
	var info ImportInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	want := e.zpool + " import -d " + e.pools + " -o readonly=on " + guidHealthy
	if info.Pool != "healthy" || info.Confirm != ConfirmSimple || !info.Allowed || info.Command != want {
		t.Errorf("info %+v", info)
	}
	rec = e.do(http.MethodGet, "/api/zfs/import/"+guidOther, "")
	if !strings.Contains(rec.Body.String(), `"allowed":false,"reason":"force_required"`) {
		t.Errorf("other: %s", rec.Body)
	}
	rec = e.do(http.MethodGet, "/api/zfs/import/"+guidOther+"?force=true", "")
	if !strings.Contains(rec.Body.String(), `"confirm":"typed"`) || !strings.Contains(rec.Body.String(), `-f `+guidOther) {
		t.Errorf("other force: %s", rec.Body)
	}
	for _, target := range []string{"/api/zfs/import/42", "/api/zfs/import/0042", "/api/zfs/import/" + guidHealthy + "?force=1"} {
		rec = e.do(http.MethodGet, target, "")
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", target, rec.Code)
		}
	}
	// The cached scan expires.
	e.svc.now = func() time.Time { return testClock.Add(importScanTTL + time.Second) }
	if rec := e.do(http.MethodGet, "/api/zfs/import/"+guidHealthy, ""); errorCode(t, rec).Error != CodeScanRequired {
		t.Errorf("expired: %s", rec.Body)
	}
	if n := e.runner.callCount(); strings.Count(strings.Join(e.runner.calls, "\n"), "import -d") != 2 {
		t.Errorf("previews ran zpool import (%d calls): %v", n, e.runner.calls)
	}
}

func TestImportSuccess(t *testing.T) {
	e := newImportEnv(t)
	e.runner.set(e.zpool, []string{"import", "-d", e.pools, "-o", "readonly=on", guidHealthy}, nil, nil)
	// No scan before: the import scans by itself.
	rec := e.do(http.MethodPost, "/api/zfs/import/"+guidHealthy, `{"confirm":true,"read_only":true}`)
	if rec.Code != http.StatusOK || !e.ran("import", "-d", e.pools, "-o", "readonly=on", guidHealthy) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"pool":"healthy"`) {
		t.Errorf("body %s", rec.Body)
	}
	want := "action=zfs.pool.import target=healthy guid=" + guidHealthy + " readonly=true force=false result=success"
	if !strings.Contains(e.audit.String(), want) {
		t.Errorf("audit %s", e.audit)
	}
}

func TestImportForce(t *testing.T) {
	e := newImportEnv(t)
	args := []string{"import", "-d", e.foreign, "-f", guidOther}
	e.runner.set(e.zpool, args, nil, nil)
	for _, tc := range []struct {
		body   string
		status int
		code   string
	}{
		{`{"confirm":true}`, http.StatusConflict, CodeForceRequired},
		{`{"confirm":true,"force":true}`, http.StatusBadRequest, CodeConfirmationRequired},
		{`{"confirm":true,"force":true,"confirm_name":"others"}`, http.StatusBadRequest, CodeConfirmationMismatch},
	} {
		rec := e.do(http.MethodPost, "/api/zfs/import/"+guidOther, tc.body)
		if rec.Code != tc.status || errorCode(t, rec).Error != tc.code {
			t.Errorf("%s: %d %s", tc.body, rec.Code, rec.Body)
		}
	}
	if e.ran(args...) {
		t.Fatal("imported without force confirmation")
	}
	rec := e.do(http.MethodPost, "/api/zfs/import/"+guidOther, `{"confirm":true,"force":true,"confirm_name":"other"}`)
	if rec.Code != http.StatusOK || !e.ran(args...) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(e.audit.String(), "target=other guid="+guidOther+" readonly=false force=true result=success") ||
		!strings.Contains(e.audit.String(), "readonly=false force=false result=refused reason=force_required") {
		t.Errorf("audit %s", e.audit)
	}
	// Force where it is not needed.
	rec = e.do(http.MethodPost, "/api/zfs/import/"+guidHealthy, `{"confirm":true,"force":true,"confirm_name":"healthy"}`)
	if rec.Code != http.StatusConflict || errorCode(t, rec).Error != CodeForceNotNeeded {
		t.Errorf("force not needed: %d %s", rec.Code, rec.Body)
	}
}

func TestImportNameConflict(t *testing.T) {
	e := newImportEnv(t)
	// "tank" and "scratch" are imported; a scanned pool is named tank.
	e.runner.set(e.zpool, listArgs, fixture(t, "real/list-healthy.json"), nil)
	e.runner.set(e.zpool, statusArgs, fixture(t, "real/status-healthy.json"), nil)
	sample := strings.ReplaceAll(string(fixture(t, "real/import-file-backed.txt")), "healthy", "tank")
	e.runner.set(e.zpool, []string{"import", "-d", e.pools}, []byte(sample), nil)
	s := e.scan(t)
	for _, p := range s.Pools {
		if (p.Name == "tank") != p.NameConflict {
			t.Errorf("%s: name_conflict %v", p.Name, p.NameConflict)
		}
	}
	rec := e.do(http.MethodPost, "/api/zfs/import/"+guidHealthy, `{"confirm":true}`)
	if rec.Code != http.StatusConflict || errorCode(t, rec).Error != CodePoolNameConflict {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(e.audit.String(), "target=tank guid="+guidHealthy+" readonly=false force=false result=refused reason=pool_name_conflict") {
		t.Errorf("audit %s", e.audit)
	}
}

func TestImportRefusals(t *testing.T) {
	e := newImportEnv(t)
	for _, tc := range []struct {
		guid, body string
		status     int
		code       string
		audited    bool
	}{
		{"0123", `{"confirm":true}`, http.StatusBadRequest, CodeInvalidGUID, false},
		{"tank", `{"confirm":true}`, http.StatusBadRequest, CodeInvalidGUID, false},
		{"42", `{"confirm":true}`, http.StatusNotFound, CodeImportNotFound, true},
		{guidHealthy, `{"confirm":false}`, http.StatusBadRequest, CodeConfirmationRequired, true},
		{guidHealthy, `{"confirm":true,"guid":"1"}`, http.StatusBadRequest, "bad_request", true},
		{guidHealthy, `{"confirm":true,"read_only":"yes"}`, http.StatusBadRequest, "bad_request", true},
	} {
		e.audit.Reset()
		rec := e.do(http.MethodPost, "/api/zfs/import/"+tc.guid, tc.body)
		if rec.Code != tc.status || errorCode(t, rec).Error != tc.code {
			t.Errorf("%s %s: %d %s", tc.guid, tc.body, rec.Code, rec.Body)
		}
		if got := strings.Contains(e.audit.String(), "result=refused"); got != tc.audited {
			t.Errorf("%s %s: audited %v: %s", tc.guid, tc.body, got, e.audit)
		}
	}
	for _, c := range e.runner.calls {
		if strings.Contains(c, "import -d") && strings.HasSuffix(c, guidHealthy) {
			t.Errorf("imported: %s", c)
		}
	}
}

func TestImportZpoolErrors(t *testing.T) {
	e := newImportEnv(t)
	e.runner.set(e.zpool, []string{"import", "-d", e.pools, guidHealthy}, nil, &CommandError{
		Command: "zpool import", ExitCode: 1,
		Stderr: "cannot import 'healthy': pool was previously in use from another system.\nLast accessed by otherhost (hostid=11223344) at Tue Nov 24 17:39:36 2026\n"})
	rec := e.do(http.MethodPost, "/api/zfs/import/"+guidHealthy, `{"confirm":true}`)
	b := errorCode(t, rec)
	if rec.Code != http.StatusConflict || b.Error != CodeForceRequired || strings.Contains(b.Message, "otherhost") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if strings.Contains(e.audit.String(), "otherhost") {
		t.Errorf("second line of the message in the audit log: %s", e.audit)
	}
	e.runner.set(e.zpool, []string{"import", "-d", e.pools, guidHealthy}, nil, &CommandError{
		Command: "zpool import", ExitCode: 1, Stderr: "cannot import 'healthy': a pool with that name already exists\n"})
	if rec := e.do(http.MethodPost, "/api/zfs/import/"+guidHealthy, `{"confirm":true}`); errorCode(t, rec).Error != CodePoolNameConflict {
		t.Errorf("%s", rec.Body)
	}
	e.runner.set(e.zpool, []string{"import", "-d", e.pools, guidHealthy}, nil, &CommandError{
		Command: "zpool import", ExitCode: 1, Stderr: "cannot import '18399987758952074305': no such pool available\n"})
	if rec := e.do(http.MethodPost, "/api/zfs/import/"+guidHealthy, `{"confirm":true}`); errorCode(t, rec).Error != CodeImportNotFound {
		t.Errorf("%s", rec.Body)
	}
}

func TestImportLock(t *testing.T) {
	e := newImportEnv(t)
	e.actions.imp.lock.Lock()
	for _, tc := range []struct{ method, target, body string }{
		{http.MethodPost, "/api/zfs/import/scan", ""},
		{http.MethodPost, "/api/zfs/import/" + guidHealthy, `{"confirm":true}`},
	} {
		rec := e.do(tc.method, tc.target, tc.body)
		if rec.Code != http.StatusConflict || errorCode(t, rec).Error != CodeActionInProgress {
			t.Errorf("%s: %d %s", tc.target, rec.Code, rec.Body)
		}
	}
	e.actions.imp.lock.Unlock()
	// The pool lock of the target name applies as well.
	if !e.actions.lock("healthy") {
		t.Fatal("lock")
	}
	rec := e.do(http.MethodPost, "/api/zfs/import/"+guidHealthy, `{"confirm":true}`)
	if rec.Code != http.StatusConflict || errorCode(t, rec).Error != CodeActionInProgress {
		t.Errorf("pool lock: %d %s", rec.Code, rec.Body)
	}
	e.actions.unlock("healthy")
	// Both locks are released after an import.
	e.runner.set(e.zpool, []string{"import", "-d", e.pools, guidHealthy}, nil, nil)
	if rec := e.do(http.MethodPost, "/api/zfs/import/"+guidHealthy, `{"confirm":true}`); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !e.actions.imp.lock.TryLock() || !e.actions.lock("healthy") {
		t.Error("locks not released")
	}
}
