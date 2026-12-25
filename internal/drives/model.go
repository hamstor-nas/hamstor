// SPDX-License-Identifier: AGPL-3.0-only

// Package drives lists the physical drives (lsblk) with their S.M.A.R.T.
// data (smartctl JSON) and the ZFS pools that use them, and wipes a drive
// that is not in use (wipe.go). Everything else is read-only: no self-tests,
// no smartd configuration. Reading never wakes a drive in standby
// (smartctl -n standby).
package drives

import "time"

// Status is the answer of GET /api/drives and the payload of the "drives"
// server-sent event.
type Status struct {
	// Available is false if smartctl is missing (Reason says why); the UI
	// then shows only a notice.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	// Error is set if the drive list (lsblk) could not be read.
	Error  string  `json:"error,omitempty"`
	Drives []Drive `json:"drives"`
}

// Reasons for Available == false and values of Status.Error.
const (
	ReasonSmartctlMissing = "smartctl_not_found"
	ErrorListFailed       = "list_failed"
)

// Drive is one physical drive.
type Drive struct {
	// ID is the kernel name (sda, nvme0n1); it addresses the drive in the
	// API and is only ever looked up in the server-side list.
	ID     string `json:"id"`
	Path   string `json:"path"`
	Model  string `json:"model"`
	Serial string `json:"serial"`
	Size   uint64 `json:"size"`
	// Type is "hdd", "ssd", "nvme" or "unknown".
	Type string `json:"type"`
	// Transport from lsblk (sata, sas, nvme, usb, ...); USB is set for
	// drives behind a USB bridge, whose S.M.A.R.T. data may be unreliable.
	Transport string `json:"transport"`
	USB       bool   `json:"usb"`

	// Temperature in °C and power-on hours; nil if not reported (0 is a
	// real value).
	Temperature  *int    `json:"temperature"`
	PowerOnHours *uint64 `json:"power_on_hours"`

	Smart  Smart  `json:"smart"`
	Health Health `json:"health"`

	// Pools that use this drive (or a partition of it).
	Pools []PoolUse `json:"pools"`

	// Wipe says whether the drive can be wiped and what is on it.
	Wipe WipeInfo `json:"wipe"`

	// Detail holds the full S.M.A.R.T. data; only in GET /api/drives/{id}.
	Detail *Detail `json:"detail,omitempty"`
}

// WipeInfo is what the list knows about wiping a drive, from lsblk only.
type WipeInfo struct {
	// ID is the opaque ID for POST /api/drives/{id}/wipe; "" without a
	// stable name.
	ID      string `json:"id"`
	Allowed bool   `json:"allowed"`
	// Reason says why the drive cannot be wiped, Detail may add to it.
	Reason string      `json:"reason,omitempty"`
	Detail string      `json:"detail,omitempty"`
	Found  []Signature `json:"found"`
	// Empty: lsblk shows no partition table, no partition, no signature and
	// nothing on top of the drive, and it is in no pool. This is the current
	// state only: it does not mean that old data was overwritten. False if
	// that is not known.
	Empty bool `json:"empty"`
}

// Signature is something a wipe removes: a partition table ("gpt", "dos"), a
// file system, RAID, LVM, LUKS or ZFS signature (the name libblkid uses), or a
// "partition" without a known one.
type Signature struct {
	// Device is the kernel name of the disk or partition.
	Device string `json:"device"`
	Type   string `json:"type"`
	// Pool is the name in a ZFS label, if known.
	Pool string `json:"pool,omitempty"`
}

// Smart is the state of the S.M.A.R.T. query.
type Smart struct {
	// State is one of the SmartState* values.
	State string `json:"state"`
	// Passed is the overall assessment (smart_status.passed); nil if not
	// reported.
	Passed *bool `json:"passed"`
	// ExitStatus is smartctl's exit status, a bit mask; it is shown for
	// reference and never taken as an error on its own.
	ExitStatus int        `json:"exit_status"`
	CheckedAt  *time.Time `json:"checked_at"`
}

