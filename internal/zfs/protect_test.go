// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// Real: every target on ext4 (/ and /var are separate partitions on the
// Claude development VM; /etc/hamstor is on /, /var/lib/hamstor on /var).
var realTargets = map[string]string{
	"/":                "real/findmnt-target-root.json",
	"/boot":            "real/findmnt-target-root.json",
	"/usr":             "real/findmnt-target-root.json",
	"/var":             "real/findmnt-target-var.json",
	"/etc/hamstor":     "real/findmnt-target-etc-hamstor.json",
	"/var/lib/hamstor": "real/findmnt-target-var-lib-hamstor.json",
}

// setTargets answers findmnt --target from fixture files; targets missing
// from files keep the real ext4 answers.
func setTargets(t *testing.T, r *fakeRunner, files map[string]string) {
	t.Helper()
	for _, target := range ProtectedTargets {
		file := realTargets[target]
		if f, ok := files[target]; ok {
			file = f
		}
		r.set(FindmntPath, protectArgs(target), fixture(t, file), nil)
	}
}

func TestProtection(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  map[string][]string
	}{
		{"real: everything on ext4", nil, map[string][]string{}},
		{"hand-made: ZFS root", map[string]string{
			"/": "findmnt-zfs-root.json", "/usr": "findmnt-zfs-root.json", "/boot": "findmnt-zfs-root.json",
			"/var": "findmnt-zfs-var.json", "/etc/hamstor": "findmnt-zfs-root.json", "/var/lib/hamstor": "findmnt-zfs-var.json",
		}, map[string][]string{"rpool": {"/", "/boot", "/etc/hamstor", "/usr", "/var", "/var/lib/hamstor"}}},
		{"hand-made: separate boot pool", map[string]string{
			"/": "findmnt-zfs-root.json", "/usr": "findmnt-zfs-root.json", "/boot": "findmnt-zfs-boot.json",
			"/var": "findmnt-zfs-root.json", "/etc/hamstor": "findmnt-zfs-root.json", "/var/lib/hamstor": "findmnt-zfs-root.json",
		}, map[string][]string{"rpool": {"/", "/etc/hamstor", "/usr", "/var", "/var/lib/hamstor"}, "bpool": {"/boot"}}},
		{"hand-made: /var/lib/hamstor on a data pool, root on ext4", map[string]string{
			"/var/lib/hamstor": "findmnt-zfs-state.json",
		}, map[string][]string{"tank": {"/var/lib/hamstor"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, r, _ := testService(t, "real/healthy")
			setTargets(t, r, tc.files)
			prot, err := svc.Protection(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(prot.Pools, tc.want) {
				t.Errorf("protected %v, want %v", prot.Pools, tc.want)
			}
		})
	}
}

func TestProtectionFailSafe(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  string
		err  error
	}{
		{"findmnt fails", "", &CommandError{Command: "findmnt", ExitCode: 1, Stderr: "findmnt: can't read /proc/self/mountinfo"}},
		{"no output", "", nil},
		{"garbage", "<html>oops</html>", nil},
		{"truncated JSON", `{"filesystems": [{"target": "/"`, nil},
		{"no filesystems key", `{"mounts": []}`, nil},
		{"empty list", `{"filesystems": []}`, nil},
		{"entry without type", `{"filesystems": [{"target": "/var", "source": "/dev/sda5"}]}`, nil},
		{"zfs source without a valid pool", `{"filesystems": [{"target": "/var", "source": "mirror/var", "fstype": "zfs"}]}`, nil},
		{"zfs source empty", `{"filesystems": [{"target": "/var", "source": "", "fstype": "zfs"}]}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, r, _ := testService(t, "real/healthy")
			setTargets(t, r, nil)
			r.set(FindmntPath, protectArgs("/var"), []byte(tc.out), tc.err)
			if _, err := svc.Protection(context.Background()); !errors.Is(err, errProtectionUnknown) {
				t.Fatalf("err = %v, want protection unknown", err)
			}
		})
	}
}

func TestProtectionStackedMounts(t *testing.T) {
	pools, err := parseTargetDatasets([]byte(`{"filesystems": [
		{"target": "/var", "source": "/dev/sda5", "fstype": "ext4"},
		{"target": "/var", "source": "tank/var", "fstype": "zfs"}]}`))
	if err != nil || len(pools) != 1 || pools[0] != "tank/var" {
		t.Fatalf("pools %v, err %v", pools, err)
	}
}

// guardedEnv: actions on the real healthy pools (tank, scratch) with the
// given findmnt answers.
func guardedEnv(t *testing.T, files map[string]string) *actionEnv {
	t.Helper()
	e := newActionEnv(t, "real/healthy")
	setTargets(t, e.runner, files)
	e.runner.set(e.zpool, []string{"export", "tank"}, nil, nil)
	e.runner.set(e.zpool, []string{"export", "scratch"}, nil, nil)
	return e
}

const exportTank = `{"confirm":true,"confirm_name":"tank"}`

func TestExportSuccess(t *testing.T) {
	e := guardedEnv(t, nil)
	rec := e.do(http.MethodGet, "/api/pools/tank/actions/export", "")
	for _, w := range []string{`"confirm":"typed"`, `"allowed":true`, `zpool export tank"`} {
		if !strings.Contains(rec.Body.String(), w) {
			t.Errorf("preview lacks %s: %s", w, rec.Body)
		}
	}
	rec = e.do(http.MethodPost, "/api/pools/tank/actions/export", exportTank)
	if rec.Code != http.StatusOK || !e.ran("export", "tank") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(e.audit.String(), "action=zfs.pool.export target=tank result=success") {
		t.Errorf("audit %s", e.audit)
	}
}

func TestExportTypedConfirmation(t *testing.T) {
	e := guardedEnv(t, nil)
	for _, tc := range []struct{ body, code string }{
		{`{"confirm":true}`, CodeConfirmationRequired},
		{`{"confirm":true,"confirm_name":""}`, CodeConfirmationRequired},
		{`{"confirm":true,"confirm_name":"Tank"}`, CodeConfirmationMismatch},
		{`{"confirm":true,"confirm_name":"tank "}`, CodeConfirmationMismatch},
		{`{"confirm":true,"confirm_name":"scratch"}`, CodeConfirmationMismatch},
		{`{"confirm":false,"confirm_name":"tank"}`, CodeConfirmationRequired},
	} {
		rec := e.do(http.MethodPost, "/api/pools/tank/actions/export", tc.body)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec).Error != tc.code {
			t.Errorf("%s: %d %s", tc.body, rec.Code, rec.Body)
		}
	}
	if e.ran("export", "tank") {
		t.Fatal("exported without a matching name")
	}
	if n := strings.Count(e.audit.String(), "result=refused"); n != 6 {
		t.Errorf("%d refused audit entries, want 6: %s", n, e.audit)
	}
}

