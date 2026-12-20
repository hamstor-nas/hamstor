// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func serveAPI(s *Service, method, target string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	s.Routes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func TestAPIList(t *testing.T) {
	s, _, _ := testService(t, "raidz")
	rec := serveAPI(s, http.MethodGet, "/api/pools")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var st Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Available || len(st.Pools) != 1 || st.Pools[0].Name != "vault" || st.Pools[0].VdevGroups != nil {
		t.Errorf("list %+v", st)
	}
	if strings.Contains(rec.Body.String(), "vdev_groups") {
		t.Error("list contains the vdev tree")
	}
}

func TestAPIDetail(t *testing.T) {
	s, _, _ := testService(t, "raidz")
	rec := serveAPI(s, http.MethodGet, "/api/pools/vault")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var p Pool
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Name != "vault" || len(p.VdevGroups) != 4 {
		t.Errorf("detail %+v", p)
	}
}

func TestAPIDetailErrors(t *testing.T) {
	s, r, _ := testService(t, "real/healthy")
	for _, tc := range []struct {
		target string
		code   int
		error  string
	}{
		{"/api/pools/nosuchpool", http.StatusNotFound, CodePoolNotFound},
		{"/api/pools/tank%2Fdata", http.StatusBadRequest, CodeInvalidPoolName},
		{"/api/pools/mirror", http.StatusBadRequest, CodeInvalidPoolName},
		{"/api/pools/" + strings.Repeat("a", 300), http.StatusBadRequest, CodeInvalidPoolName},
		{"/api/pools/%3Cscript%3E", http.StatusBadRequest, CodeInvalidPoolName},
	} {
		rec := serveAPI(s, http.MethodGet, tc.target)
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), `"error":"`+tc.error+`"`) {
			t.Errorf("%s: status %d body %s", tc.target, rec.Code, rec.Body)
		}
	}
	// Invalid names never reach a command.
	before := r.callCount()
	serveAPI(s, http.MethodGet, "/api/pools/bad%25name")
	if r.callCount() != before {
		t.Error("an invalid name caused a command")
	}
	if rec := serveAPI(s, http.MethodPost, "/api/pools/tank"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: status %d, want 405", rec.Code)
	}
	if rec := serveAPI(s, http.MethodGet, "/api/pools/my%20pool"); rec.Code != http.StatusNotFound {
		t.Errorf("name with space: status %d, want 404", rec.Code)
	}
}

func TestAPIUnavailable(t *testing.T) {
	s, _, _ := testService(t, "real/healthy")
	if err := os.Remove(s.moduleDir); err != nil {
		t.Fatal(err)
	}
	rec := serveAPI(s, http.MethodGet, "/api/pools")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"available":false`) ||
		!strings.Contains(rec.Body.String(), `"reason":"module_not_loaded"`) || !strings.Contains(rec.Body.String(), `"pools":[]`) {
		t.Errorf("list: status %d body %s", rec.Code, rec.Body)
	}
	rec = serveAPI(s, http.MethodGet, "/api/pools/tank")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"error":"zfs_unavailable"`) ||
		!strings.Contains(rec.Body.String(), `"reason":"module_not_loaded"`) {
		t.Errorf("detail: status %d body %s", rec.Code, rec.Body)
	}
}

func TestAPICommandFailed(t *testing.T) {
	s, r, _ := testService(t, "real/healthy")
	r.set(s.zpoolPath, listArgs, nil, &CommandError{Command: "zpool list", ExitCode: 1, Err: errors.New("exit status 1")})
	rec := serveAPI(s, http.MethodGet, "/api/pools")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"error":"command_failed"`) {
		t.Errorf("list: status %d body %s", rec.Code, rec.Body)
	}
	rec = serveAPI(s, http.MethodGet, "/api/pools/tank")
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `"error":"zfs_command_failed"`) {
		t.Errorf("detail: status %d body %s", rec.Code, rec.Body)
	}
}

func TestAPIRootPoolStatus(t *testing.T) {
	s, r, _ := testService(t, "real/healthy")
	r.set(FindmntPath, findmntArgs, nil, &CommandError{Command: "findmnt", ExitCode: -1, Err: os.ErrPermission})
	for _, target := range []string{"/api/pools", "/api/pools/tank"} {
		rec := serveAPI(s, http.MethodGet, target)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"root_pool_status":"unknown"`) {
			t.Errorf("%s: %d %s", target, rec.Code, rec.Body)
		}
	}
	r.set(FindmntPath, findmntArgs, []byte(`{"filesystems":[]}`), nil)
	if rec := serveAPI(s, http.MethodGet, "/api/pools/tank"); !strings.Contains(rec.Body.String(), `"root_pool_status":"detected"`) {
		t.Errorf("detected: %s", rec.Body)
	}
	if rec := serveAPI(s, http.MethodGet, "/api/pools"); strings.Count(rec.Body.String(), "root_pool_status") != 1 {
		t.Errorf("list should carry root_pool_status once, at the top: %s", rec.Body)
	}
}
