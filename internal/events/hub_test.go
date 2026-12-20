// SPDX-License-Identifier: AGPL-3.0-only

package events

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// counter is a source whose value the test controls; it counts polls.
type counter struct {
	mu    sync.Mutex
	value int
	polls int
}

func (c *counter) poll(context.Context) any {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.polls++
	return map[string]int{"value": c.value}
}

func (c *counter) set(v int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.value = v
}

func (c *counter) pollCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.polls
}

type testHub struct {
	hub   *Hub
	src   *counter
	valid atomic.Bool
	srv   *httptest.Server
}

func newTestHub(t *testing.T) *testHub {
	t.Helper()
	th := &testHub{src: &counter{}}
	th.valid.Store(true)
	th.hub = NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)), func(*http.Request) bool { return th.valid.Load() })
	th.hub.keepAlive = time.Hour
	th.hub.AddSource("pools", 10*time.Millisecond, th.src.poll)
	th.srv = httptest.NewServer(th.hub)
	t.Cleanup(func() {
		th.hub.Close()
		th.srv.Close()
	})
	return th
}

// stream is an open event stream; lines arrive on a channel.
type stream struct {
	resp   *http.Response
	events chan string // "name data" per event, "closed" at the end
	cancel context.CancelFunc
}

func (th *testHub) connect(t *testing.T) *stream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, th.srv.URL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	s := &stream{resp: resp, events: make(chan string, 64), cancel: cancel}
	t.Cleanup(func() { cancel(); resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		return s
	}
	go func() {
		sc := bufio.NewScanner(resp.Body)
		var name string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				s.events <- name + " " + strings.TrimPrefix(line, "data: ")
			case strings.HasPrefix(line, ": "):
				s.events <- "comment"
			}
		}
		s.events <- "closed"
	}()
	return s
}

func (s *stream) next(t *testing.T) string {
	t.Helper()
	select {
	case e := <-s.events:
		return e
	case <-time.After(2 * time.Second):
		t.Fatal("no event within 2s")
		return ""
	}
}

// quiet fails if an event arrives within d.
func (s *stream) quiet(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case e := <-s.events:
		t.Fatalf("unexpected event %q", e)
	case <-time.After(d):
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached within 2s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Refresh polls at once, only while clients are connected.
func TestRefresh(t *testing.T) {
	th := newTestHub(t)
	slow := &counter{}
	th.hub.AddSource("slow", time.Hour, slow.poll)
	th.hub.Refresh("slow")
	if n := slow.pollCount(); n != 0 {
		t.Fatalf("%d polls without a client", n)
	}
	s := th.connect(t)
	// The events of the other source may come in between.
	nextSlow := func() string {
		for {
			if e := s.next(t); strings.HasPrefix(e, "slow") {
				return e
			}
		}
	}
	if e := nextSlow(); e != `slow {"value":0}` {
		t.Fatalf("event %q", e)
	}
	slow.set(1)
	th.hub.Refresh("slow", "unknown")
	if e := nextSlow(); e != `slow {"value":1}` {
		t.Errorf("event %q", e)
	}
	if n := slow.pollCount(); n != 2 {
		t.Errorf("%d polls, want 2", n)
	}
}

func TestStreamHeaders(t *testing.T) {
	th := newTestHub(t)
	s := th.connect(t)
	if s.resp.Header.Get("Content-Type") != "text/event-stream" || s.resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("headers %v", s.resp.Header)
	}
	if e := s.next(t); e != `pools {"value":0}` {
		t.Errorf("first event %q", e)
	}
}

func TestPushOnlyOnChange(t *testing.T) {
	th := newTestHub(t)
	s := th.connect(t)
	if e := s.next(t); e != `pools {"value":0}` {
		t.Fatalf("first event %q", e)
	}
	// Many polls with the same value: nothing is sent.
	before := th.src.pollCount()
	s.quiet(t, 100*time.Millisecond)
	if th.src.pollCount() < before+3 {
		t.Fatalf("source polled only %d times", th.src.pollCount()-before)
	}
	th.src.set(7)
	if e := s.next(t); e != `pools {"value":7}` {
		t.Errorf("after change: %q", e)
	}
	s.quiet(t, 50*time.Millisecond)
}

