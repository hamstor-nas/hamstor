// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hamstor-nas/hamstor/internal/auth"
	"github.com/hamstor-nas/hamstor/internal/sysinfo"
)

// GET /api/system needs a login, changes nothing and returns only the known
// fields.
func TestSystemRoute(t *testing.T) {
	h := New(Options{Version: "test", SPA: fstest.MapFS{"index.html": {Data: []byte(indexHTML)}}, Log: discardLog,
		Auth: newTestAuth(), Modules: []Module{sysinfo.NewService("test", discardLog)}})
	const path = "/api/system"
	if rec := serve(h, "GET", path, "", nil); rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "version") {
		t.Errorf("without session: %d %s", rec.Code, rec.Body)
	}
	cookie, csrf := login(t, h)
	withSession := func(r *http.Request) {
		r.AddCookie(cookie)
		r.Header.Set(auth.CSRFHeader, csrf)
	}
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		if rec := serve(h, m, path, "{}", withSession); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", m, rec.Code)
		}
	}
	rec := serve(h, "GET", path, "", withSession)
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("%d %v", rec.Code, err)
	}
	want := []string{"cpus", "ecc", "hostname", "load", "memory", "uptime_seconds", "version"}
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, want) {
		t.Errorf("fields %v, want %v", keys, want)
	}
}
