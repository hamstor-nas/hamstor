// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// None is logged for a value that does not exist, and for an empty list.
const None = "none"

// changeAttrs are the fields for the value before and after a change, already
// redacted. If one of them is a map, each of its keys gets its own pair of
// fields.
func changeAttrs(before, after any) []slog.Attr {
	b, bok := before.(map[string]any)
	a, aok := after.(map[string]any)
	if !bok && !aok || !bok && before != nil || !aok && after != nil {
		return []slog.Attr{slog.String("old_value", valueText(before)), slog.String("new_value", valueText(after))}
	}
	var attrs []slog.Attr
	for _, side := range []struct {
		prefix string
		values map[string]any
	}{{"old_", b}, {"new_", a}} {
		all := maps.Clone(b)
		if all == nil {
			all = map[string]any{}
		}
		maps.Copy(all, a)
		for _, k := range slices.Sorted(maps.Keys(all)) {
			attrs = append(attrs, slog.String(side.prefix+k, valueText(side.values[k])))
		}
	}
	return attrs
}

// valueText writes a value so that it can be read and does not depend on
// how Go prints it: "none", "a,b" for a list, "x:1,y:2" for a map.
func valueText(v any) string {
	switch v := v.(type) {
	case nil:
		return None
	case string:
		return v
	case fmt.Stringer:
		return v.String()
	case float64: // numbers that went through JSON
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	rv := reflect.ValueOf(v)
	var parts []string
	switch rv.Kind() {
	case reflect.Pointer:
		if rv.IsNil() {
			return None
		}
		return valueText(rv.Elem().Interface())
	case reflect.Slice, reflect.Array:
		for i := range rv.Len() {
			parts = append(parts, valueText(rv.Index(i).Interface()))
		}
	case reflect.Map:
		for _, k := range rv.MapKeys() {
			parts = append(parts, fmt.Sprint(k.Interface())+":"+valueText(rv.MapIndex(k).Interface()))
		}
		slices.Sort(parts)
	default:
		return fmt.Sprint(v)
	}
	if len(parts) == 0 {
		return None
	}
	return strings.Join(parts, ",")
}
