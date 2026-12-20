// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"path"
	"sort"
	"strings"

	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// PoolVdev is a leaf vdev of a ZFS pool with the path zpool reports.
type PoolVdev struct {
	Pool  string
	Class string
	Vdev  string // top-level vdev, e.g. mirror-0
	Path  string // e.g. /dev/disk/by-id/ata-…-part1 or /var/tmp/file
	State string
}

// PoolVdevsFromZFS lists the leaf vdevs of all pools. Pool data that is
// stale (reading failed) is not used: the mapping is shown as unknown
// rather than from old data.
func PoolVdevsFromZFS(st zfs.Status) []PoolVdev {
	if !st.Available || st.Error != "" {
		return nil
	}
	var out []PoolVdev
	for _, p := range st.Pools {
		for _, g := range p.VdevGroups {
			for _, top := range g.Vdevs {
				collectLeaves(p.Name, g.Class, top.Name, top, &out, 0)
			}
		}
	}
	return out
}

func collectLeaves(pool, class, topName string, v zfs.Vdev, out *[]PoolVdev, depth int) {
	if len(v.Children) == 0 || depth > 8 {
		if v.Path != "" {
			*out = append(*out, PoolVdev{Pool: pool, Class: class, Vdev: topName, Path: v.Path, State: v.State})
		}
		return
	}
	for _, c := range v.Children {
		collectLeaves(pool, class, topName, c, out, depth+1)
	}
}

// mapPools assigns pool vdevs to drives. A vdev path (by-id symlink, a
// partition, a mapper device) is resolved with eval (filepath.EvalSymlinks)
// and matched against the paths of each drive and all its descendants.
// Vdevs outside /dev (file-backed) and unresolvable paths (missing
// devices) are not drives and are skipped.
func mapPools(disks []disk, vdevs []PoolVdev, eval func(string) (string, error)) map[string][]PoolUse {
	idx := map[string]string{}
	for _, dk := range disks {
		for _, m := range dk.Members {
			idx[m] = dk.Name
			if r, err := eval(m); err == nil {
				idx[r] = dk.Name
			}
		}
	}
	uses := map[string][]PoolUse{}
	for _, v := range vdevs {
		if !strings.HasPrefix(v.Path, "/dev/") {
			continue
		}
		name, ok := idx[v.Path]
		if !ok {
			r, err := eval(v.Path)
			if err != nil {
				continue
			}
			if name, ok = idx[r]; !ok {
				continue
			}
		}
		uses[name] = append(uses[name], PoolUse{
			Pool: v.Pool, Class: v.Class, Vdev: v.Vdev, Device: path.Base(v.Path), State: v.State,
		})
	}
	for _, u := range uses {
		sort.SliceStable(u, func(i, j int) bool { return u[i].Pool < u[j].Pool })
	}
	return uses
}
