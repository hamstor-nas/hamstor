// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"regexp"
	"strconv"

	"github.com/hamstor-nas/hamstor/internal/driveid"
	"github.com/hamstor-nas/hamstor/internal/drives"
	"github.com/hamstor-nas/hamstor/internal/sysinfo"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// maxDevices limits the device lines of a pool in a mail.
const maxDevices = 10

func obs(typ, key, object string) observation {
	return observation{condition: condition{Alert: Alert{Type: typ, Object: object, Reasons: []Reason{}}, Key: key}}
}

// observePools turns a pool status into observations; ok is false if the
// state is not known (ZFS not available, read error, stale data). known are the
// drives behind the devices (rememberDevices).
func observePools(st zfs.Status, known map[string]poolDevice) (list []observation, ok bool) {
	if !st.Available || st.Error != "" || st.StaleSince != nil {
		return nil, false
	}
	for _, p := range st.Pools {
		list = append(list, poolState(p, known), poolErrors(p, known))
	}
	return list, true
}

func poolState(p zfs.Pool, known map[string]poolDevice) observation {
	o := obs(TypePoolState, p.Name, p.Name)
	switch p.Health {
	case zfs.HealthOnline:
		o.result = isClear
		return o
	case zfs.HealthUnknown:
		return o
	case zfs.HealthDegraded:
		o.Severity = SeverityWarning
	default:
		o.Severity = SeverityCritical
	}
	o.result = isActive
	o.Reasons = []Reason{{Code: "pool_state", Params: map[string]string{"state": p.Health}}}
	walkVdevs(p, known, func(v zfs.Vdev, d device) {
		switch v.State {
		case zfs.HealthOnline, zfs.HealthAvail, zfs.HealthInUse:
		default:
			d.State = v.State
			o.addDevice(d)
		}
	})
	return o
}

func poolErrors(p zfs.Pool, known map[string]poolDevice) observation {
	o := obs(TypePoolErrors, p.Name, p.Name)
	// Counters of devices, and of groups: with raidz, checksum errors can
	// show up at the group only.
	var dev, group [3]uint64
	walkVdevs(p, known, func(v zfs.Vdev, d device) {
		n := [3]uint64{deref(v.ReadErrors), deref(v.WriteErrors), deref(v.ChecksumErrors)}
		if n == [3]uint64{} {
			return
		}
		sum := &dev
		if len(v.Children) > 0 {
			sum = &group
		}
		for i := range n {
			sum[i] += n[i]
		}
		d.Errors = &n
		o.addDevice(d)
	})
	if dev == [3]uint64{} {
		dev = group
	}
	o.result = isClear
	if dev != [3]uint64{} {
		o.result, o.Severity = isActive, SeverityWarning
		o.Reasons = append(o.Reasons, Reason{Code: "device_errors", Params: map[string]string{
			"read": utoa(dev[0]), "write": utoa(dev[1]), "checksum": utoa(dev[2])}})
	}
	if n := deref(p.DataErrors); n > 0 {
		o.result, o.Severity = isActive, SeverityCritical
		o.Reasons = append(o.Reasons, Reason{Code: "data_errors", Params: map[string]string{"count": utoa(n)}})
	}
	return o
}

// addDevice adds a device line; one more than maxDevices marks that there are
// others.
func (o *observation) addDevice(d device) {
	if len(o.Devices) <= maxDevices {
		o.Devices = append(o.Devices, d)
	}
}

// walkVdevs calls f for every vdev, with its name and position for a mail.
func walkVdevs(p zfs.Pool, known map[string]poolDevice, f func(zfs.Vdev, device)) {
	var walk func(parent string, vs []zfs.Vdev)
	walk = func(parent string, vs []zfs.Vdev) {
		for i, v := range vs {
			d := device{Vdev: parent, Number: i + 1, GUID: v.GUID}
			switch {
			case len(v.Children) > 0:
				d.Group = true
				if d.Name = groupName(v.Name); d.Name == "" {
					d.Name = v.Type
				}
			case v.Type == "file":
				d.Name = driveid.Scrub(v.Name)
			default:
				k, ok := known[deviceKey(p.Name, path.Base(v.Path))]
				if !ok && kernelNamePattern.MatchString(v.Name) {
					k.name = v.Name
				}
				d.Name, d.SerialEnd = k.name, k.serialEnd
			}
			f(v, d)
			walk(d.Name, v.Children)
		}
	}
	for _, g := range p.VdevGroups {
		parent := ""
		if g.Class != zfs.ClassData {
			parent = g.Class
		}
		walk(parent, g.Vdevs)
	}
}

