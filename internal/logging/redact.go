// SPDX-License-Identifier: AGPL-3.0-only

package logging

import (
	"fmt"
	"log/slog"
	"reflect"
	"strings"

	"github.com/hamstor-nas/hamstor/internal/driveid"
)

// Redacted replaces sensitive values in logs.
const Redacted = "***"

// sensitiveWords mark a key whose value must not be logged. Matching is
// case-insensitive and on substrings, so "smtp_password", "APIToken" and
// "keyfile" all match. Over-redaction is accepted on purpose.
var sensitiveWords = []string{"password", "secret", "token", "key"}

// IsSensitiveKey reports whether a value stored under key must be redacted.
func IsSensitiveKey(key string) bool {
	k := strings.ToLower(key)
	for _, w := range sensitiveWords {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

// replaceAttr is the slog ReplaceAttr hook that redacts sensitive values.
// slog has already resolved LogValuer values at this point, so a
// secrets.Secret arrives as "***".
func replaceAttr(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 {
		switch a.Key {
		case slog.TimeKey, slog.LevelKey, slog.MessageKey, slog.SourceKey:
			return a
		}
	}
	if IsSensitiveKey(a.Key) {
		return slog.String(a.Key, Redacted)
	}
	for _, g := range groups {
		if IsSensitiveKey(g) {
			return slog.String(a.Key, Redacted)
		}
	}
	if err, ok := a.Value.Any().(error); ok && a.Value.Kind() == slog.KindAny {
		if rv := reflect.ValueOf(err); rv.Kind() == reflect.Pointer && rv.IsNil() {
			return a
		}
		return slog.String(a.Key, driveid.Scrub(err.Error()))
	}
	if a.Value.Kind() == slog.KindString {
		// Messages of commands can name a drive by its serial number.
		// Other fields hold names of pools, which may look like one.
		switch a.Key {
		case "error", "reason", "detail":
			return slog.String(a.Key, driveid.Scrub(a.Value.String()))
		}
		return slog.String(a.Key, driveid.ScrubLinks(a.Value.String()))
	}
	if a.Value.Kind() == slog.KindAny {
		a.Value = slog.AnyValue(Redact(a.Value.Any()))
	}
	return a
}

// Redact returns v with sensitive parts replaced by "***": values that
// implement slog.LogValuer (e.g. secrets.Secret) are resolved, and entries
// of maps with string keys whose key is sensitive are replaced. Maps and
// slices are walked recursively; they are copied, never modified. Other
// values are returned unchanged.
func Redact(v any) any {
	return redact(reflect.ValueOf(v), 0)
}

// maxDepth guards against cyclic or very deep structures.
const maxDepth = 16

func redact(rv reflect.Value, depth int) any {
	if !rv.IsValid() {
		return nil
	}
	if rv.CanInterface() {
		if lv, ok := rv.Interface().(slog.LogValuer); ok {
			return lv.LogValue().Resolve().Any()
		}
	}
	if depth >= maxDepth {
		return Redacted
	}
	switch rv.Kind() {
	case reflect.Interface, reflect.Pointer:
		if rv.IsNil() {
			return rv.Interface()
		}
		if rv.Kind() == reflect.Interface || isContainer(rv.Elem()) {
			return redact(rv.Elem(), depth+1)
		}
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			break
		}
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			k := iter.Key().String()
			if IsSensitiveKey(k) {
				out[k] = Redacted
			} else {
				out[k] = redact(iter.Value(), depth+1)
			}
		}
		return out
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			break
		}
		if rv.Type().Elem().Kind() == reflect.Uint8 { // []byte: leave as is
			break
		}
		out := make([]any, rv.Len())
		for i := range out {
			out[i] = redact(rv.Index(i), depth+1)
		}
		return out
	}
	if rv.CanInterface() {
		return rv.Interface()
	}
	return fmt.Sprint(rv)
}

func isContainer(rv reflect.Value) bool {
	switch rv.Kind() {
	case reflect.Map, reflect.Slice, reflect.Array:
		return true
	}
	return false
}