// S.M.A.R.T. query states.
const (
	SmartStateOK          = "ok"          // data read
	SmartStateStandby     = "standby"     // drive sleeps; not woken, no values
	SmartStateUnsupported = "unsupported" // device has no S.M.A.R.T. (e.g. virtual disk)
	SmartStateNoData      = "no_data"     // answered, but nothing to judge: not monitored, never healthy
	SmartStateError       = "error"       // permission or read error
	SmartStatePending     = "pending"     // not queried yet
)

// Health is the classification of a drive.
type Health struct {
	// State is "ok", "warning", "critical" or "unknown" (no data).
	State string `json:"state"`
	// Reasons explain warning and critical; codes are translated by the UI.
	Reasons []Reason `json:"reasons"`
}

// Health states.
const (
	HealthOK       = "ok"
	HealthWarning  = "warning"
	HealthCritical = "critical"
	HealthUnknown  = "unknown"
)

// Reason is one finding of the classification.
type Reason struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	// Value and Limit give numbers for the message (e.g. count, °C).
	Value *int64 `json:"value,omitempty"`
	Limit *int64 `json:"limit,omitempty"`
	// Attribute names an ATA attribute (e.g. "Reallocated_Sector_Ct").
	Attribute string `json:"attribute,omitempty"`
}

// PoolUse is the use of a drive by a ZFS pool.
type PoolUse struct {
	Pool string `json:"pool"`
	// Class is the vdev class (data, log, special, dedup, cache, spare).
	Class string `json:"class"`
	// Vdev is the top-level vdev (e.g. mirror-0), or the device itself.
	Vdev string `json:"vdev"`
	// Device is the vdev as zpool names it (by-id name or partition).
	Device string `json:"device"`
	State  string `json:"state"`
}

// Detail is the full S.M.A.R.T. data of one drive.
type Detail struct {
	Protocol     string `json:"protocol"`
	ModelFamily  string `json:"model_family,omitempty"`
	Firmware     string `json:"firmware,omitempty"`
	RotationRate *int   `json:"rotation_rate"`
	// Attributes is the ATA attribute table (empty for NVMe).
	Attributes []Attribute `json:"attributes"`
	// NVMe is the NVMe health log (nil for ATA/SCSI).
	NVMe *NVMeHealth `json:"nvme,omitempty"`
	// ErrorLogCount is the number of logged errors (ATA error log, or the
	// NVMe error log entries, which are informational only).
	ErrorLogCount *int64     `json:"error_log_count"`
	SelfTests     []SelfTest `json:"self_tests"`
	// Messages are smartctl's messages (e.g. "SMART support is:
	// Unavailable"), cleaned; never contain serial numbers in practice.
	Messages []string `json:"messages"`
}

// Attribute is one ATA S.M.A.R.T. attribute. Raw is smartctl's raw
// string (e.g. "8 (Min/Max 0/33)"); the packed raw number is not used.
type Attribute struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Value      *int   `json:"value"`
	Worst      *int   `json:"worst"`
	Thresh     *int   `json:"thresh"`
	Raw        string `json:"raw"`
	WhenFailed string `json:"when_failed"`
	Prefailure bool   `json:"prefailure"`
}

// NVMeHealth is the NVMe SMART / health information log.
type NVMeHealth struct {
	CriticalWarning         *int64 `json:"critical_warning"`
	AvailableSpare          *int64 `json:"available_spare"`
	AvailableSpareThreshold *int64 `json:"available_spare_threshold"`
	PercentageUsed          *int64 `json:"percentage_used"`
	MediaErrors             *int64 `json:"media_errors"`
	ErrorLogEntries         *int64 `json:"num_err_log_entries"`
	UnsafeShutdowns         *int64 `json:"unsafe_shutdowns"`
	PowerCycles             *int64 `json:"power_cycles"`
	DataUnitsRead           *int64 `json:"data_units_read"`
	DataUnitsWritten        *int64 `json:"data_units_written"`
	// WarningTemp and CriticalTemp are the drive's own thresholds
	// (WCTEMP/CCTEMP) in °C, if reported.
	WarningTemp  *int `json:"warning_temp"`
	CriticalTemp *int `json:"critical_temp"`
}

// SelfTest is one entry of the self-test log (display only).
type SelfTest struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	// Passed is nil if smartctl does not say.
	Passed *bool   `json:"passed"`
	Hours  *uint64 `json:"hours"`
}
