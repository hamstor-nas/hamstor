// SPDX-License-Identifier: AGPL-3.0-only

// Package events serves live updates as Server-Sent Events (SSE) on
// GET /api/events. Modules register sources that are polled while at least
// one client is connected; a source's value is pushed only when it changed.
package events

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/hamstor-nas/hamstor/internal/httpjson"
)

// MaxClients is the maximum number of concurrent event streams. One
// browser tab holds one stream; the limit bounds goroutines and memory.
const MaxClients = 16

// KeepAliveInterval is how often a comment line is sent on an idle stream
// (against proxies and NAT timeouts). The session is checked at the same
// interval.
const KeepAliveInterval = 15 * time.Second

// retryMillis tells the browser how long to wait before reconnecting.
const retryMillis = 3000

// clientBuffer is the number of events queued per client. A client that
// falls further behind is disconnected; it reconnects and gets the current
// state.
const clientBuffer = 16

// Error codes.
const CodeTooManyStreams = "too_many_streams"

// SessionEndedEvent is sent before the stream is closed because the
// session ended (logout, timeout, removed from the admin group).
const SessionEndedEvent = "session_ended"

// PollFunc returns the current value of a source. It must not fail: errors
// are part of the value (e.g. an error field), so that clients see them.
type PollFunc func(ctx context.Context) any

// Hub distributes events to the connected clients.
type Hub struct {
	log *slog.Logger
	// sessionValid reports whether the session of a stream's request is
	// still valid, without extending it.
	sessionValid func(*http.Request) bool

	maxClients int
	keepAlive  time.Duration

	mu      sync.Mutex
	sources []*source
	clients map[*client]struct{}
	cancel  context.CancelFunc // stops the pollers; nil while idle
	gen     int                // incremented on every start, against stale polls
	closed  bool
}

type source struct {
	name     string
	interval time.Duration
	poll     PollFunc
	kick     chan struct{} // asks the running poller for an extra poll
	last     []byte        // last JSON pushed; nil while idle
}

type client struct {
	events chan []byte
	done   chan struct{} // closed when the hub drops the client
}

// NewHub returns a hub. sessionValid is called periodically for every
// stream (see auth.Service.SessionValid).
func NewHub(log *slog.Logger, sessionValid func(*http.Request) bool) *Hub {
	return &Hub{
		log:          log,
		sessionValid: sessionValid,
		maxClients:   MaxClients,
		keepAlive:    KeepAliveInterval,
		clients:      map[*client]struct{}{},
	}
}

// AddSource registers a source polled every interval while clients are
// connected. Its values are sent as events named name. Call before
// serving.
func (h *Hub) AddSource(name string, interval time.Duration, poll PollFunc) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sources = append(h.sources, &source{name: name, interval: interval, poll: poll, kick: make(chan struct{}, 1)})
}

// Refresh polls the named sources now instead of at their next interval, so
// that clients see the result of an action at once. It does not wait for the
// poll, and without a connected client it does nothing.
func (h *Hub) Refresh(names ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cancel == nil {
		return
	}
	for _, s := range h.sources {
		if !slices.Contains(names, s.name) {
			continue
		}
		select {
		case s.kick <- struct{}{}:
		default: // an extra poll is already due
		}
	}
}

// Clients returns the number of connected clients.
func (h *Hub) Clients() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

// Close ends all streams and refuses new ones. Register it with
// http.Server.RegisterOnShutdown, so that open streams do not delay the
// shutdown.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for c := range h.clients {
		h.dropLocked(c)
	}
	h.stopLocked()
}

// ServeHTTP serves GET /api/events. It must sit behind the session
// middleware.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c, ok := h.register()
	if !ok {
		w.Header().Set("Retry-After", "10")
		httpjson.Error(w, http.StatusServiceUnavailable, CodeTooManyStreams)
		return
	}
	defer h.unregister(c)

	rc := http.NewResponseController(w)
	// Streams outlive any write timeout of the server.
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprintf(w, "retry: %d\n\n", retryMillis); err != nil || rc.Flush() != nil {
		return
	}

	tick := time.NewTicker(h.keepAlive)
	defer tick.Stop()
	for {
		var msg []byte
		select {
		case <-r.Context().Done():
			return
		case <-c.done:
			return
		case <-tick.C:
			msg = []byte(": keep-alive\n\n")
		case msg = <-c.events:
		}
		if !h.sessionValid(r) {
			fmt.Fprintf(w, "event: %s\ndata: {}\n\n", SessionEndedEvent)
			_ = rc.Flush()
			return
		}
		if _, err := w.Write(msg); err != nil {
			return
		}
		if err := rc.Flush(); err != nil {
			return
		}
	}
}

// register adds a client, starts the pollers for the first one and queues
// the current values for the new client.
func (h *Hub) register() (*client, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.clients) >= h.maxClients {
		return nil, false
	}
	c := &client{events: make(chan []byte, clientBuffer), done: make(chan struct{})}
	h.clients[c] = struct{}{}
	if h.cancel == nil {
		h.startLocked()
	}
	for _, s := range h.sources {
		if s.last != nil {
			c.events <- formatEvent(s.name, s.last)
		}
	}
	return c, true
}

func (h *Hub) unregister(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.clients[c]; ok {
		h.dropLocked(c)
	}
	if len(h.clients) == 0 {
		h.stopLocked()
	}
}

func (h *Hub) dropLocked(c *client) {
	delete(h.clients, c)
	close(c.done)
}

// startLocked starts one poller per source. Nothing is polled while no
// client is connected.
func (h *Hub) startLocked() {
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.gen++
	for _, s := range h.sources {
		go h.run(ctx, h.gen, s)
	}
}

func (h *Hub) stopLocked() {
	if h.cancel == nil {
		return
	}
	h.cancel()
	h.cancel = nil
	// Forget the last values: the next client gets a fresh poll.
	for _, s := range h.sources {
		s.last = nil
	}
}

// run polls s immediately and then every interval until ctx ends.
func (h *Hub) run(ctx context.Context, gen int, s *source) {
	t := time.NewTicker(s.interval)
	defer t.Stop()
	for {
		h.pollOnce(ctx, gen, s)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.kick:
		}
	}
}

func (h *Hub) pollOnce(ctx context.Context, gen int, s *source) {
	v := s.poll(ctx)
	data, err := json.Marshal(v)
	if err != nil {
		h.log.Error("encode event", "event", s.name, "error", err)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	// A poll that finished after the hub stopped (or restarted) is stale.
	if ctx.Err() != nil || gen != h.gen || bytes.Equal(data, s.last) {
		return
	}
	s.last = data
	msg := formatEvent(s.name, data)
	for c := range h.clients {
		select {
		case c.events <- msg:
		default:
			h.log.Warn("dropping slow event stream client")
			h.dropLocked(c)
		}
	}
}

// formatEvent builds one SSE event. data is JSON from encoding/json, which
// never contains a newline.
func formatEvent(name string, data []byte) []byte {
	return fmt.Appendf(nil, "event: %s\ndata: %s\n\n", name, data)
}
