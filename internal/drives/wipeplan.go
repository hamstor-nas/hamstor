// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// What can be wiped, what is on it, and the commands. A drive that is in use
// in any way is refused; when in doubt it is in use.

// Reasons why a drive cannot be wiped, besides those of the candidates.
const (
	NotSwap = "swap"
	// NotEFI: it has the EFI partition this machine was started from.
	NotEFI = "efi_partition"
	// NotEFIUnknown: it has an EFI partition, and the one this machine was
	// started from is not known.
	NotEFIUnknown = "efi_unknown"
	// NotKnown: its use could not be determined.
	NotKnown = "state_unknown"
	// NotLargeEnough: smaller than what is overwritten.
	NotLargeEnough = "too_small_to_wipe"
)

const (
	espGPT = "c12a7328-f81f-11d2-ba4b-00a0c93ec93b"
	espMBR = "0xef"
)

// extended partitions of an MBR only hold other partitions; the kernel shows
// 1 KiB of them.
var extended = map[string]bool{"0x5": true, "0xf": true, "0x85": true}

// partitions returns the partitions of a disk, without extended ones.
func partitions(dev candidateDev) []candidateDev {
	var out []candidateDev
	for _, c := range dev.Children {
		if c.Type == "part" && !extended[strings.ToLower(deref(c.PartType))] {
			out = append(out, c)
		}
	}
	return out
}

// wipeUse is what a drive is used for now.
type wipeUse struct {
	system, swap, mounted bool
	holder                string // type of the first device on top of it
	efi                   string // NotEFI, NotEFIUnknown or ""
}

func (u *wipeUse) collect(d candidateDev, top bool, boot bootPart, depth int) error {
	if depth > 16 {
		return errors.New("device tree too deep")
	}
	mounts, err := d.mounts()
	if err != nil {
		return err
	}
	for _, m := range mounts {
		switch {
		case m == "[SWAP]":
			u.swap = true
		case isSystemMount(m):
			u.system = true
		default:
			u.mounted = true
		}
	}
	pt := strings.ToLower(deref(d.PartType))
	if r := boot.refuses(deref(d.PartUUID), pt == espGPT || pt == espMBR); r != "" && u.efi != NotEFI {
		u.efi = r
	}
	// Anything but a partition directly on the disk is LVM, md, LUKS,
	// multipath or another layer that holds it.
	if !top && (d.Type != "part" || depth > 1) && u.holder == "" {
		u.holder = signatureType(d.Type)
	}
	for _, c := range d.Children {
		if err := u.collect(c, false, boot, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// wipeReason returns why a drive cannot be wiped ("" if it can) and a detail
// (pool name, kind of the layer on top).
func (s *Service) wipeReason(t *tree, dk disk, pools []PoolUse, poolsKnown bool) (string, string) {
	dev, ok := t.devs[dk.Name]
	var u wipeUse
	if !ok || u.collect(dev, true, s.boot.onDrives(t.devs), 0) != nil {
		return NotKnown, ""
	}
	switch {
	case u.system:
		return NotSystemDisk, ""
	case u.swap:
		return NotSwap, ""
	case len(pools) > 0:
		return NotInPool, pools[0].Pool
	case u.mounted:
		return NotMounted, ""
	case u.holder != "":
		return NotInUse, u.holder
	case u.efi != "":
		return u.efi, ""
	case !poolsKnown:
		return NotKnown, ""
	case dev.RO.v:
		return NotReadOnly, ""
	case dk.Size == 0:
		return NotMedium, ""
	case dk.Size < 2*zeroSize:
		return NotLargeEnough, ""
	case t.byID[dk.Path] == "":
		return NotByID, ""
	}
	for _, p := range partitions(dev) {
		if t.partByID(dk, p) == "" {
			return NotByID, ""
		}
	}
	return "", ""
}

// partByID is the by-id path of a partition, built from the same name as
// the one of its disk; "" if there is none.
func (t *tree) partByID(dk disk, p candidateDev) string {
	for _, path := range t.parts[p.Path] {
		if strings.HasPrefix(path, t.byID[dk.Path]+"-part") {
			return path
		}
	}
	return ""
}

// wipeInfo is the entry in the drive list. t is nil if it could not be read.
func (s *Service) wipeInfo(t *tree, dk disk, pools []PoolUse, poolsKnown bool) WipeInfo {
	w := WipeInfo{Found: []Signature{}}
	if t == nil {
		w.Reason = NotKnown
		return w
	}
	w.ID = opaqueID(t.byID[dk.Path])
	w.Reason, w.Detail = s.wipeReason(t, dk, pools, poolsKnown)
	w.Allowed = w.Reason == ""
	dev := t.devs[dk.Name]
	w.Found = signatures(dev, nil)
	w.Empty = w.Reason != NotKnown && w.Reason != NotMedium && len(pools) == 0 && len(w.Found) == 0 && len(dev.Children) == 0
	return w
}

var signaturePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.+-]{0,31}$`)

// signatureType is a name from lsblk or wipefs as it may be shown and logged.
func signatureType(s string) string {
	if !signaturePattern.MatchString(s) {
		return "unknown"
	}
	return s
}

const (
	sigPartition = "partition"
	sigZFS       = "zfs_member"
)

func signature(device, typ, label string) Signature {
	s := Signature{Device: device, Type: signatureType(typ)}
	if typ == sigZFS && zfs.ValidPoolName(label) {
		s.Pool = label // libblkid takes the pool name as the label
	}
	return s
}

// signatures lists what is on a disk: what lsblk knows, plus what wipefs
// found on the devices (by kernel name; nil if it was not asked).
func signatures(dev candidateDev, probed map[string][]Signature) []Signature {
	out := []Signature{}
	add := func(d candidateDev, typ string) bool {
		first := len(out)
		known := func(typ string) bool {
			for _, o := range out[first:] {
				if o.Type == typ {
					return true
				}
			}
			return false
		}
		if typ != "" {
			out = append(out, signature(d.Name, typ, ""))
		}
		if fs := deref(d.Fstype); fs != "" {
			out = append(out, signature(d.Name, fs, deref(d.Label)))
		}
		for _, p := range probed[d.Name] {
			// Every GPT has a protective MBR.
			if !known(p.Type) && !(p.Type == "PMBR" && known("gpt")) {
				out = append(out, p)
			}
		}
		return len(out) > first
	}
	add(dev, deref(dev.PTType))
	for _, p := range partitions(dev) {
		if !add(p, "") { // the PTTYPE of a partition is the one of the disk
			out = append(out, Signature{Device: p.Name, Type: sigPartition})
		}
	}
	return out
}

// signatureTypes are the types without repetition, for the logs.
func signatureTypes(list []Signature) string {
	var types []string
	seen := map[string]bool{}
	for _, s := range list {
		if !seen[s.Type] {
			seen[s.Type] = true
			types = append(types, s.Type)
		}
	}
	if len(types) == 0 {
		return "none"
	}
	return strings.Join(types, ",")
}

// parseWipefs reads the output of probeCommand for the devices. wipefs names
// a device like the path it was given, so the by-id names are mapped back to
// kernel names here. GPT comes first, so that its protective MBR is
// recognized.
func parseWipefs(out []byte, devices ...wipeDevice) (map[string][]Signature, error) {
	names := map[string]string{}
	for _, d := range devices {
		names[filepath.Base(d.byID)] = d.name
	}
	res := map[string][]Signature{}
	var v struct {
		Signatures []struct {
			Device string  `json:"device"`
			Type   string  `json:"type"`
			Label  *string `json:"label"`
		} `json:"signatures"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, fmt.Errorf("parse wipefs output: %w", err)
	}
	for _, gpt := range []bool{true, false} {
		for _, s := range v.Signatures {
			name, ok := names[s.Device]
			if !ok {
				return nil, errors.New("parse wipefs output: unexpected device")
			}
			if (s.Type == "gpt") == gpt {
				res[name] = append(res[name], signature(name, s.Type, deref(s.Label)))
			}
		}
	}
	return res, nil
}

