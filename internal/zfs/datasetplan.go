// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// What `zfs create`, `set`, `inherit` and `destroy` may be called with: names,
// property values and the arguments built from them. Everything here is pure.

// MaxDatasetNameLen is the longest name of a dataset in ZFS.
const MaxDatasetNameLen = 255

func datasetRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
		r == '_' || r == '-' || r == '.' || r == ':'
}

// ValidDatasetComponent reports whether a new dataset may have this name
// (without its parent).
func ValidDatasetComponent(c string) bool {
	return c != "" && c != "." && c != ".." && strings.IndexFunc(c, func(r rune) bool { return !datasetRune(r) }) < 0
}

// ValidDatasetName reports whether a dataset with this full name may be
// created, changed or destroyed. It starts with the pool name, which starts
// with a letter, so it is never taken for an option.
func ValidDatasetName(name string) bool {
	pool, rest, nested := strings.Cut(name, "/")
	if len(name) > MaxDatasetNameLen || !ValidPoolName(pool) || strings.Contains(pool, " ") {
		return false
	}
	return !nested || !slices.ContainsFunc(strings.Split(rest, "/"), func(c string) bool { return !ValidDatasetComponent(c) })
}

// ValueInherit in a request removes the local value of a property.
const ValueInherit = "inherit"

// datasetProp is a property that can be set.
type datasetProp struct {
	name string
	// values maps the accepted words to zfs's argument. Without it, the
	// property is a size (size) or the mountpoint.
	values map[string]string
	size   bool
	// inheritable: zfs inherit works (not for quotas and canmount).
	inheritable bool
}

func words(w ...string) map[string]string {
	m := map[string]string{}
	for _, s := range w {
		m[s] = s
	}
	return m
}

// recordSizes are the offered record sizes. Up to 16M would be possible with
// OpenZFS 2.3, but nothing in a home lab needs it.
func recordSizes() map[string]string {
	m := map[string]string{}
	for kib := 4; kib <= 1024; kib *= 2 {
		s := strconv.Itoa(kib) + "K"
		if kib == 1024 {
			s = "1M"
		}
		m[s] = strconv.Itoa(kib << 10)
	}
	return m
}

// datasetProps is the complete list of properties that are ever passed to
// zfs, in the order in which they are set: those that only affect new data
// first, those that can unmount something last.
var datasetProps = []datasetProp{
	{name: "compression", values: words("lz4", "zstd", "off"), inheritable: true},
	{name: "recordsize", values: recordSizes(), inheritable: true},
	{name: "atime", values: words("on", "off"), inheritable: true},
	{name: "acltype", values: words("posix", "off"), inheritable: true},
	{name: "xattr", values: words("sa", "dir", "off"), inheritable: true},
	{name: "dnodesize", values: words("auto", "legacy"), inheritable: true},
	{name: "quota", size: true},
	{name: "reservation", size: true},
	{name: "refquota", size: true},
	{name: "refreservation", size: true},
	{name: "canmount", values: words("on", "off", "noauto")},
	{name: "mountpoint", inheritable: true},
	{name: "readonly", values: words("on", "off"), inheritable: true},
}

func datasetPropNamed(name string) (datasetProp, bool) {
	for _, p := range datasetProps {
		if p.name == name {
			return p, true
		}
	}
	return datasetProp{}, false
}

var sizePattern = regexp.MustCompile(`^([1-9][0-9]{0,18})([KMGTP])$`)

// parseSize converts a size such as "500M" or "2G" to bytes. The unit is
// required: "500" would be 500 bytes.
func parseSize(s string) (uint64, bool) {
	m := sizePattern.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseUint(m[1], 10, 64)
	shift := 10 * (strings.Index("KMGTP", m[2]) + 1)
	if err != nil || n > math.MaxInt64>>shift {
		return 0, false
	}
	return n << shift, true
}