func TestExportProtectedPool(t *testing.T) {
	e := guardedEnv(t, map[string]string{"/var/lib/hamstor": "findmnt-zfs-state.json"})
	rec := e.do(http.MethodPost, "/api/pools/tank/actions/export", exportTank)
	b := errorCode(t, rec)
	if rec.Code != http.StatusConflict || b.Error != CodeProtected || b.Message != "holds /var/lib/hamstor" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if e.ran("export", "tank") {
		t.Fatal("exported a protected pool")
	}
	if !strings.Contains(e.audit.String(), `action=zfs.pool.export target=tank result=refused reason="protected: holds /var/lib/hamstor"`) {
		t.Errorf("audit %s", e.audit)
	}
	if e.app.Len() != 0 {
		t.Errorf("app log for a refusal: %s", e.app)
	}
	rec = e.do(http.MethodGet, "/api/pools/tank/actions/export", "")
	if !strings.Contains(rec.Body.String(), `"allowed":false,"reason":"protected","message":"holds /var/lib/hamstor"`) {
		t.Errorf("preview %s", rec.Body)
	}
	// Other pools stay exportable.
	rec = e.do(http.MethodPost, "/api/pools/scratch/actions/export", `{"confirm":true,"confirm_name":"scratch"}`)
	if rec.Code != http.StatusOK || !e.ran("export", "scratch") {
		t.Fatalf("scratch: %d %s", rec.Code, rec.Body)
	}
}