// Names of vdevs that may appear in a mail: groups and kernel names. Every
// other name can be a by-id name or a label with a serial number.
var (
	groupPattern      = regexp.MustCompile(`^(mirror|raidz[1-3]|draid[1-3][0-9:cds]*|spare|replacing)-[0-9]+$`)
	kernelNamePattern = regexp.MustCompile(`^(sd[a-z]{1,4}|vd[a-z]{1,4}|xvd[a-z]{1,4}|nvme[0-9]+n[0-9]+p?|mmcblk[0-9]+p?|dm-|md|loop)[0-9]*$`)
)

func groupName(name string) string {
	if groupPattern.MatchString(name) {
		return name
	}
	return ""
}

func deviceKey(pool, device string) string { return pool + "/" + device }

// rememberDevices adds the pool devices of the drives to known. Old entries
// stay: a drive that fails is often gone from the list when the pool reports it.
func rememberDevices(list []drives.Drive, known map[string]poolDevice) {
	for _, d := range list {
		for _, u := range d.Pools {
			known[deviceKey(u.Pool, u.Device)] = poolDevice{name: d.ID, serialEnd: driveid.Short(d.Serial)}
		}
	}
}

func places(d drives.Drive) (list []place) {
	for _, u := range d.Pools {
		list = append(list, place{Pool: u.Pool, Vdev: groupName(u.Vdev)})
	}
	return list
}

func deref(v *uint64) uint64 {
	if v == nil {
		return 0
	}
	return *v
}

func utoa(v uint64) string { return strconv.FormatUint(v, 10) }

// maxSnapshots limits the snapshots named in an alert.
const maxSnapshots = 10

// observePolicies turns the state of the snapshot policies into observations.
// A policy that is off has none, so its alerts end.
func observePolicies(list []zfs.PolicyStatus) (out []observation) {
	for _, p := range list {
		if !p.Enabled {
			continue
		}
		orphaned := obs(TypeSnapshotOrphaned, p.ID, p.Dataset)
		orphaned.result = isClear
		if p.Orphaned {
			orphaned.raise(Reason{Code: "snapshot_dataset_missing"})
			out = append(out, orphaned)
			continue // the other alerts end as well
		}
		missing, retention := obs(TypeSnapshotMissing, p.ID, p.Dataset), obs(TypeSnapshotRetention, p.ID, p.Dataset)
		missing.result, retention.result = isClear, isClear
		if p.Missing && p.LastRun != nil {
			missing.raise(missingReason(p.LastRun))
		}
		for i, b := range p.Blocked {
			if i == maxSnapshots {
				retention.raise(Reason{Code: "snapshot_more_blocked", Params: map[string]string{"count": strconv.Itoa(len(p.Blocked) - i)}})
				break
			}
			retention.raise(blockedReason(b))
		}
		out = append(out, missing, retention, orphaned)
	}
	return out
}

// raise adds a reason to an alert with the severity warning.
func (o *observation) raise(r Reason) {
	o.result, o.Severity = isActive, SeverityWarning
	o.Reasons = append(o.Reasons, r)
}

// missingReason says why a snapshot was skipped or failed.
func missingReason(r *zfs.PolicyRun) Reason {
	switch r.Code {
	case zfs.CodeLowSpace:
		return Reason{Code: "snapshot_low_space", Params: map[string]string{"free": r.Detail}}
	case zfs.CodePoolNotOnline:
		return Reason{Code: "snapshot_pool_not_online", Params: map[string]string{"state": r.Detail}}
	case zfs.CodePoolReadOnly:
		return Reason{Code: "snapshot_pool_read_only"}
	case zfs.CodePoolNotFound:
		return Reason{Code: "snapshot_pool_missing"}
	case zfs.CodeActionInProgress:
		return Reason{Code: "snapshot_pool_busy"}
	case zfs.CodeUnavailable:
		return Reason{Code: "snapshot_zfs_unavailable"}
	case zfs.CodeCommandFailed:
		return Reason{Code: "snapshot_read_failed"}
	}
	return Reason{Code: "snapshot_failed", Params: map[string]string{"message": messageOr(r.Detail, r.Code)}}
}

func blockedReason(b zfs.BlockedSnapshot) Reason {
	p := map[string]string{"snapshot": b.Snapshot}
	switch b.Code {
	case zfs.CodeSnapshotHasHolds:
		return Reason{Code: "snapshot_held", Params: p}
	case zfs.CodeSnapshotHasClones:
		return Reason{Code: "snapshot_cloned", Params: p}
	}
	p["message"] = messageOr(b.Message, b.Code)
	return Reason{Code: "snapshot_not_deleted", Params: p}
}

// messageOr returns the message of a command without names of drives.
func messageOr(message, code string) string {
	if message == "" {
		return code
	}
	return driveid.Scrub(message)
}

// knownDrive remembers a drive whose S.M.A.R.T. data was readable.
type knownDrive struct {
	Device string `json:"device"`
	Size   uint64 `json:"size"`
}

