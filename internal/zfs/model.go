// SPDX-License-Identifier: AGPL-3.0-only

// Package zfs reads the state of ZFS pools with the zpool command (JSON
// output of OpenZFS 2.3) and serves it over the API. The only commands
// that change anything are the write actions in actions.go (scrub, clear,
// export), each a fixed operation with a validated pool name, and the
// import in import.go (by GUID from a fresh scan).
package zfs

import "time"

// Status is the answer of GET /api/pools and the payload of the "pools"
// server-sent event.
type Status struct {
	// Available is false if zpool or the kernel module is missing; Reason
	// then says why and Pools is empty.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	// Error is set if ZFS is available but its state could not be read.
	// If an earlier read worked, Pools then holds that last result and
	// StaleSince the time of it (the UI shows it greyed out); otherwise
	// Pools is empty.
	Error      string     `json:"error,omitempty"`
	StaleSince *time.Time `json:"stale_since,omitempty"`
	// RootPoolStatus is "detected" if the root pool detection (findmnt)
	// worked, "unknown" if it failed; then no pool is marked and later
	// write actions must block destructive pool actions. Omitted when no
	// pool state was read.
	RootPoolStatus string `json:"root_pool_status,omitempty"`
	Pools          []Pool `json:"pools"`
}

// Values of RootPoolStatus.
const (
	RootPoolDetected = "detected"
	RootPoolUnknown  = "unknown"
)

// Reasons for Available == false.
const (
	ReasonZpoolMissing    = "zpool_not_found"
	ReasonModuleNotLoaded = "module_not_loaded"
)

// ErrorCommandFailed is the value of Status.Error when a zpool command
// failed or its output could not be read.
const ErrorCommandFailed = "command_failed"

// Pool is one ZFS pool. Sizes are in bytes.
type Pool struct {
	Name      string `json:"name"`
	Health    string `json:"health"`
	Size      uint64 `json:"size"`
	Allocated uint64 `json:"allocated"`
	Free      uint64 `json:"free"`
	// Fragmentation in percent; nil if zpool reports none ("-").
	Fragmentation *uint64 `json:"fragmentation"`
	// Capacity is the used share in percent.
	Capacity uint64 `json:"capacity"`
	// ReadOnly is true if the pool is imported read-only (property
	// readonly=on); write actions are refused then.
	ReadOnly bool `json:"read_only"`
	// LZ4Compress is the state of the feature lz4_compress: compression=on
	// means lz4 only if it is enabled or active.
	LZ4Compress string `json:"lz4_compress"`
	// IsRootPool marks the pool that holds /, /boot or /usr. Only
	// meaningful if RootPoolStatus is "detected".
	IsRootPool bool `json:"is_root_pool"`
	// RootPoolStatus is set in the answer of GET /api/pools/{name} (see
	// Status.RootPoolStatus); omitted in lists.
	RootPoolStatus string `json:"root_pool_status,omitempty"`
	Scan           Scan   `json:"scan"`
	// StatusText and ActionText are the "status" and "action" messages of
	// zpool status: English free text from ZFS, present only when ZFS
	// reports a problem. Plain text with line breaks; never HTML.
	StatusText string `json:"status,omitempty"`
	ActionText string `json:"action,omitempty"`
	// DataErrors is the number of known data errors (the "errors:" line
	// of zpool status); nil if zpool did not report it.
	DataErrors *uint64 `json:"data_errors"`
	// VdevGroups is the vdev tree, grouped by class. Omitted in lists.
	VdevGroups []VdevGroup `json:"vdev_groups,omitempty"`
}

// Health values of pools and vdevs. Anything else is reported as
// HealthUnknown.
const (
	HealthOnline    = "ONLINE"
	HealthDegraded  = "DEGRADED"
	HealthFaulted   = "FAULTED"
	HealthOffline   = "OFFLINE"
	HealthUnavail   = "UNAVAIL"
	HealthRemoved   = "REMOVED"
	HealthSuspended = "SUSPENDED"
	// Spares are AVAIL or INUSE.
	HealthAvail   = "AVAIL"
	HealthInUse   = "INUSE"
	HealthUnknown = "UNKNOWN"
)

