// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode"
)

// What `zpool create` may be called with: names, mountpoints, options and
// the arguments built from them. Everything here is pure or only reads.

// MaxNewPoolNameLen is the longest name for a new pool. Existing pools may
// have longer names (MaxPoolNameLen).
const MaxNewPoolNameLen = 64

// ValidNewPoolName reports whether a pool may be created with this name:
// ValidPoolName, but at most 64 characters, no space, and none of the vdev
// class words.
func ValidNewPoolName(name string) bool {
	if !ValidPoolName(name) || len(name) > MaxNewPoolNameLen || strings.Contains(name, " ") {
		return false
	}
	switch name {
	case "cache", "special", "dedup":
		return false
	}
	return true
}

// mountpointPattern is an absolute path in plain characters, without empty
// components or a slash at the end.
var mountpointPattern = regexp.MustCompile(`^(/[A-Za-z0-9_.:@+-]+)+$`)

const maxMountpointLen = 255

// No pool is mounted at or below these directories: a pool mounted there
// would hide parts of the system or of hamstor.
var mountForbidden = []string{"/boot", "/etc", "/usr", "/var", "/proc", "/sys", "/dev", "/run", "/root",
	"/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/tmp"}

// Not at these directories themselves; below them is fine.
var mountForbiddenItself = []string{"/", "/home", "/mnt", "/media", "/opt"}

// mountAllowed checks the place of a clean absolute path.
func mountAllowed(p string) bool {
	for _, f := range mountForbiddenItself {
		if p == f {
			return false
		}
	}
	for _, f := range mountForbidden {
		if p == f || strings.HasPrefix(p, f+"/") {
			return false
		}
	}
	return true
}

// ValidMountpoint reports whether a new pool may be mounted at p, judging by
// the path alone (see mountpointState for the file system).
func ValidMountpoint(p string) bool {
	return len(p) <= maxMountpointLen && mountpointPattern.MatchString(p) && path.Clean(p) == p && mountAllowed(p)
}

