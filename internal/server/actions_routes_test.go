// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/hamstor-nas/hamstor/internal/accounts"
	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/auth"
	"github.com/hamstor-nas/hamstor/internal/drives"
	"github.com/hamstor-nas/hamstor/internal/logging"
	"github.com/hamstor-nas/hamstor/internal/samba"
	"github.com/hamstor-nas/hamstor/internal/secrets"
	"github.com/hamstor-nas/hamstor/internal/shares"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// recordingRunner fails every command and records it; the requests in
// these tests must never reach zpool.
type recordingRunner struct {
	mu    sync.Mutex
	calls []string
}

func (r *recordingRunner) Run(_ context.Context, path string, args ...string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, path+" "+strings.Join(args, " "))
	return nil, &zfs.CommandError{Command: path, ExitCode: 1}
}

// twoUsers accepts admin (member of hamstor-admin) and outsider (not a
// member), both with the password correct-horse. Test code only.
type twoUsers struct{}

func (twoUsers) Authenticate(_ context.Context, user string, pw secrets.Secret) error {
	if (user == "admin" || user == "outsider") && pw.Reveal() == "correct-horse" {
		return nil
	}
	return auth.ErrDenied
}

func (twoUsers) Available() error { return nil }

type twoUsersGroups struct{}

func (twoUsersGroups) GroupID(name string) (string, error) {
	if name == "hamstor-admin" {
		return "1500", nil
	}
	return "", auth.ErrGroupNotFound
}

func (twoUsersGroups) UserGroupIDs(user string) ([]string, error) {
	if user == "admin" {
		return []string{"1000", "1500"}, nil
	}
	return []string{"1001"}, nil
}

func newActionsHandler(t *testing.T) (http.Handler, *recordingRunner) {
	t.Helper()
	runner := &recordingRunner{}
	svc := zfs.NewService(runner, discardLog)
	actions := zfs.NewActions(svc, audit.New(logging.Loggers{App: discardLog, Audit: discardLog}), discardLog, []string{"/dev/disk/by-id"})
	a := auth.NewService(auth.Config{
		AdminGroup: "hamstor-admin", SessionTimeout: 30 * time.Minute, MaxFailedLogins: 5, Lockout: 15 * time.Minute,
	}, twoUsers{}, twoUsersGroups{}, discardLog)
	wiper := drives.NewWiper(drives.NewService(runner, time.Minute, nil, discardLog), drives.WiperOptions{
		Pools: svc.Status, Lock: actions.LockDisk, Refresh: func() {},
		Audit: audit.New(logging.Loggers{App: discardLog, Audit: discardLog}), Log: discardLog,
	})
	acc := accounts.NewService(accounts.Options{StateDir: t.TempDir(), AdminGroup: "hamstor-admin", ZFS: func() bool { return false },
		SMBBlocked: func(context.Context) *samba.Blocked { return &samba.Blocked{Code: samba.CodeNotInstalled} },
		Audit:      audit.New(logging.Loggers{App: discardLog, Audit: discardLog}), Log: discardLog})
	sh := shares.NewService(shares.Options{
		Accounts:    func(ctx context.Context) (accounts.List, error) { return accounts.List{}, nil },
		Filesystems: svc.Filesystems, Lock: acc.TryLock, LockPool: actions.LockPool,
		Audit: audit.New(logging.Loggers{App: discardLog, Audit: discardLog}), Log: discardLog,
	})
	spa := fstest.MapFS{"index.html": {Data: []byte(indexHTML)}}
	return New(Options{Version: "test", SPA: spa, Log: discardLog, Auth: a, Modules: []Module{svc, actions, sh, zfs.NewPolicies(actions, t.TempDir()), wiper, acc}}), runner
}