// argument checks a value from a request and returns what is passed to zfs,
// ValueInherit for that word, or false.
func (p datasetProp) argument(value string) (string, bool) {
	switch {
	case value == ValueInherit:
		return value, p.inheritable
	case p.size && value == "none":
		return value, true
	case p.size:
		n, ok := parseSize(value)
		return strconv.FormatUint(n, 10), ok
	case p.values != nil:
		a, ok := p.values[value]
		return a, ok
	}
	return value, value == "none" || ValidMountpoint(value)
}

// propChange is one checked change.
type propChange struct {
	name string
	// value is zfs's argument or ValueInherit.
	value string
	// old is the value before, for the audit log.
	old string
}

// checkChanges checks the properties of a request and returns the changes in
// the order of datasetProps. On an error, it returns the code and the
// property if that is a known one; the changes are then those that are valid.
func checkChanges(props map[string]string) (changes []propChange, code, property string) {
	known := 0
	for _, p := range datasetProps {
		value, ok := props[p.name]
		if !ok {
			continue
		}
		known++
		arg, ok := p.argument(value)
		if !ok {
			if code == "" {
				code, property = CodeInvalidPropertyValue, p.name
				if p.name == "mountpoint" {
					code = CodeInvalidMountpoint
				}
			}
			continue
		}
		changes = append(changes, propChange{name: p.name, value: arg})
	}
	if known != len(props) {
		return changes, CodeInvalidProperty, ""
	}
	return changes, code, property
}

// createDatasetArgs returns zfs's arguments for a new file system. "-p" is
// not used: the parent exists.
func createDatasetArgs(name string, changes []propChange) []string {
	args := []string{"create"}
	for _, c := range changes {
		if c.value != ValueInherit { // that is what happens without it
			args = append(args, "-o", c.name+"="+c.value)
		}
	}
	return append(args, name)
}

// changeArgs returns zfs's arguments for one change. Each change is a command
// of its own: if one fails, it is clear which ones took effect.
func changeArgs(name string, c propChange) []string {
	if c.value == ValueInherit {
		return []string{"inherit", c.name, name}
	}
	return []string{"set", c.name + "=" + c.value, name}
}

// orderChanges puts a reservation that gets smaller before its quota: ZFS
// refuses a quota below the reservation, and a reservation above the quota.
func orderChanges(changes []propChange) {
	for _, pair := range [][2]string{{"quota", "reservation"}, {"refquota", "refreservation"}} {
		q := slices.IndexFunc(changes, func(c propChange) bool { return c.name == pair[0] })
		r := slices.IndexFunc(changes, func(c propChange) bool { return c.name == pair[1] })
		if q >= 0 && r > q && sizeValue(changes[r].value) < sizeValue(changes[r].old) {
			changes[q], changes[r] = changes[r], changes[q]
		}
	}
}

// sizeValue is a size in bytes; 0 for "none" or an unknown value.
func sizeValue(s string) uint64 {
	n, _ := strconv.ParseUint(s, 10, 64)
	return n
}

// inheritedMountpoint is where a dataset is mounted if it has no mountpoint
// of its own.
func inheritedMountpoint(parent, name string) string {
	if !strings.HasPrefix(parent, "/") {
		return parent // "none" or "legacy"
	}
	return path.Join(parent, path.Base(name))
}

// parentDataset returns the name of the dataset above; "" for a pool.
func parentDataset(name string) string {
	i := strings.LastIndexByte(name, '/')
	if i < 0 {
		return ""
	}
	return name[:i]
}

// inheritors returns how many datasets below name would change with the
// given properties: those that have no value of their own, and nothing in
// between has one either.
func (s *datasetSet) inheritors(name string, changes []propChange) int {
	n := 0
	for i := range s.list {
		d := &s.list[i]
		if !strings.HasPrefix(d.Name, name+"/") {
			continue
		}
		for _, c := range changes {
			cp := d.prop(c.name)
			dp, ok := datasetPropNamed(c.name)
			if !ok || !dp.inheritable || cp.Value == "" {
				continue
			}
			if cp.Source == SourceDefault || cp.Source == SourceInherited && !strings.HasPrefix(cp.From, name+"/") {
				n++
				break
			}
		}
	}
	return n
}
