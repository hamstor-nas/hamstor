// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/secrets"
)

// --- Group re-check on session use ---

// me sends GET /api/auth/me through RequireSession with the cookie.
func (e *testEnv) me(c *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	e.svc.RequireSession(http.HandlerFunc(e.svc.HandleMe)).ServeHTTP(rec, req)
	return rec
}

func TestGroupRecheckEndsSessionAfterRemoval(t *testing.T) {
	e := newTestEnv(t)
	c := e.login(creds("alice", goodPassword)).Result().Cookies()[0]

	e.groups.users["alice"] = []string{"1000"} // removed from hamstor-admin

	// The last check is less than 60 s old: still trusted.
	e.clock.Advance(59 * time.Second)
	if rec := e.me(c); rec.Code != http.StatusOK {
		t.Fatalf("within the cache interval: status %d, want 200", rec.Code)
	}

	// After 60 s the membership is checked again.
	e.clock.Advance(time.Second)
	rec := e.me(c)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("after removal: status %d, want 401", rec.Code)
	}
	if cs := rec.Result().Cookies(); len(cs) != 1 || cs[0].MaxAge >= 0 {
		t.Error("cookie not deleted")
	}
	if e.svc.sessions.Len() != 0 {
		t.Error("session not deleted")
	}
	// Adding the user back does not revive the ended session.
	e.groups.users["alice"] = []string{"1000", "1500"}
	if rec := e.me(c); rec.Code != http.StatusUnauthorized {
		t.Errorf("ended session revived: status %d", rec.Code)
	}
}

func TestGroupRecheckDeletedAccount(t *testing.T) {
	e := newTestEnv(t)
	c := e.login(creds("alice", goodPassword)).Result().Cookies()[0]
	delete(e.groups.users, "alice")
	e.clock.Advance(GroupRecheckInterval)
	if rec := e.me(c); rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", rec.Code)
	}
	if out := e.log.String(); out != "" {
		t.Errorf("deleted account should not be logged:\n%s", out)
	}
}

func TestGroupRecheckMissingGroup(t *testing.T) {
	e := newTestEnv(t)
	c := e.login(creds("alice", goodPassword)).Result().Cookies()[0]
	delete(e.groups.groups, "hamstor-admin")
	e.clock.Advance(GroupRecheckInterval)
	if rec := e.me(c); rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", rec.Code)
	}
	if out := e.log.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "admin group does not exist") {
		t.Errorf("expected a WARN about the missing group:\n%s", out)
	}
}

func TestGroupRecheckKeepsMembersAndCaches(t *testing.T) {
	e := newTestEnv(t)
	c := e.login(creds("alice", goodPassword)).Result().Cookies()[0]

	e.clock.Advance(90 * time.Second)
	if rec := e.me(c); rec.Code != http.StatusOK {
		t.Fatalf("member: status %d, want 200", rec.Code)
	}
	sess, _ := e.svc.sessions.Lookup(c.Value)
	if !sess.GroupChecked.Equal(e.clock.Now()) {
		t.Errorf("GroupChecked = %v, want %v", sess.GroupChecked, e.clock.Now())
	}

	// The fresh check is cached: a removal is noticed only 60 s later.
	e.groups.users["alice"] = []string{"1000"}
	e.clock.Advance(30 * time.Second)
	if rec := e.me(c); rec.Code != http.StatusOK {
		t.Errorf("within the cache interval: status %d, want 200", rec.Code)
	}
	e.clock.Advance(30 * time.Second)
	if rec := e.me(c); rec.Code != http.StatusUnauthorized {
		t.Errorf("after the cache interval: status %d, want 401", rec.Code)
	}
}

// --- Limit of concurrent PAM calls ---

// blockingAuthenticator holds every call until release is closed and
// records the highest number of concurrent calls.
type blockingAuthenticator struct {
	release chan struct{}
	entered chan struct{}

	mu       sync.Mutex
	active   int
	maxSeen  int
	accepted string
}

func (b *blockingAuthenticator) Authenticate(_ context.Context, _ string, pw secrets.Secret) error {
	b.mu.Lock()
	b.active++
	if b.active > b.maxSeen {
		b.maxSeen = b.active
	}
	b.mu.Unlock()
	b.entered <- struct{}{}
	<-b.release
	b.mu.Lock()
	b.active--
	b.mu.Unlock()
	if pw.Reveal() == b.accepted {
		return nil
	}
	return ErrDenied
}

func (b *blockingAuthenticator) Available() error { return nil }

func fromIP(ip string) func(*http.Request) {
	return func(r *http.Request) { r.RemoteAddr = ip + ":40000" }
}