func TestPoolActionsAuth(t *testing.T) {
	h, runner := newActionsHandler(t)
	const action = "/api/pools/tank/actions/scrub-start"
	const body = `{"confirm":true}`

	// Unauthenticated: preview and run.
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		if rec := serve(h, m, action, body, nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without session: %d", m, rec.Code)
		}
	}

	// A user outside the admin group gets no session.
	rec := serve(h, http.MethodPost, "/api/auth/login", `{"username":"outsider","password":"correct-horse"}`, nil)
	if rec.Code != http.StatusUnauthorized || len(rec.Result().Cookies()) != 0 {
		t.Errorf("outsider login: %d, cookies %v", rec.Code, rec.Result().Cookies())
	}

	cookie, csrf := login(t, h)
	withSession := func(token, origin string) func(*http.Request) {
		return func(r *http.Request) {
			r.AddCookie(cookie)
			if token != "" {
				r.Header.Set(auth.CSRFHeader, token)
			}
			if origin != "" {
				r.Header.Set("Origin", origin)
			}
		}
	}
	for _, tc := range []struct {
		name, method, target, token, origin string
		status                              int
		code                                string
	}{
		{"no CSRF token", http.MethodPost, action, "", "", http.StatusForbidden, auth.CodeCSRF},
		{"wrong CSRF token", http.MethodPost, action, "wrong", "", http.StatusForbidden, auth.CodeCSRF},
		{"foreign origin", http.MethodPost, action, csrf, "https://evil.example", http.StatusForbidden, auth.CodeCrossOrigin},
		{"wrong method", http.MethodDelete, action, csrf, "", http.StatusMethodNotAllowed, "method_not_allowed"},
		{"unknown action", http.MethodPost, "/api/pools/tank/actions/destroy", csrf, "", http.StatusNotFound, zfs.CodeUnknownAction},
		{"invalid pool name", http.MethodPost, "/api/pools/-f/actions/scrub-start", csrf, "https://example.com", http.StatusBadRequest, zfs.CodeInvalidPoolName},
	} {
		rec := serve(h, tc.method, tc.target, body, withSession(tc.token, tc.origin))
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), `"error":"`+tc.code+`"`) {
			t.Errorf("%s: %d %s, want %d %s", tc.name, rec.Code, rec.Body, tc.status, tc.code)
		}
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	for _, c := range runner.calls {
		if strings.Contains(c, "scrub") || strings.Contains(c, "clear") {
			t.Errorf("a rejected request ran %q", c)
		}
	}
}

