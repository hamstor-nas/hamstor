// SPDX-License-Identifier: AGPL-3.0-only

package logging

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/secrets"
)

// dummy is a fake secret used only in tests; failure messages mask it.
const dummy = "dummy-value-0815"

func masked(s string) string { return strings.ReplaceAll(s, dummy, "[LEAKED]") }

func TestIsSensitiveKey(t *testing.T) {
	for _, k := range []string{"password", "smtp_password", "Password", "client_secret", "APIToken", "key", "keyfile", "ssh_key"} {
		if !IsSensitiveKey(k) {
			t.Errorf("IsSensitiveKey(%q) = false", k)
		}
	}
	for _, k := range []string{"user", "pool", "target", "log_type", "source_ip", "old_value", "msg"} {
		if IsSensitiveKey(k) {
			t.Errorf("IsSensitiveKey(%q) = true", k)
		}
	}
}

func TestAppLogRedaction(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, slog.LevelDebug)

	l.App.Info("settings",
		"smtp_password", dummy,
		"api_token", dummy,
		"secret", secrets.NewSecret(dummy),
		"value", secrets.NewSecret(dummy),
		slog.Group("smtp", "user", "alice", "password", dummy),
		slog.Group("api_keys", "id", dummy),
		"settings", map[string]any{
			"host":     "mail.example",
			"password": dummy,
			"nested":   map[string]string{"token": dummy, "port": "587"},
			"list":     []any{secrets.NewSecret(dummy), map[string]any{"key": dummy}},
		},
		"pool", "tank",
	)
	l.App.With("password", dummy).Debug("bound attribute")

	out := buf.String()
	if strings.Contains(out, dummy) {
		t.Fatalf("app log leaks a sensitive value:\n%s", masked(out))
	}
	for _, want := range []string{
		"smtp_password=***", "api_token=***", "secret=***", "value=***",
		"smtp.user=alice", "smtp.password=***", "api_keys.id=***",
		"host:mail.example", "password:***", "port:587", "pool=tank",
		"log_type=app",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("app log lacks %q:\n%s", want, masked(out))
		}
	}
}

func TestRedactDoesNotModifyInput(t *testing.T) {
	in := map[string]any{"password": dummy, "inner": map[string]any{"token": dummy}}
	_ = Redact(in)
	if in["password"] != dummy || in["inner"].(map[string]any)["token"] != dummy {
		t.Error("Redact modified its input")
	}
}

func TestRedactLeavesOtherValues(t *testing.T) {
	for _, v := range []any{nil, 42, "tank", []byte("raw"), struct{ Name string }{"x"}} {
		got := Redact(v)
		if b, ok := v.([]byte); ok {
			if string(got.([]byte)) != string(b) {
				t.Errorf("Redact(%v) changed the value", v)
			}
			continue
		}
		if got != v {
			t.Errorf("Redact(%v) = %v", v, got)
		}
	}
}

func TestRedactCycleIsBounded(t *testing.T) {
	m := map[string]any{}
	m["self"] = m
	_ = Redact(m) // must terminate
}
