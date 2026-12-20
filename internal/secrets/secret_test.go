// SPDX-License-Identifier: AGPL-3.0-only

package secrets

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"strings"
	"testing"
)

// assertHidden fails if out contains the secret value. The output is shown
// with the value masked, so the test log never contains it.
func assertHidden(t *testing.T, what, out string) {
	t.Helper()
	if strings.Contains(out, testValue) {
		t.Errorf("%s reveals the secret: %s", what, strings.ReplaceAll(out, testValue, "[LEAKED]"))
	}
}

func TestSecretNeverPrintsValue(t *testing.T) {
	s := NewSecret(testValue)
	ptr := &s

	type wrapper struct {
		Public  Secret
		private Secret
		Ptr     *Secret
	}
	w := wrapper{Public: s, private: s, Ptr: ptr}

	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%T %v", "%10s"} {
		assertHidden(t, "fmt "+verb, fmt.Sprintf(verb, s))
		assertHidden(t, "fmt pointer "+verb, fmt.Sprintf(verb, ptr))
		assertHidden(t, "fmt struct "+verb, fmt.Sprintf(verb, w))
		assertHidden(t, "fmt struct pointer "+verb, fmt.Sprintf(verb, &w))
		assertHidden(t, "fmt slice "+verb, fmt.Sprintf(verb, []Secret{s}))
		assertHidden(t, "fmt map "+verb, fmt.Sprintf(verb, map[string]any{"pw": s}))
	}
	assertHidden(t, "String", s.String())
	assertHidden(t, "Sprint", fmt.Sprint(s, w))
	assertHidden(t, "Sprintln", fmt.Sprintln(s, w))
	assertHidden(t, "error wrapping", fmt.Errorf("login failed for %v: %w", s, errors.New("x")).Error())

	if s.String() != Redacted {
		t.Errorf("String() = %q, want %q", s.String(), Redacted)
	}
}

func TestSecretJSON(t *testing.T) {
	s := NewSecret(testValue)
	out, err := json.Marshal(map[string]any{"password": s, "nested": struct{ PW Secret }{s}})
	if err != nil {
		t.Fatal(err)
	}
	assertHidden(t, "json.Marshal", string(out))
	if !strings.Contains(string(out), `"password":"***"`) {
		t.Errorf("unexpected JSON: %s", out)
	}
	keyed, err := json.Marshal(map[Secret]int{s: 1})
	if err != nil {
		t.Fatal(err)
	}
	assertHidden(t, "json map key", string(keyed))
}

func TestSecretLogging(t *testing.T) {
	s := NewSecret(testValue)
	var buf bytes.Buffer

	slog.New(slog.NewTextHandler(&buf, nil)).Info("text", "value", s, "ptr", &s)
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("json", "value", s, slog.Group("g", "inner", s))
	slog.New(slog.NewTextHandler(&buf, nil)).With("bound", s).Info("with")
	log.New(&buf, "", 0).Printf("std log %v %s", s, s)

	assertHidden(t, "logging", buf.String())
	if !strings.Contains(buf.String(), "value=***") {
		t.Errorf("text handler output lacks value=***: %s", strings.ReplaceAll(buf.String(), testValue, "[LEAKED]"))
	}
}

func TestSecretUnmarshalJSON(t *testing.T) {
	var req struct {
		User     string `json:"user"`
		Password Secret `json:"password"`
	}
	if err := json.Unmarshal([]byte(`{"user":"alice","password":"`+testValue+`"}`), &req); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if req.Password.Reveal() != testValue {
		t.Error("decoded secret has the wrong value")
	}
	assertHidden(t, "decoded struct", fmt.Sprintf("%+v", req))

	err := json.Unmarshal([]byte(`{"password":12345}`), &req)
	if err == nil {
		t.Fatal("expected an error for a non-string secret")
	}
	assertHidden(t, "error", err.Error())
}

func TestSecretReveal(t *testing.T) {
	if NewSecret(testValue).Reveal() != testValue {
		t.Error("Reveal does not return the value")
	}
	var zero Secret
	if zero.Reveal() != "" || !zero.IsZero() {
		t.Error("zero Secret is not empty")
	}
	if NewSecret("x").IsZero() {
		t.Error("non-empty Secret reports IsZero")
	}
}
