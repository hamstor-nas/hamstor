// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSmartctlMissing(t *testing.T) {
	e := handmade(t)
	if err := os.Remove(e.svc.smartctlPath); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		st := e.svc.Status(context.Background())
		if st.Available || st.Reason != ReasonSmartctlMissing || st.Drives == nil || len(st.Drives) != 0 {
			t.Fatalf("status %+v", st)
		}
	}
	if len(e.r.calls) != 0 {
		t.Errorf("ran %v without smartctl", e.r.calls)
	}
	if n := strings.Count(e.log.String(), "level=WARN"); n != 1 || !strings.Contains(e.log.String(), "smartmontools") {
		t.Errorf("want one WARN:\n%s", e.log)
	}
}

func TestStateChangeLogging(t *testing.T) {
	e := handmade(t)
	for i := 0; i < 3; i++ {
		*e.clock = e.clock.Add(2 * time.Minute) // past the cache each time
		e.svc.Status(context.Background())
	}
	log := e.log.String()
	if n := strings.Count(log, "drive has no S.M.A.R.T. support"); n != 1 || !strings.Contains(log, "device=vda") {
		t.Errorf("want one WARN for vda:\n%s", log)
	}
	// Serial numbers never appear in the log.
	if strings.Contains(log, "FAKE-") {
		t.Errorf("serial number in log:\n%s", log)
	}
}

func TestCache(t *testing.T) {
	e := handmade(t)
	e.svc.Status(context.Background())
	first := e.r.count(" -a ")
	if first != 6 {
		t.Fatalf("%d smartctl -a calls, want 6", first)
	}
	// Within the cache time: no smartctl call (lsblk runs, it is cheap).
	*e.clock = e.clock.Add(30 * time.Second)
	e.svc.Status(context.Background())
	e.svc.Drive(context.Background(), "sdb")
	if e.r.count(" -a ") != first || e.r.count(" --scan ") != 1 {
		t.Errorf("cache not used: %v", e.r.calls)
	}
	// After the cache time: queried again.
	*e.clock = e.clock.Add(31 * time.Second)
	e.svc.Status(context.Background())
	if e.r.count(" -a ") != 2*first || e.r.count(" --scan ") != 2 {
		t.Errorf("not refreshed: %d", e.r.count(" -a "))
	}
}

func TestConcurrencyLimitAndSharedRefresh(t *testing.T) {
	e := handmade(t)
	e.r.block = make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ { // five page loads at once
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.svc.Status(context.Background())
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(e.r.block)
	wg.Wait()
	// At most MaxConcurrentSmartctl smartctl processes (lsblk calls are
	// counted too, so look at the -a calls only via the total below).
	if got := e.r.count(" -a "); got != 6 {
		t.Errorf("%d smartctl -a calls for 5 concurrent loads, want 6 (one per drive)", got)
	}
	if e.r.maxSeen > MaxConcurrentSmartctl+5 { // + up to 5 concurrent lsblk/scan calls
		t.Errorf("max concurrent commands %d", e.r.maxSeen)
	}
}

func TestSmartctlConcurrency(t *testing.T) {
	e := handmade(t)
	e.r.block = make(chan struct{})
	done := make(chan struct{})
	go func() {
		e.svc.Status(context.Background())
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	e.r.mu.Lock()
	active := e.r.active
	e.r.mu.Unlock()
	if active != MaxConcurrentSmartctl {
		t.Errorf("%d smartctl processes running at once, want %d", active, MaxConcurrentSmartctl)
	}
	close(e.r.block)
	<-done
}

func TestAPI(t *testing.T) {
	e := handmade(t)
	mux := http.NewServeMux()
	e.svc.Routes(mux)
	get := func(target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec
	}
	if rec := get("/api/drives"); rec.Code != 200 || strings.Contains(rec.Body.String(), `"detail"`) ||
		!strings.Contains(rec.Body.String(), `"serial":"FAKE-0001"`) {
		t.Errorf("list: %d %s", rec.Code, rec.Body)
	}
	if rec := get("/api/drives/sdb"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"detail"`) {
		t.Errorf("detail: %d", rec.Code)
	}
	before := len(e.r.calls)
	for target, code := range map[string]int{
		"/api/drives/sdz":                        404,
		"/api/drives/loop0":                      400,
		"/api/drives/..%2Fetc%2Fpasswd":          400,
		"/api/drives/sda%3B%20reboot":            400,
		"/api/drives/-a":                         400,
		"/api/drives/" + strings.Repeat("a", 40): 400,
	} {
		if rec := get(target); rec.Code != code {
			t.Errorf("%s: %d, want %d", target, rec.Code, code)
		}
	}
	// Client input never reaches a command: no command line contains it.
	for _, c := range e.r.calls[before:] {
		for _, bad := range []string{"sdz", "passwd", "reboot", " -a -a"} {
			if strings.Contains(c, bad) {
				t.Errorf("client input in command %q", c)
			}
		}
	}
	if err := os.Remove(e.svc.smartctlPath); err != nil {
		t.Fatal(err)
	}
	if rec := get("/api/drives"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"reason":"smartctl_not_found"`) {
		t.Errorf("list without smartctl: %s", rec.Body)
	}
	if rec := get("/api/drives/sdb"); rec.Code != 503 || !strings.Contains(rec.Body.String(), `"error":"smart_unavailable"`) {
		t.Errorf("detail without smartctl: %d %s", rec.Code, rec.Body)
	}
}

func TestListFailed(t *testing.T) {
	e := newEnv(t) // no lsblk answer configured
	st := e.svc.Status(context.Background())
	if !st.Available || st.Error != ErrorListFailed || len(st.Drives) != 0 {
		t.Errorf("status %+v", st)
	}
}

func TestValidID(t *testing.T) {
	for id, want := range map[string]bool{
		"sda": true, "nvme0n1": true, "vdb": true, "xvda": true,
		"": false, "loop0": false, "zram0": false, "sr0": false, "md0": false, "SDA": false,
		"sda1/../x": false, "-d": false, "sda ": false,
	} {
		if ValidID(id) != want {
			t.Errorf("ValidID(%q) != %v", id, want)
		}
	}
}

// The notification checks get fresh data although the cache time is longer.
func TestStatusMaxAge(t *testing.T) {
	e := handmade(t)
	e.svc.Status(context.Background())
	n := e.r.count(" -a ")
	*e.clock = e.clock.Add(25 * time.Second)
	e.svc.StatusMaxAge(context.Background(), 30*time.Second)
	if got := e.r.count(" -a "); got != n {
		t.Errorf("%d calls, want %d: data was young enough", got, n)
	}
	e.svc.StatusMaxAge(context.Background(), 20*time.Second)
	fresh := e.r.count(" -a ")
	if fresh <= n {
		t.Error("old data was not read again")
	}
	e.svc.Status(context.Background())
	if got := e.r.count(" -a "); got != fresh {
		t.Error("the live view does not reuse the fresh data")
	}
}
