// SPDX-License-Identifier: AGPL-3.0-only

package accounts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/sysexec"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// What belongs to a number. ZFS keeps the count per user and group itself, so
// asking costs nothing and includes datasets that are not mounted. Only other
// local file systems have to be searched.

// FindPath is the find program.
const FindPath = "/usr/bin/find"

const (
	// findTimeout bounds the search of all other file systems together.
	findTimeout = 10 * time.Second
	zfsTimeout  = 20 * time.Second
	// maxOwners limits the datasets named in a preview.
	maxOwners = 10
	// numberBatch is how many numbers zfs is asked about at once.
	numberBatch = 8
)

// OwnedFiles says how many files and directories belong to a number.
type OwnedFiles struct {
	Files uint64 `json:"files"`
	// Complete is false if there can be more: the search took too long, or
	// something could not be read.
	Complete bool `json:"complete"`
	// Datasets are those with the most files.
	Datasets []DatasetFiles `json:"datasets"`
	// Unknown are datasets that do not tell, above all encrypted ones whose
	// key is not loaded.
	Unknown []string `json:"unknown"`
}

// DatasetFiles is the count of one dataset.
type DatasetFiles struct {
	Dataset string `json:"dataset"`
	Files   uint64 `json:"files"`
}

// usage is what ZFS knows about a number in one dataset.
type usage struct {
	files uint64
	// owns: there is something, also if the number of files is not known.
	owns, known, counted bool
}

// The properties of ZFS for a user or a group: space and number of files.
func usageProps(kind string, n uint32) []string {
	id := "@" + strconv.FormatUint(uint64(n), 10)
	return []string{kind + "used" + id, kind + "objused" + id}
}

func zfsUsageArgs(props []string) []string {
	return []string{"get", "-Hp", "-t", "filesystem", "-o", "name,property,value", strings.Join(props, ",")}
}

// zfsUsage asks ZFS about properties from usageProps. The result maps
// "user@10000" to the datasets. Without ZFS it is empty.
func (s *Service) zfsUsage(ctx context.Context, props []string) (map[string]map[string]usage, error) {
	if !s.ZFS() {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, zfsTimeout)
	defer cancel()
	out, err := s.runner.Run(ctx, zfs.ZfsPath, zfsUsageArgs(props)...)
	if err != nil {
		return nil, err
	}
	return parseUsage(out)
}

func parseUsage(out []byte) (map[string]map[string]usage, error) {
	all := map[string]map[string]usage{}
	for line := range strings.Lines(string(out)) {
		f := strings.Split(strings.TrimRight(line, "\n"), "\t")
		if len(f) != 3 {
			return nil, fmt.Errorf("zfs get: unexpected line %q", line)
		}
		prop, id, _ := strings.Cut(f[1], "@")
		kind, objects := strings.CutSuffix(prop, "objused")
		if !objects {
			kind = strings.TrimSuffix(prop, "used")
		}
		key := kind + "@" + id
		if all[key] == nil {
			all[key] = map[string]usage{}
		}
		u := all[key][f[0]]
		if f[2] != "-" {
			n, err := strconv.ParseUint(f[2], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("zfs get: unexpected value %q", f[2])
			}
			u.known = true
			u.owns = u.owns || n > 0
			if objects {
				u.files, u.counted = n, true
			}
		}
		all[key][f[0]] = u
	}
	return all, nil
}