// Programs for wiping (Debian 13).
const (
	WipefsPath   = "/usr/sbin/wipefs"
	DDPath       = "/usr/bin/dd"
	BlockdevPath = "/usr/sbin/blockdev"
	UdevadmPath  = "/usr/bin/udevadm"
)

// zeroSize is how much is overwritten at the start and at the end of a disk:
// all of the standard places of partition tables and of the ZFS labels of a
// pool that used the whole disk.
const zeroSize = 16 << 20

// command is one program run with fixed arguments.
type command struct {
	path string
	args []string
}

// wipeDevice is the disk or a partition in the commands.
type wipeDevice struct {
	name string // kernel name
	byID string
	zfs  bool // has a ZFS label
}

var settle = command{UdevadmPath, []string{"settle", "--timeout=10"}}

// probeCommand only reads.
func probeCommand(disk wipeDevice, parts []wipeDevice) command {
	args := []string{"--json", "--output", "DEVICE,TYPE,LABEL", disk.byID}
	for _, p := range parts {
		args = append(args, p.byID)
	}
	return command{WipefsPath, args}
}

func rereadCommand(disk wipeDevice) command {
	return command{BlockdevPath, []string{"--rereadpt", disk.byID}}
}

// wipeCommands returns the commands in their order: the partitions first,
// while they still exist. wipefs is not forced, so it refuses a device that
// something holds. The device paths start with ByIDDir, all else is fixed.
func wipeCommands(disk wipeDevice, size uint64, parts []wipeDevice) []command {
	var c []command
	label := func(d wipeDevice) {
		if d.zfs {
			c = append(c, command{zfs.ZpoolPath, []string{"labelclear", "-f", d.byID}})
		}
	}
	for _, p := range parts {
		label(p)
		c = append(c, command{WipefsPath, []string{"--all", p.byID}})
	}
	if len(parts) > 0 {
		c = append(c, settle)
	}
	label(disk)
	zero := func(offset uint64) command {
		return command{DDPath, []string{"if=/dev/zero", "of=" + disk.byID, "bs=1M", "count=" + strconv.Itoa(zeroSize>>20),
			"seek=" + strconv.FormatUint(offset, 10), "oflag=seek_bytes", "conv=nocreat,fsync", "status=none"}}
	}
	return append(c, command{WipefsPath, []string{"--all", disk.byID}}, zero(0), zero(size-zeroSize), settle, rereadCommand(disk), settle)
}
