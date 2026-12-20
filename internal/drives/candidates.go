// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// Disks as possible devices for `zpool create` and `zpool replace`. Only whole, clean
// disks with a stable by-id path are eligible: no partitions, no
// filesystem or other signature, no mountpoints, not part of a pool, not
// the system disk. When in doubt a disk is not eligible. The list is read
// from lsblk for every call and does not need smartctl.

// ByIDDir holds the stable names of the disks.
const ByIDDir = "/dev/disk/by-id"

// Reasons why a disk cannot be used as a new device.
const (
	NotSystemDisk     = "system_disk"
	NotInPool         = "in_pool"
	NotMounted        = "mounted"
	NotZFSLabel       = "zfs_label"
	NotEncrypted      = "luks"
	NotPartitions     = "has_partitions"
	NotSignature      = "has_signature"
	NotPartitionTable = "has_partition_table"
	NotInUse          = "in_use"
	NotReadOnly       = "read_only"
	NotMedium         = "no_medium"
	NotByID           = "no_by_id"
)

// systemMounts are the mountpoints (with everything below them) that make
// a disk the system disk; swap counts too.
var systemMounts = []string{"/boot", "/efi", "/usr", "/var", "/opt", "/etc"}

type candidateDev struct {
	lsblkDev
	PTType   *string        `json:"pttype"`
	RO       flexBool       `json:"ro"`
	LogSec   flexUint       `json:"log-sec"`
	Label    *string        `json:"label"`
	PartType *string        `json:"parttype"`
	PartUUID *string        `json:"partuuid"`
	Children []candidateDev `json:"children"`
}

// mounts returns the mountpoints. Anything that is not a list of strings,
// a string or null is an error, never "not mounted".
func (d candidateDev) mounts() ([]string, error) {
	raw := bytes.TrimSpace(d.Mountpoints)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var list []*string
	if err := json.Unmarshal(raw, &list); err != nil {
		var one string
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, errors.New("unreadable mountpoints")
		}
		list = []*string{&one}
	}
	var out []string
	for _, m := range list {
		if m != nil && *m != "" {
			out = append(out, *m)
		}
	}
	return out, nil
}

func isSystemMount(m string) bool {
	if m == "/" || m == "[SWAP]" {
		return true
	}
	for _, s := range systemMounts {
		if m == s || strings.HasPrefix(m, s+"/") {
			return true
		}
	}
	return false
}

// usage is what a disk and everything on it is used for.
type usage struct {
	system, mounted, zfsLabel, luks, partitions, partTable, holders, readOnly bool

	fstype string // first other signature
}