var knownHealth = map[string]bool{
	HealthOnline: true, HealthDegraded: true, HealthFaulted: true, HealthOffline: true,
	HealthUnavail: true, HealthRemoved: true, HealthSuspended: true, HealthAvail: true, HealthInUse: true,
}

// Scan is the state of the last or running scrub or resilver.
type Scan struct {
	// Function is "none", "scrub", "resilver", "error_scrub" or
	// "unknown" (then FunctionRaw holds zpool's value).
	Function    string `json:"function"`
	FunctionRaw string `json:"function_raw,omitempty"`
	// State is "none", "scanning", "finished", "canceled" or "unknown"
	// (then StateRaw holds zpool's value).
	State     string     `json:"state"`
	StateRaw  string     `json:"state_raw,omitempty"`
	StartTime *time.Time `json:"start_time"`
	EndTime   *time.Time `json:"end_time"`
	// Bytes examined ("scanned", the scan phase), issued (the data
	// phase, basis of Percent) and to examine in total.
	Examined uint64 `json:"examined"`
	Issued   uint64 `json:"issued"`
	Total    uint64 `json:"total"`
	// Repaired bytes ("processed" in zpool's JSON).
	Repaired uint64 `json:"repaired"`
	Errors   uint64 `json:"errors"`
	Paused   bool   `json:"paused"`
	// Percent done = issued / (to_examine - skipped) while scanning or in
	// an unknown state; rate and estimated seconds left only while
	// scanning. nil if not known.
	Percent    *float64 `json:"percent"`
	Rate       *uint64  `json:"rate"`
	ETASeconds *uint64  `json:"eta_seconds"`
}

// Scan functions and states.
const (
	ScanNone       = "none"
	ScanScrub      = "scrub"
	ScanResilver   = "resilver"
	ScanErrorScrub = "error_scrub"
	ScanUnknown    = "unknown"

	ScanStateNone     = "none"
	ScanStateScanning = "scanning"
	ScanStateFinished = "finished"
	ScanStateCanceled = "canceled"
	ScanStateUnknown  = "unknown"
)

// VdevGroup is one class of vdevs: data, log, special, dedup, cache, spare.
type VdevGroup struct {
	Class string `json:"class"`
	Vdevs []Vdev `json:"vdevs"`
}

// Vdev classes.
const (
	ClassData    = "data"
	ClassLog     = "log"
	ClassSpecial = "special"
	ClassDedup   = "dedup"
	ClassCache   = "cache"
	ClassSpare   = "spare"
)

// Vdev is a node of the vdev tree: a group such as mirror-0 or a device.
type Vdev struct {
	Name string `json:"name"`
	// GUID is the vdev's GUID as a decimal string (64 bit, too large for
	// a JavaScript number); it addresses the device in the device actions.
	GUID  string `json:"guid,omitempty"`
	Type  string `json:"type"`
	State string `json:"state"`
	Path  string `json:"path,omitempty"`
	// Error counters; nil (JSON null) if zpool did not report them.
	// Most vdev fields are optional, and missing means unknown, not 0.
	ReadErrors     *uint64 `json:"read_errors"`
	WriteErrors    *uint64 `json:"write_errors"`
	ChecksumErrors *uint64 `json:"checksum_errors"`
	// ScanProcessed is the number of bytes a running scrub or resilver
	// has processed on this vdev; omitted if zpool does not report it.
	ScanProcessed *uint64 `json:"scan_processed,omitempty"`
	// MinReplaceSize is the smallest size of a replacement in bytes
	// (rep_dev_size); nil if not reported.
	MinReplaceSize *uint64 `json:"-"`
	Children       []Vdev  `json:"children,omitempty"`
}

var knownVdevTypes = map[string]bool{
	"root": true, "mirror": true, "raidz": true, "draid": true, "disk": true, "file": true,
	"spare": true, "replacing": true, "missing": true, "hole": true, "indirect": true,
	"dspare": true, "l2cache": true, "log": true,
}