// resolvePath resolves the links in the existing part of p. A link that
// points nowhere is an error.
func resolvePath(p string) (string, error) {
	rest := ""
	for cur := p; ; cur = path.Dir(cur) {
		r, err := filepath.EvalSymlinks(cur)
		if err == nil {
			return path.Join(r, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || cur == "/" {
			return "", err
		}
		if _, lerr := os.Lstat(cur); lerr == nil {
			return "", err // dangling link
		}
		rest = path.Join(path.Base(cur), rest)
	}
}

// mountpointState checks a mountpoint against the file system and returns
// "" or an error code. zpool checks for an empty directory too, but only
// after it has partitioned the disks. allowed is mountAllowed except in
// tests.
func mountpointState(p string, allowed func(string) bool) string {
	real, err := resolvePath(p)
	if err != nil || !allowed(real) {
		return CodeInvalidMountpoint
	}
	fi, err := os.Lstat(real)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil || !fi.IsDir() {
		return CodeMountpointNotEmpty
	}
	// A directory on another device than its parent is a mount point.
	if parent, err := os.Lstat(path.Dir(real)); err == nil {
		d, ok1 := fi.Sys().(*syscall.Stat_t)
		p, ok2 := parent.Sys().(*syscall.Stat_t)
		if ok1 && ok2 && d.Dev != p.Dev {
			return CodeMountpointInUse
		}
	}
	dir, err := os.Open(real)
	if err != nil {
		return CodeMountpointNotEmpty
	}
	defer dir.Close()
	if _, err := dir.Readdirnames(1); !errors.Is(err, io.EOF) {
		return CodeMountpointNotEmpty
	}
	return ""
}

// CompatibilityDir holds the feature sets for the pool property
// "compatibility".
const CompatibilityDir = "/usr/share/zfs/compatibility.d"

var compatibilityPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

// Pool features the options need. If the compatibility set leaves one of them
// out, zpool only fails after it has partitioned the disks.
const (
	featureLZ4        = "lz4_compress"
	featureZstd       = "zstd_compress"
	featureLargeDnode = "large_dnode" // dnodesize=auto
)

// Compatibility is a feature set. Missing lists which of the features above it
// leaves out.
type Compatibility struct {
	Name    string   `json:"name"`
	Missing []string `json:"missing"`
}

// compatibilitySets lists the feature sets in dir. Without the directory
// there are none.
func compatibilitySets(dir string) []Compatibility {
	sets := []Compatibility{}
	entries, err := os.ReadDir(dir) // sorted by name
	if err != nil {
		return sets
	}
	for _, e := range entries {
		if !compatibilityPattern.MatchString(e.Name()) {
			continue
		}
		file := filepath.Join(dir, e.Name())
		// Some names are links to others.
		if fi, err := os.Stat(file); err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<16 {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		has := compatibilityFeatures(string(data))
		c := Compatibility{Name: e.Name(), Missing: []string{}}
		for _, f := range []string{featureLZ4, featureZstd, featureLargeDnode} {
			if !has[f] {
				c.Missing = append(c.Missing, f)
			}
		}
		sets = append(sets, c)
	}
	return sets
}

// compatibilityFeatures reads the features of a set: separated by spaces,
// commas or lines, with comments after "#" (zpool-features(7)).
func compatibilityFeatures(text string) map[string]bool {
	has := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line, _, _ = strings.Cut(line, "#")
		for _, f := range strings.FieldsFunc(line, func(r rune) bool { return unicode.IsSpace(r) || r == ',' }) {
			has[f] = true
		}
	}
	return has
}

// missingFeature returns the feature that the options need and the set leaves
// out, or "".
func (c Compatibility) missingFeature(o CreateOptions) string {
	for _, f := range c.Missing {
		if f == featureLargeDnode || f == featureLZ4 && o.Compression == "lz4" || f == featureZstd && o.Compression == "zstd" {
			return f
		}
	}
	return ""
}

// Layout is a vdev layout of a new pool.
type Layout struct {
	Name     string `json:"name"`
	MinDisks int    `json:"min_disks"`
}

// LayoutStripe has no redundancy: every disk is a vdev of its own.
const LayoutStripe = "stripe"

// Layouts are the offered layouts; except for stripe, the name is zpool's
// word for the vdev.
var Layouts = []Layout{{LayoutStripe, 1}, {"mirror", 2}, {"raidz1", 3}, {"raidz2", 4}, {"raidz3", 5}}

func layoutNamed(name string) (Layout, bool) {
	for _, l := range Layouts {
		if l.Name == name {
			return l, true
		}
	}
	return Layout{}, false
}

// Reasons why autotrim is not switched on by default.
const (
	AutotrimUSB     = "usb"
	AutotrimHDD     = "hdd"
	AutotrimUnknown = "unknown"
)

// autotrimReason returns "" if autotrim fits all disks: each is clearly an
// SSD or NVMe drive and none is connected via USB. Otherwise the reason.
func autotrimReason(disks []Disk) string {
	reason := ""
	for _, d := range disks {
		switch {
		case d.USB:
			return AutotrimUSB
		case d.Type == "ssd" || d.Type == "nvme":
		case d.Type == "hdd":
			reason = AutotrimHDD
		case reason == "":
			reason = AutotrimUnknown
		}
	}
	if len(disks) == 0 {
		return AutotrimUnknown
	}
	return reason
}

// CreateOptions are the options of a new pool. In a request, empty values
// mean the default; in an answer every value is set except Compatibility,
// which is empty if the property is not set.
type CreateOptions struct {
	Ashift        int    `json:"ashift"`
	Compression   string `json:"compression"`
	Autotrim      string `json:"autotrim"`
	Mountpoint    string `json:"mountpoint"`
	Compatibility string `json:"compatibility"`
}

// resolveOptions fills in the defaults and checks the values. Autotrim
// stays empty if the disks decide.
func resolveOptions(o CreateOptions, pool string, sets []Compatibility) (CreateOptions, *actionError) {
	if o.Ashift == 0 {
		o.Ashift = 12
	}
	if o.Compression == "" {
		o.Compression = "lz4"
	}
	if o.Mountpoint == "" {
		o.Mountpoint = "/" + pool
	}
	switch {
	case o.Ashift != 12 && o.Ashift != 13,
		o.Compression != "lz4" && o.Compression != "zstd" && o.Compression != "off",
		o.Autotrim != "" && o.Autotrim != "on" && o.Autotrim != "off":
		return o, reject(http.StatusBadRequest, CodeInvalidOption)
	case !ValidMountpoint(o.Mountpoint): // also for the default: a pool "home"
		return o, reject(http.StatusBadRequest, CodeInvalidMountpoint)
	case o.Compatibility == "":
		return o, nil
	}
	for _, c := range sets {
		if c.Name != o.Compatibility {
			continue
		}
		if f := c.missingFeature(o); f != "" {
			return o, &actionError{status: http.StatusBadRequest, code: CodeCompatibilityFeature, message: f, refused: true}
		}
		return o, nil
	}
	return o, reject(http.StatusBadRequest, CodeUnknownCompatibility)
}

// fixedFSProps are the properties of the root dataset that cannot be
// changed in the UI.
var fixedFSProps = [][2]string{{"acltype", "posixacl"}, {"xattr", "sa"}, {"dnodesize", "auto"}, {"atime", "off"}}

// vdevPathPattern is the only form of a device path that goes into
// `zpool create`.
var vdevPathPattern = regexp.MustCompile(`^/dev/disk/by-id/[A-Za-z0-9][A-Za-z0-9._:+=@-]{0,254}$`)