func TestExportImportAuth(t *testing.T) {
	h, runner := newActionsHandler(t)
	const guid = "18399987758952074305"
	endpoints := []struct{ method, target, body string }{
		{http.MethodPost, "/api/pools/tank/actions/export", `{"confirm":true,"confirm_name":"tank"}`},
		{http.MethodGet, "/api/pools/tank/actions/export", ""},
		{http.MethodGet, "/api/pools/tank/vdevs/" + guid + "/candidates", ""},
		{http.MethodGet, "/api/pools/tank/vdevs/" + guid + "/actions/offline", ""},
		{http.MethodPost, "/api/pools/tank/vdevs/" + guid + "/actions/offline", `{"confirm":true}`},
		{http.MethodPost, "/api/pools/tank/vdevs/" + guid + "/actions/online", `{"confirm":true}`},
		{http.MethodPost, "/api/pools/tank/vdevs/" + guid + "/actions/replace", `{"confirm":true,"confirm_name":"tank","new_device":"x"}`},
		{http.MethodPost, "/api/zfs/import/scan", ""},
		{http.MethodGet, "/api/zfs/import/" + guid, ""},
		{http.MethodPost, "/api/zfs/import/" + guid, `{"confirm":true}`},
		{http.MethodGet, "/api/pools/create/candidates", ""},
		{http.MethodPost, "/api/pools", `{"name":"data","layout":"stripe","devices":["x"],"confirm":true,"confirm_name":"data"}`},
		{http.MethodPost, "/api/pools", `{"name":"data","layout":"stripe","devices":["x"],"dry_run":true}`},
		{http.MethodPost, "/api/drives/0123456789abcdef/wipe", `{"confirm":true,"confirm_name":"sdb"}`},
		{http.MethodPost, "/api/drives/0123456789abcdef/wipe", `{"dry_run":true}`},
		{http.MethodGet, "/api/datasets", ""},
		{http.MethodGet, "/api/datasets/tank/docs", ""},
		{http.MethodPost, "/api/datasets/create", `{"parent":"tank","name":"new","confirm":true}`},
		{http.MethodPost, "/api/datasets/create", `{"parent":"tank","name":"new","dry_run":true}`},
		{http.MethodPost, "/api/datasets/set", `{"dataset":"tank/docs","properties":{"atime":"off"},"confirm":true}`},
		{http.MethodPost, "/api/datasets/destroy", `{"dataset":"tank/docs","confirm":true,"confirm_name":"tank/docs"}`},
		{http.MethodGet, "/api/snapshots", ""},
		{http.MethodGet, "/api/snapshots?dataset=tank/docs", ""},
		{http.MethodPost, "/api/snapshots/create", `{"dataset":"tank/docs","name":"x","confirm":true}`},
		{http.MethodPost, "/api/snapshots/create", `{"dataset":"tank/docs","dry_run":true}`},
		{http.MethodPost, "/api/snapshots/destroy", `{"snapshot":"tank/docs@x","confirm":true,"confirm_name":"tank/docs@x"}`},
		{http.MethodPost, "/api/snapshots/rollback", `{"snapshot":"tank/docs@x","confirm":true,"confirm_name":"tank/docs@x"}`},
		{http.MethodPost, "/api/snapshots/rollback", `{"snapshot":"tank/docs@x","dry_run":true}`},
		{http.MethodGet, "/api/snapshot-policies", ""},
		{http.MethodGet, "/api/snapshot-policies/tank/docs", ""},
		{http.MethodPut, "/api/snapshot-policies/tank/docs", `{"enabled":true,"keep":{"hourly":1,"daily":0,"weekly":0,"monthly":0}}`},
		{http.MethodPut, "/api/snapshot-policies/tank/docs", `{"enabled":true,"keep":{"hourly":1,"daily":0,"weekly":0,"monthly":0},"dry_run":true}`},
		{http.MethodDelete, "/api/snapshot-policies/tank/docs", ""},
		{http.MethodPost, "/api/snapshots/adopt", `{"dataset":"tank/docs","dry_run":true}`},
		{http.MethodPost, "/api/snapshots/adopt", `{"dataset":"tank/docs","snapshots":["tank/docs@x"],"confirm":true}`},
		{http.MethodPost, "/api/snapshots/destroy-unmanaged", `{"dataset":"tank/docs","dry_run":true}`},
		{http.MethodPost, "/api/snapshots/destroy-unmanaged", `{"dataset":"tank/docs","snapshots":["tank/docs@x"],"confirm":true,"confirm_name":"tank/docs"}`},
		{http.MethodGet, "/api/accounts", ""},
		{http.MethodPost, "/api/accounts/users/create", `{"name":"Invalid","confirm":true}`},
		{http.MethodPost, "/api/accounts/users/update", `{"name":"Invalid","display_name":"x","confirm":true}`},
		{http.MethodPost, "/api/accounts/users/delete", `{"name":"Invalid","confirm":true,"confirm_name":"Invalid"}`},
		{http.MethodPost, "/api/accounts/users/adopt", `{"name":"Invalid","confirm":true}`},
		{http.MethodPost, "/api/accounts/users/smb-password", `{"name":"Invalid","password":"not-a-real-password","confirm":true}`},
		{http.MethodPost, "/api/accounts/users/smb-disable", `{"name":"Invalid","confirm":true}`},
		{http.MethodPost, "/api/accounts/users/smb-enable", `{"name":"Invalid","confirm":true}`},
		{http.MethodGet, "/api/shares", ""},
		{http.MethodPost, "/api/shares/setup", `{"name":"x"}`},
		{http.MethodPost, "/api/shares/create", `{"name":"Invalid","confirm":true}`},
		{http.MethodPost, "/api/shares/update", `{"name":"Invalid","confirm":true}`},
		{http.MethodPost, "/api/shares/delete", `{"name":"Invalid","confirm":true,"confirm_name":"Invalid"}`},
		{http.MethodGet, "/api/shares/nfs", ""},
		{http.MethodPost, "/api/shares/nfs/setup", `{"dataset":"x"}`},
		{http.MethodPost, "/api/shares/nfs/create", `{"dataset":"-x","confirm":true}`},
		{http.MethodPost, "/api/shares/nfs/update", `{"dataset":"-x","confirm":true}`},
		{http.MethodPost, "/api/shares/nfs/delete", `{"dataset":"-x","confirm":true,"confirm_name":"-x"}`},
		{http.MethodPost, "/api/accounts/groups/create", `{"name":"Invalid","dry_run":true}`},
		{http.MethodPost, "/api/accounts/groups/members", `{"name":"Invalid","add":["x"],"confirm":true}`},
		{http.MethodPost, "/api/accounts/groups/delete", `{"name":"Invalid","confirm":true,"confirm_name":"Invalid"}`},
		{http.MethodPost, "/api/accounts/groups/adopt", `{"name":"Invalid","confirm":true}`},
	}
	for _, ep := range endpoints {
		if rec := serve(h, ep.method, ep.target, ep.body, nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without session: %d", ep.method, ep.target, rec.Code)
		}
	}
	cookie, csrf := login(t, h)
	with := func(token, origin string) func(*http.Request) {
		return func(r *http.Request) {
			r.AddCookie(cookie)
			if token != "" {
				r.Header.Set(auth.CSRFHeader, token)
			}
			if origin != "" {
				r.Header.Set("Origin", origin)
			}
		}
	}
	for _, ep := range endpoints {
		if ep.method == http.MethodGet {
			continue
		}
		for _, tc := range []struct {
			name, token, origin, code string
		}{
			{"no CSRF token", "", "", auth.CodeCSRF},
			{"wrong CSRF token", "wrong", "", auth.CodeCSRF},
			{"foreign origin", csrf, "https://evil.example", auth.CodeCrossOrigin},
		} {
			rec := serve(h, ep.method, ep.target, ep.body, with(tc.token, tc.origin))
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), tc.code) {
				t.Errorf("%s %s: %d %s", tc.name, ep.target, rec.Code, rec.Body)
			}
		}
	}
	for _, tc := range []struct {
		method, target, body string
		status               int
		code                 string
	}{
		{http.MethodPost, "/api/zfs/import/0" + guid, `{"confirm":true}`, http.StatusBadRequest, zfs.CodeInvalidGUID},
		{http.MethodPost, "/api/zfs/import/tank", `{"confirm":true}`, http.StatusBadRequest, zfs.CodeInvalidGUID},
		{http.MethodDelete, "/api/zfs/import/" + guid, "", http.StatusMethodNotAllowed, "method_not_allowed"},
		{http.MethodGet, "/api/zfs/import/scan", "", http.StatusMethodNotAllowed, "method_not_allowed"},
		{http.MethodPost, "/api/pools/tank/vdevs/sda/actions/offline", `{"confirm":true}`, http.StatusBadRequest, zfs.CodeInvalidGUID},
		{http.MethodPost, "/api/pools/tank/vdevs/" + guid + "/actions/detach", `{"confirm":true}`, http.StatusNotFound, zfs.CodeUnknownAction},
		{http.MethodDelete, "/api/pools/tank/vdevs/" + guid + "/actions/offline", "", http.StatusMethodNotAllowed, "method_not_allowed"},
		{http.MethodPost, "/api/pools/tank/vdevs/" + guid + "/candidates", `{}`, http.StatusMethodNotAllowed, "method_not_allowed"},
		{http.MethodPost, "/api/pools/create/candidates", `{}`, http.StatusMethodNotAllowed, "method_not_allowed"},
		{http.MethodPost, "/api/drives/sdb/wipe", `{"dry_run":true}`, http.StatusBadRequest, drives.CodeInvalidID},
		{http.MethodPost, "/api/datasets/rename", `{"dataset":"tank/docs"}`, http.StatusNotFound, zfs.CodeUnknownAction},
		{http.MethodDelete, "/api/datasets/tank/docs", "", http.StatusNotFound, "not_found"},
		{http.MethodPost, "/api/datasets/destroy", `{"dataset":"-r","confirm":true,"confirm_name":"-r"}`, http.StatusBadRequest, zfs.CodeInvalidDatasetName},
		{http.MethodPost, "/api/snapshots/clone", `{"snapshot":"tank/docs@x"}`, http.StatusNotFound, zfs.CodeUnknownAction},
		{http.MethodDelete, "/api/snapshots", "", http.StatusNotFound, "not_found"},
		{http.MethodGet, "/api/snapshots/rollback", "", http.StatusNotFound, "not_found"},
		{http.MethodPost, "/api/snapshots/destroy", `{"snapshot":"-r","confirm":true,"confirm_name":"-r"}`, http.StatusBadRequest, zfs.CodeInvalidSnapshotName},
		{http.MethodPost, "/api/pools", `{"name":"-f","layout":"stripe","devices":["x"]}`, http.StatusBadRequest, zfs.CodeInvalidPoolName},
		{http.MethodPost, "/api/pools/-f/actions/export", `{"confirm":true,"confirm_name":"-f"}`, http.StatusBadRequest, zfs.CodeInvalidPoolName},
	} {
		rec := serve(h, tc.method, tc.target, tc.body, with(csrf, ""))
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), `"error":"`+tc.code+`"`) {
			t.Errorf("%s %s: %d %s, want %d %s", tc.method, tc.target, rec.Code, rec.Body, tc.status, tc.code)
		}
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	for _, c := range runner.calls {
		if strings.Contains(c, " create ") || strings.Contains(c, " export") || strings.Contains(c, " import") ||
			strings.Contains(c, " offline ") || strings.Contains(c, " online ") || strings.Contains(c, " replace ") ||
			strings.Contains(c, " set ") || strings.Contains(c, " destroy ") ||
			strings.Contains(c, " snapshot ") && !strings.Contains(c, " list ") || strings.Contains(c, " rollback ") {
			t.Errorf("a rejected request ran %q", c)
		}
	}
}