func TestNoPollingWithoutClients(t *testing.T) {
	th := newTestHub(t)
	time.Sleep(50 * time.Millisecond)
	if n := th.src.pollCount(); n != 0 {
		t.Fatalf("polled %d times without a client", n)
	}
	s := th.connect(t)
	s.next(t)
	s.cancel()
	waitFor(t, func() bool { return th.hub.Clients() == 0 })
	time.Sleep(20 * time.Millisecond) // a poll in flight may finish
	n := th.src.pollCount()
	time.Sleep(60 * time.Millisecond)
	if th.src.pollCount() != n {
		t.Errorf("still polling after the last client left (%d -> %d)", n, th.src.pollCount())
	}
}

func TestSecondClientGetsCurrentState(t *testing.T) {
	th := newTestHub(t)
	th.src.set(3)
	a := th.connect(t)
	a.next(t)
	b := th.connect(t)
	if e := b.next(t); e != `pools {"value":3}` {
		t.Errorf("second client: %q", e)
	}
	th.src.set(4)
	for _, s := range []*stream{a, b} {
		if e := s.next(t); e != `pools {"value":4}` {
			t.Errorf("broadcast: %q", e)
		}
	}
}

func TestStreamEndsWithSession(t *testing.T) {
	th := newTestHub(t)
	th.hub.keepAlive = 20 * time.Millisecond
	s := th.connect(t)
	s.next(t) // initial value
	if e := s.next(t); e != "comment" {
		t.Fatalf("keep-alive: %q", e)
	}
	th.valid.Store(false)
	for {
		e := s.next(t)
		if e == "comment" {
			continue // sent before the flag changed
		}
		if e != SessionEndedEvent+" {}" {
			t.Fatalf("got %q, want the session_ended event", e)
		}
		break
	}
	if e := s.next(t); e != "closed" {
		t.Errorf("stream not closed: %q", e)
	}
	waitFor(t, func() bool { return th.hub.Clients() == 0 })
}

func TestSessionCheckedBeforeEvents(t *testing.T) {
	th := newTestHub(t)
	s := th.connect(t)
	s.next(t)
	th.valid.Store(false)
	th.src.set(9) // the change must not reach a client without session
	if e := s.next(t); e != SessionEndedEvent+" {}" {
		t.Errorf("got %q", e)
	}
}

func TestClientCap(t *testing.T) {
	th := newTestHub(t)
	th.hub.maxClients = 2
	th.connect(t).next(t)
	th.connect(t).next(t)
	s := th.connect(t)
	body, _ := io.ReadAll(s.resp.Body)
	if s.resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), CodeTooManyStreams) {
		t.Errorf("third client: %d %s", s.resp.StatusCode, body)
	}
	if MaxClients != 16 {
		t.Errorf("MaxClients = %d; update docs/ZFS.md when changing it", MaxClients)
	}
}

func TestCloseEndsStreams(t *testing.T) {
	th := newTestHub(t)
	s := th.connect(t)
	s.next(t)
	th.hub.Close()
	if e := s.next(t); e != "closed" {
		t.Errorf("got %q", e)
	}
	if r := th.connect(t); r.resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("after Close: status %d", r.resp.StatusCode)
	}
}

func TestSlowClientIsDropped(t *testing.T) {
	th := newTestHub(t)
	c, ok := th.hub.register()
	if !ok {
		t.Fatal("register failed")
	}
	th.hub.mu.Lock()
	gen, src := th.hub.gen, th.hub.sources[0]
	th.hub.mu.Unlock()
	// Never read from c: after clientBuffer changes it is dropped.
	for i := 1; i <= clientBuffer+2; i++ {
		th.src.set(i)
		th.hub.pollOnce(context.Background(), gen, src)
	}
	select {
	case <-c.done:
	default:
		t.Error("slow client not dropped")
	}
	th.hub.unregister(c)
}