func TestExportRefusedForAllWhenProtectionUnknown(t *testing.T) {
	e := guardedEnv(t, nil)
	e.runner.set(FindmntPath, protectArgs("/boot"), []byte("garbage"), nil)
	for _, name := range []string{"tank", "scratch"} {
		rec := e.do(http.MethodPost, "/api/pools/"+name+"/actions/export", `{"confirm":true,"confirm_name":"`+name+`"}`)
		if rec.Code != http.StatusConflict || errorCode(t, rec).Error != CodeProtectionUnknown {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		if e.ran("export", name) {
			t.Errorf("exported %s while the protected set is unknown", name)
		}
	}
	if !strings.Contains(e.audit.String(), "result=refused reason=\"protection_unknown") {
		t.Errorf("audit %s", e.audit)
	}
	if n := strings.Count(e.app.String(), "protected pools unknown"); n != 2 {
		t.Errorf("%d app warnings, want 2: %s", n, e.app)
	}
	e.do(http.MethodGet, "/api/pools/tank/actions/export", "")
	if n := strings.Count(e.app.String(), "protected pools unknown"); n != 2 {
		t.Errorf("the preview logged: %s", e.app)
	}
	// Scrub and clear are not guarded.
	e.runner.set(e.zpool, []string{"scrub", "tank"}, nil, nil)
	if rec := e.do(http.MethodPost, "/api/pools/tank/actions/scrub-start", `{"confirm":true}`); rec.Code != http.StatusOK {
		t.Errorf("scrub: %d %s", rec.Code, rec.Body)
	}
}

func TestExportReadOnlyPool(t *testing.T) {
	e := guardedEnv(t, nil)
	e.runner.set(e.zpool, listArgs, readOnlyList(t), nil)
	rec := e.do(http.MethodPost, "/api/pools/tank/actions/export", exportTank)
	if rec.Code != http.StatusOK || !e.ran("export", "tank") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestExportBusy(t *testing.T) {
	e := guardedEnv(t, nil)
	e.runner.set(e.zpool, []string{"export", "tank"}, nil, &CommandError{
		Command: "zpool export tank", ExitCode: 1, Stderr: "cannot unmount '/tank': pool or dataset is busy\n"})
	rec := e.do(http.MethodPost, "/api/pools/tank/actions/export", exportTank)
	b := errorCode(t, rec)
	if rec.Code != http.StatusConflict || b.Error != CodePoolBusy || b.Message != "cannot unmount '/tank': pool or dataset is busy" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(e.audit.String(), "result=refused reason=\"pool_busy: cannot unmount") || e.app.Len() != 0 {
		t.Errorf("audit %s app %s", e.audit, e.app)
	}
}

func TestScrubResumeAudit(t *testing.T) {
	e := newActionEnv(t, "real/scrub-paused")
	e.runner.set(e.zpool, []string{"scrub", "pz"}, nil, nil)
	rec := e.do(http.MethodPost, "/api/pools/pz/actions/scrub-start", `{"confirm":true}`)
	if rec.Code != http.StatusOK || !e.ran("scrub", "pz") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(e.audit.String(), "action=zfs.scrub.resume target=pz result=success") {
		t.Errorf("audit %s", e.audit)
	}
	// Refused before the state is read: the default name.
	e.audit.Reset()
	e.do(http.MethodPost, "/api/pools/pz/actions/scrub-start", `{}`)
	if !strings.Contains(e.audit.String(), "action=zfs.scrub.start") {
		t.Errorf("audit %s", e.audit)
	}
}

func TestExportUnknownPool(t *testing.T) {
	e := guardedEnv(t, nil)
	rec := e.do(http.MethodPost, "/api/pools/nosuch/actions/export", `{"confirm":true,"confirm_name":"nosuch"}`)
	if rec.Code != http.StatusNotFound || errorCode(t, rec).Error != CodePoolNotFound {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(e.audit.String(), "action=zfs.pool.export target=nosuch result=refused reason=pool_not_found") {
		t.Errorf("audit %s", e.audit)
	}
}

func TestProtectionMissingPath(t *testing.T) {
	e := guardedEnv(t, nil)
	e.svc.statPath = func(p string) error {
		if p == "/etc/hamstor" {
			return &fs.PathError{Op: "lstat", Path: p, Err: fs.ErrNotExist}
		}
		return nil
	}
	rec := e.do(http.MethodPost, "/api/pools/tank/actions/export", exportTank)
	b := errorCode(t, rec)
	if rec.Code != http.StatusConflict || b.Error != CodeProtectionUnknown ||
		b.Message != "cannot determine the protected pools: /etc/hamstor does not exist" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if e.ran("export", "tank") {
		t.Fatal("exported")
	}
}
