// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"bytes"
	"crypto/tls"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestErrorLogLevel(t *testing.T) {
	tests := []struct {
		msg  string
		want slog.Level
	}{
		{"http: TLS handshake error from 127.0.0.1:1234: remote error: tls: unknown certificate", slog.LevelDebug},
		{"http: TLS handshake error from 127.0.0.1:1234: remote error: tls: unknown certificate authority", slog.LevelDebug},
		{"http: TLS handshake error from 127.0.0.1:1234: remote error: tls: bad certificate", slog.LevelDebug},
		{"http: TLS handshake error from 127.0.0.1:1234: client sent an HTTP request to an HTTPS server", slog.LevelWarn},
		{"http: TLS handshake error from 127.0.0.1:1234: tls: client offered only unsupported versions", slog.LevelWarn},
		{"http: panic serving 127.0.0.1:1234: boom", slog.LevelWarn},
	}
	for _, tt := range tests {
		if got := errorLogLevel(tt.msg); got != tt.want {
			t.Errorf("errorLogLevel(%q) = %v, want %v", tt.msg, got, tt.want)
		}
	}
}

// A real client that rejects the self-signed certificate must only cause a
// DEBUG record, a plain HTTP request a WARN record.
func TestErrorLogWithRealHandshake(t *testing.T) {
	var buf syncBuffer
	l := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = NewErrorLog(l)
	srv.StartTLS()
	defer srv.Close()

	// Default client config: the test server's certificate is not trusted.
	conn, err := tls.Dial("tcp", srv.Listener.Addr().String(), &tls.Config{ServerName: "example.com"})
	if err == nil {
		conn.Close()
		t.Fatal("expected the handshake to fail")
	}

	resp, err := http.Get("http://" + srv.Listener.Addr().String())
	if err == nil {
		resp.Body.Close()
	}

	wantDebug := "level=DEBUG msg=\"http: TLS handshake error"
	wantWarn := "level=WARN msg=\"http: TLS handshake error"
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		out := buf.String()
		if strings.Contains(out, wantDebug) && strings.Contains(out, wantWarn) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected one DEBUG and one WARN handshake record, got:\n%s", buf.String())
}

// syncBuffer is a bytes.Buffer safe for concurrent use by the server
// goroutines and the test.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