func TestPAMConcurrencyLimit(t *testing.T) {
	e := newTestEnv(t)
	block := &blockingAuthenticator{release: make(chan struct{}), entered: make(chan struct{}, 16), accepted: goodPassword}
	e.svc.authn = block
	e.svc.pamWait = 50 * time.Millisecond

	// Fill all slots, each attempt from its own source.
	var wg sync.WaitGroup
	codes := make([]int, MaxConcurrentPAM)
	for i := 0; i < MaxConcurrentPAM; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = e.login(creds("alice", goodPassword), fromIP("192.0.2."+string(rune('1'+i)))).Code
		}(i)
	}
	for i := 0; i < MaxConcurrentPAM; i++ {
		<-block.entered
	}

	// One more attempt waits pamWait, then gets 503.
	start := time.Now()
	rec := e.login(creds("alice", goodPassword), fromIP("198.51.100.1"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	if d := time.Since(start); d < 50*time.Millisecond {
		t.Errorf("returned after %v, want to wait at least 50ms", d)
	}
	if rec.Header().Get("Retry-After") != "5" || !strings.Contains(rec.Body.String(), `"error":"server_busy"`) {
		t.Errorf("headers %v body %s", rec.Header(), rec.Body)
	}

	close(block.release)
	wg.Wait()
	for i, c := range codes {
		if c != http.StatusOK {
			t.Errorf("login %d: status %d", i, c)
		}
	}
	if block.maxSeen != MaxConcurrentPAM {
		t.Errorf("max concurrent PAM calls = %d, want %d", block.maxSeen, MaxConcurrentPAM)
	}
}

func TestPAMSlotWaitSucceeds(t *testing.T) {
	e := newTestEnv(t)
	block := &blockingAuthenticator{release: make(chan struct{}), entered: make(chan struct{}, 16), accepted: goodPassword}
	e.svc.authn = block
	e.svc.pamWait = 2 * time.Second

	for i := 0; i < MaxConcurrentPAM; i++ {
		go e.login(creds("alice", goodPassword), fromIP("192.0.2."+string(rune('1'+i))))
	}
	for i := 0; i < MaxConcurrentPAM; i++ {
		<-block.entered
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		close(block.release) // slots free up while the next attempt waits
	}()
	if rec := e.login(creds("alice", goodPassword), fromIP("198.51.100.1")); rec.Code != http.StatusOK {
		t.Errorf("waiting attempt: status %d, want 200", rec.Code)
	}
}

func TestBusyDoesNotCountAsFailure(t *testing.T) {
	e := newTestEnv(t)
	e.svc.pamWait = time.Millisecond
	// Occupy all slots directly.
	for i := 0; i < MaxConcurrentPAM; i++ {
		e.svc.pamSlots <- struct{}{}
	}
	for i := 0; i < 5; i++ { // more than MaxFailedLogins (3)
		if rec := e.login(creds("alice", wrongPassword)); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("attempt %d: status %d, want 503", i+1, rec.Code)
		}
	}
	for i := 0; i < MaxConcurrentPAM; i++ {
		<-e.svc.pamSlots
	}
	if rec := e.login(creds("alice", goodPassword)); rec.Code != http.StatusOK {
		t.Errorf("busy answers locked the source: status %d", rec.Code)
	}
}

// --- IPv6 lockout per /64 ---

func TestLimiterKey(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.1":                  "192.0.2.1",
		"::ffff:192.0.2.1":           "192.0.2.1",
		"2001:db8:1:2:aaaa:bbbb:c:d": "2001:db8:1:2::/64",
		"2001:db8:1:2::1":            "2001:db8:1:2::/64",
		"2001:db8:1:3::1":            "2001:db8:1:3::/64",
		"fe80::1%eth0":               "fe80::/64",
		"::1":                        "::/64",
		"not-an-ip":                  "not-an-ip",
	} {
		if got := limiterKey(in); got != want {
			t.Errorf("limiterKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIPv6LockoutPer64(t *testing.T) {
	e := newTestEnv(t)
	from := func(addr string) func(*http.Request) {
		return func(r *http.Request) { r.RemoteAddr = "[" + addr + "]:40000" }
	}
	// Three failures from different addresses of the same /64.
	for _, a := range []string{"2001:db8:0:1::1", "2001:db8:0:1::2", "2001:db8:0:1:ffff::3"} {
		e.login(creds("alice", wrongPassword), from(a))
	}
	if rec := e.login(creds("alice", goodPassword), from("2001:db8:0:1::99")); rec.Code != http.StatusTooManyRequests {
		t.Errorf("same /64: status %d, want 429", rec.Code)
	}
	if rec := e.login(creds("alice", goodPassword), from("2001:db8:0:2::1")); rec.Code != http.StatusOK {
		t.Errorf("other /64: status %d, want 200", rec.Code)
	}
	if out := e.log.String(); !strings.Contains(out, "blocked=2001:db8:0:1::/64") {
		t.Errorf("lockout log lacks the /64:\n%s", out)
	}

	// IPv4 stays per address.
	for i := 0; i < 3; i++ {
		e.login(creds("alice", wrongPassword), fromIP("192.0.2.50"))
	}
	if rec := e.login(creds("alice", goodPassword), fromIP("192.0.2.51")); rec.Code != http.StatusOK {
		t.Errorf("neighbouring IPv4 address: status %d, want 200", rec.Code)
	}
}