// observeDrives turns the drive list into observations and adds drives
// that are readable now to readable (changed is true then). Only those can
// raise TypeDriveUnreadable later.
func observeDrives(st drives.Status, readable map[string]knownDrive) (list []observation, changed, ok bool) {
	if !st.Available || st.Error != "" {
		return nil, false, false
	}
	keys := driveKeys(st.Drives, readable)
	for i, d := range st.Drives {
		key := keys[i]
		health, temp, unread := obs(TypeDriveHealth, key, d.ID), obs(TypeDriveTemp, key, d.ID), obs(TypeDriveUnreadable, key, d.ID)
		switch d.Smart.State {
		case drives.SmartStateOK:
			if k := (knownDrive{Device: d.ID, Size: d.Size}); readable[key] != k {
				readable[key] = k
				changed = true
			}
			health.result, temp.result, unread.result = isClear, isClear, isClear
			for _, r := range d.Health.Reasons {
				o := &health
				if r.Code == drives.ReasonTemperature {
					o = &temp
				}
				o.result = isActive
				if o.Severity != SeverityCritical {
					o.Severity = r.Severity
				}
				o.Reasons = append(o.Reasons, driveReason(r))
			}
		case drives.SmartStateNoData, drives.SmartStateError:
			// Not for drives that never reported S.M.A.R.T. data.
			if _, before := readable[key]; before {
				unread.result, unread.Severity = isActive, SeverityWarning
				unread.Reasons = []Reason{{Code: "smart_" + d.Smart.State}}
			}
		}
		// Anything else (standby, pending, unsupported) says nothing: it
		// neither raises nor clears an alert.
		for _, o := range []observation{health, temp, unread} {
			o.Model, o.SerialEnd, o.Places, o.USB = d.Model, driveid.Short(d.Serial), places(d), d.USB
			list = append(list, o)
		}
	}
	return list, changed, true
}

func driveReason(r drives.Reason) Reason {
	p := map[string]string{}
	if r.Value != nil {
		p["value"] = strconv.FormatInt(*r.Value, 10)
	}
	if r.Limit != nil {
		p["limit"] = strconv.FormatInt(*r.Limit, 10)
	}
	if r.Attribute != "" {
		p["attribute"] = r.Attribute
	}
	return Reason{Code: r.Code, Params: p}
}

// driveKeys returns a stable key per drive: a hash of the serial number,
// so that the key reveals nothing. The serial number may be missing while a
// drive is unreadable (if only smartctl reports it); then the drive that
// was readable under the same kernel name and size is assumed. Drives
// without a unique serial number are told apart by the kernel name.
func driveKeys(list []drives.Drive, readable map[string]knownDrive) []string {
	keys := make([]string, len(list))
	count := map[string]int{}
	for i, d := range list {
		if d.Serial != "" {
			keys[i] = hashKey(d.Serial, "")
			count[keys[i]]++
		}
	}
	for i, d := range list {
		switch {
		case keys[i] == "":
			keys[i] = hashKey("", d.ID)
			for _, k := range sortedKeys(readable) {
				if readable[k] == (knownDrive{Device: d.ID, Size: d.Size}) && count[k] == 0 {
					keys[i] = k
				}
			}
		case count[keys[i]] > 1:
			keys[i] = hashKey(d.Serial, d.ID)
		}
	}
	return keys
}

func hashKey(a, b string) string {
	h := sha256.Sum256([]byte(a + "\x00" + b))
	return hex.EncodeToString(h[:8])
}

// Reason code of the memory alert; its parameter "count" is the number of
// uncorrectable errors since the system started.
const reasonMemoryUncorrectable = "memory_uncorrectable"

// observeMemory turns the EDAC counters into observations, one per memory
// controller. ok is false if the list of controllers could not be read.
//
// The counters start at 0 with every boot, so there is no baseline: an
// uncorrectable error counted since the start is an alert, also right after
// a reboot, and the alert ends when the counter is 0 again (after a reboot,
// or a reset by hand). A counter that cannot be read says nothing.
func observeMemory(e sysinfo.ECC) (list []observation, ok bool) {
	if e.Unreadable {
		return nil, false
	}
	for _, c := range e.Controllers {
		o := obs(TypeMemoryErrors, c.Name, c.Name)
		switch {
		case c.Uncorrectable == nil:
		case *c.Uncorrectable > 0:
			o.result, o.Severity = isActive, SeverityCritical
			o.Reasons = []Reason{{Code: reasonMemoryUncorrectable, Params: map[string]string{"count": utoa(*c.Uncorrectable)}}}
		default:
			o.result = isClear
		}
		list = append(list, o)
	}
	return list, true
}

// memoryErrors is the number in the reason of a memory alert; 0 if there is
// none.
func memoryErrors(reasons []Reason) uint64 {
	for _, r := range reasons {
		if r.Code == reasonMemoryUncorrectable {
			n, _ := strconv.ParseUint(r.Params["count"], 10, 64)
			return n
		}
	}
	return 0
}