func (u *usage) collect(d candidateDev, top bool, depth int) error {
	if depth > 16 {
		return errors.New("device tree too deep")
	}
	mounts, err := d.mounts()
	if err != nil {
		return err
	}
	for _, m := range mounts {
		u.mounted = true
		u.system = u.system || isSystemMount(m)
	}
	switch fs := deref(d.Fstype); {
	case fs == "":
	case fs == "zfs_member":
		u.zfsLabel = true
	case fs == "crypto_LUKS":
		u.luks = true
	case u.fstype == "":
		u.fstype = cleanText(fs)
	}
	if top {
		u.readOnly = d.RO.v
		u.partTable = deref(d.PTType) != ""
	} else if d.Type == "part" {
		u.partitions = true
	} else {
		u.holders = true
	}
	for _, c := range d.Children {
		if err := u.collect(c, false, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// reason returns why a disk is not eligible, the most telling reason
// first, and a detail (pool name or signature).
func (u usage) reason(size uint64, pools []PoolUse, byID string) (string, string) {
	switch {
	case u.system:
		return NotSystemDisk, ""
	case len(pools) > 0:
		return NotInPool, pools[0].Pool
	case u.mounted:
		return NotMounted, ""
	case u.zfsLabel:
		return NotZFSLabel, ""
	case u.luks:
		return NotEncrypted, ""
	case u.partitions:
		return NotPartitions, ""
	case u.fstype != "":
		return NotSignature, u.fstype
	case u.holders:
		return NotInUse, ""
	case u.partTable:
		return NotPartitionTable, ""
	case u.readOnly:
		return NotReadOnly, ""
	case size == 0:
		return NotMedium, ""
	case byID == "":
		return NotByID, ""
	}
	return "", ""
}

// byIDPattern is a by-id name as it may go into a command and its preview.
var byIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:+=@-]{0,254}$`)

var partSuffix = regexp.MustCompile(`-part[0-9]+$`)

// byIDRank orders the names of one disk: wwn first, then the names built
// from model and serial number, then the NVMe EUI. Other names (dm, md,
// lvm) are not used.
func byIDRank(name string) int {
	switch {
	case strings.HasPrefix(name, "wwn-"):
		return 0
	case strings.HasPrefix(name, "nvme-eui."), strings.HasPrefix(name, "nvme-nguid."), strings.HasPrefix(name, "nvme-uuid."):
		return 2
	}
	for _, p := range []string{"ata-", "nvme-", "scsi-", "usb-", "virtio-", "mmc-"} {
		if strings.HasPrefix(name, p) {
			return 1
		}
	}
	return -1
}

// byIDNames maps resolved device paths to the preferred by-id path of the
// whole disk.
func byIDNames(dir string, names []string, eval func(string) (string, error)) map[string]string {
	best := map[string]string{}
	sort.Strings(names)
	for _, n := range names {
		rank := byIDRank(n)
		if rank < 0 || !byIDPattern.MatchString(n) || partSuffix.MatchString(n) {
			continue
		}
		dev, err := eval(filepath.Join(dir, n))
		if err != nil {
			continue
		}
		if cur, ok := best[dev]; !ok || rank < byIDRank(filepath.Base(cur)) {
			best[dev] = filepath.Join(dir, n)
		}
	}
	return best
}

// partNames maps resolved device paths to the by-id paths of a partition.
func partNames(dir string, names []string, eval func(string) (string, error)) map[string][]string {
	out := map[string][]string{}
	for _, n := range names {
		if byIDRank(n) < 0 || !byIDPattern.MatchString(n) || !partSuffix.MatchString(n) {
			continue
		}
		if dev, err := eval(filepath.Join(dir, n)); err == nil {
			out[dev] = append(out[dev], filepath.Join(dir, n))
		}
	}
	return out
}

func readDirNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil // no disk has a stable name
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, err
}

// clearType is the type of a disk for decisions (autotrim): "ssd" only if
// the kernel agrees that nothing rotates, and memory cards are "unknown".
// S.M.A.R.T. data is taken from the cache only, smartctl is not run.
func (s *Service) clearType(dk disk) string {
	s.mu.Lock()
	var data *smartJSON
	if e := s.cache[dk.Name]; e != nil {
		data = e.res.data
	}
	s.mu.Unlock()
	t := driveType(dk, data)
	if t == TypeSSD && (dk.Rota == nil || *dk.Rota || strings.HasPrefix(dk.Name, "mmcblk")) {
		return TypeUnknown
	}
	return t
}

// opaqueID is the ID of a disk for the client. It is stable: a kernel name
// that moved to another disk meanwhile cannot be hit.
func opaqueID(byID string) string {
	if byID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(byID))
	return hex.EncodeToString(sum[:8])
}

// tree is everything lsblk and /dev/disk/by-id say about the disks.
type tree struct {
	disks []disk
	devs  map[string]candidateDev // by kernel name
	byID  map[string]string       // device path to by-id path of a disk
	parts map[string][]string     // device path to by-id paths of a partition
}

func (s *Service) readTree(ctx context.Context) (*tree, error) {
	out, err := s.runner.Run(ctx, s.lsblkPath, lsblkArgs...)
	if err != nil {
		return nil, err
	}
	disks, err := parseLsblk(out)
	if err != nil {
		return nil, err
	}
	return s.newTree(out, disks)
}

func (s *Service) newTree(lsblk []byte, disks []disk) (*tree, error) {
	var raw struct {
		Blockdevices []candidateDev `json:"blockdevices"`
	}
	if err := json.Unmarshal(lsblk, &raw); err != nil {
		return nil, fmt.Errorf("parse lsblk output: %w", err)
	}
	names, err := s.byIDList()
	if err != nil {
		return nil, fmt.Errorf("read by-id names: %w", err)
	}
	t := &tree{disks: disks, devs: map[string]candidateDev{}, byID: byIDNames(ByIDDir, names, s.eval), parts: partNames(ByIDDir, names, s.eval)}
	for _, d := range raw.Blockdevices {
		t.devs[d.Name] = d
	}
	return t, nil
}

// Disks lists all disks for the device actions of the pools module. st is
// the fresh state of all pools.
func (s *Service) Disks(ctx context.Context, st zfs.Status) ([]zfs.Disk, error) {
	t, err := s.readTree(ctx)
	if err != nil {
		return nil, err
	}
	uses := mapPools(t.disks, PoolVdevsFromZFS(st), s.eval)

	res := make([]zfs.Disk, 0, len(t.disks))
	for _, dk := range t.disks {
		dev, byID := t.devs[dk.Name], t.byID[dk.Path]
		d := zfs.Disk{Name: dk.Name, Model: dk.Model, Serial: dk.Serial, Size: dk.Size, Members: dk.Members, ID: opaqueID(byID), ByID: byID,
			Type: s.clearType(dk), USB: dk.Tran == "usb", LogicalSector: dev.LogSec.v}
		var u usage
		if err := u.collect(dev, true, 0); err != nil {
			return nil, fmt.Errorf("lsblk: %s: %w", dk.Name, err)
		}
		d.Reason, d.Detail = u.reason(dk.Size, uses[dk.Name], d.ByID)
		switch d.Reason {
		case NotZFSLabel, NotEncrypted, NotPartitions, NotSignature, NotPartitionTable:
			why, _ := s.wipeReason(t, dk, uses[dk.Name], st.Error == "")
			d.Wipeable = why == ""
		}
		res = append(res, d)
	}
	return res, nil
}
