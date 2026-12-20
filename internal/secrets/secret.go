// SPDX-License-Identifier: AGPL-3.0-only

package secrets

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
)

// Redacted is shown instead of a secret value.
const Redacted = "***"

// Secret holds a plaintext secret (e.g. an SMTP password) in memory and
// never reveals it through String, fmt verbs, JSON or log/slog. Use Reveal
// to get the value where it is really needed.
//
// The value sits behind a pointer on purpose: fmt prints unexported struct
// fields via reflection without calling their methods, and would show a
// plain string field. Behind a pointer it only shows an address.
type Secret struct {
	p *string
}

// NewSecret wraps a plaintext value.
func NewSecret(plaintext string) Secret {
	return Secret{p: &plaintext}
}

// Reveal returns the plaintext value.
func (s Secret) Reveal() string {
	if s.p == nil {
		return ""
	}
	return *s.p
}

// IsZero reports whether the secret is empty.
func (s Secret) IsZero() bool {
	return s.Reveal() == ""
}

// String implements fmt.Stringer.
func (s Secret) String() string { return Redacted }

// GoString implements fmt.GoStringer (%#v).
func (s Secret) GoString() string { return Redacted }

// Format implements fmt.Formatter, so that every verb (%s, %q, %x, %d, ...)
// prints the placeholder.
func (s Secret) Format(f fmt.State, verb rune) {
	_, _ = f.Write([]byte(Redacted))
}

// MarshalJSON implements json.Marshaler. A Secret is never written as
// plaintext; store the result of Store.Encrypt instead.
func (s Secret) MarshalJSON() ([]byte, error) {
	return []byte(`"` + Redacted + `"`), nil
}

// UnmarshalJSON implements json.Unmarshaler, so that request bodies (e.g.
// a login password) can be decoded directly into a Secret. Only JSON
// strings are accepted.
func (s *Secret) UnmarshalJSON(data []byte) error {
	var v string
	if err := json.Unmarshal(data, &v); err != nil {
		return errors.New("secret must be a JSON string")
	}
	*s = NewSecret(v)
	return nil
}

// MarshalText implements encoding.TextMarshaler (also used for JSON map
// keys and by other encoders).
func (s Secret) MarshalText() ([]byte, error) {
	return []byte(Redacted), nil
}

// LogValue implements slog.LogValuer.
func (s Secret) LogValue() slog.Value {
	return slog.StringValue(Redacted)
}