// owned counts what belongs to a user or group ("user" or "group").
func (s *Service) owned(ctx context.Context, kind string, n uint32) OwnedFiles {
	o := OwnedFiles{Complete: true, Datasets: []DatasetFiles{}, Unknown: []string{}}
	all, err := s.zfsUsage(ctx, usageProps(kind, n))
	if err != nil {
		s.Log.Warn("counting the files of an account with zfs failed", "error", err)
		o.Complete = false
	}
	for name, u := range all[kind+"@"+strconv.FormatUint(uint64(n), 10)] {
		switch {
		case u.counted && u.files > 0:
			o.Files += u.files
			o.Datasets = append(o.Datasets, DatasetFiles{Dataset: name, Files: u.files})
		case !u.known || u.owns && !u.counted:
			o.Unknown = append(o.Unknown, name)
		}
	}
	slices.SortFunc(o.Datasets, func(a, b DatasetFiles) int {
		if a.Files != b.Files {
			if a.Files > b.Files {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Dataset, b.Dataset)
	})
	slices.Sort(o.Unknown)
	if len(o.Datasets) > maxOwners {
		o.Datasets = o.Datasets[:maxOwners]
	}

	found, complete := s.find(ctx, kind, n)
	o.Files += found
	o.Complete = o.Complete && complete && len(o.Unknown) == 0
	return o
}

// find searches the local file systems that are not ZFS, each without those
// mounted below it. find follows no symbolic links. It writes one byte per file,
// so a search that was stopped still says how many it found.
func (s *Service) find(ctx context.Context, kind string, n uint32) (found uint64, complete bool) {
	data, err := os.ReadFile(s.mountinfo)
	if err != nil {
		s.Log.Warn("reading the mounted file systems failed", "error", err)
		return 0, false
	}
	mounts := searchMounts(data)
	if len(mounts) == 0 {
		return 0, true
	}
	ctx, cancel := context.WithTimeout(ctx, findTimeout)
	defer cancel()
	out, err := s.runner.Run(ctx, FindPath, findArgs(mounts, kind, n)...)
	if err != nil {
		var ce *sysexec.CommandError
		// 1 is normal: a file vanished during the search.
		if !errors.As(err, &ce) || ce.ExitCode != 1 && ctx.Err() == nil {
			s.Log.Warn("searching for the files of an account failed", "error", err)
		}
	}
	return uint64(len(out)), err == nil
}

func findArgs(mounts []string, kind string, n uint32) []string {
	test := map[string]string{"user": "-uid", "group": "-gid"}[kind]
	return append(slices.Clone(mounts), "-xdev", test, strconv.FormatUint(uint64(n), 10), "-printf", "x")
}

// searchTypes are the local file systems with owners besides ZFS. Everything
// else is virtual, on another computer, or knows no owners.
var searchTypes = []string{"ext2", "ext3", "ext4", "xfs", "btrfs", "f2fs", "jfs", "bcachefs"}

// searchMounts returns where each of these file systems is mounted, once.
func searchMounts(mountinfo []byte) []string {
	type mount struct{ root, point string }
	seen := map[string]mount{}
	for line := range bytes.Lines(mountinfo) {
		// 36 35 98:0 /root /mountpoint options [tags] - type source options
		before, after, ok := strings.Cut(string(line), " - ")
		f, t := strings.Fields(before), strings.Fields(after)
		if !ok || len(f) < 6 || len(t) < 1 || !slices.Contains(searchTypes, t[0]) {
			continue
		}
		m := mount{root: unescape(f[3]), point: unescape(f[4])}
		if !strings.HasPrefix(m.point, "/") {
			continue
		}
		key := f[2]
		if t[0] == "btrfs" {
			key += m.root // subvolumes are searched on their own
		}
		// Bind mounts show a file system again; its root shows all of it.
		if old, ok := seen[key]; !ok || len(m.root) < len(old.root) {
			seen[key] = m
		}
	}
	var points []string
	for _, m := range seen {
		points = append(points, m.point)
	}
	slices.Sort(points)
	return points
}

// unescape decodes the octal escapes in mountinfo, e.g. "\040" for a space.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// numberUse says what speaks against giving out a free number again.
type numberUse struct {
	// datasets have files of it, unknown ones do not tell.
	datasets, unknown []string
}

// numberUses asks ZFS who owns files, for both users and groups: an account
// gets the same number for its group.
func (s *Service) numberUses(ctx context.Context, numbers []uint32) (map[uint32]numberUse, error) {
	var props []string
	for _, n := range numbers {
		props = append(props, usageProps("user", n)...)
		props = append(props, usageProps("group", n)...)
	}
	all, err := s.zfsUsage(ctx, props)
	if err != nil {
		return nil, err
	}
	uses := map[uint32]numberUse{}
	for _, n := range numbers {
		var use numberUse
		for _, kind := range []string{"user", "group"} {
			for name, u := range all[kind+"@"+strconv.FormatUint(uint64(n), 10)] {
				if u.owns {
					use.datasets = append(use.datasets, name)
				} else if !u.known {
					use.unknown = append(use.unknown, name)
				}
			}
		}
		slices.Sort(use.datasets)
		slices.Sort(use.unknown)
		use.datasets, use.unknown = slices.Compact(use.datasets), slices.Compact(use.unknown)
		uses[n] = use
	}
	return uses, nil
}

// pickNumber returns the first number from FirstNumber on that no account or
// group has or had and that owns no files.
func (s *Service) pickNumber(ctx context.Context, w *world) (uint32, numberUse, *Error) {
	for n := uint32(FirstNumber); n <= MaxNumber; {
		var batch []uint32
		for ; n <= MaxNumber && len(batch) < numberBatch; n++ {
			if _, used := w.reg.usedBy(n); used || w.sys.numberUsed(n) {
				continue
			}
			taken, err := s.names.numberTaken(n)
			if err != nil {
				return 0, numberUse{}, s.internal("looking up a number failed", err)
			}
			if !taken {
				batch = append(batch, n)
			}
		}
		if len(batch) == 0 {
			break
		}
		uses, err := s.numberUses(ctx, batch)
		if err != nil {
			s.Log.Warn("checking with zfs who owns files failed", "error", err)
			return 0, numberUse{}, &Error{status: 500, Code: CodeNumberCheck}
		}
		for _, c := range batch {
			if len(uses[c].datasets) == 0 {
				return c, uses[c], nil
			}
		}
	}
	return 0, numberUse{}, refuse(409, CodeNoNumber)
}
