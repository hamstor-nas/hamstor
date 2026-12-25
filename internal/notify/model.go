// SPDX-License-Identifier: AGPL-3.0-only

// Package notify watches pools, drives, automatic snapshots and memory errors, keeps the list of active alerts
// and an event log, and sends e-mail about alerts (docs/NOTIFICATIONS.md).
//
// The checks always run, so that the UI shows alerts also without a mail
// server; the settings only decide which alerts are mailed. Full serial
// numbers and by-id names never leave this package: a mail names a drive by its
// kernel name, position and driveid.Short; logs, audit records, the event log
// and the API only by its kernel name.
package notify

import (
	"maps"
	"slices"
	"time"
)

// Timing of alerts and mails.
const (
	// Debounce is how long a problem must last before it becomes an alert
	// (or a worse one), except for temperatures; see debounceOf. It also
	// applies to objects that disappear.
	Debounce = 30 * time.Second
	// TempDebounce is the same for temperatures: short spikes under load
	// are normal.
	TempDebounce = 10 * time.Minute
	// confirmInterval is the longest time between two checks while a
	// problem is debounced, so that a drop in between is noticed.
	confirmInterval = time.Minute
	// BatchWindow collects notifications into one mail.
	BatchWindow = 60 * time.Second
	// MaxMailsPerHour limits mails in any 60 minutes.
	MaxMailsPerHour = 20
	// PoolInterval is how often the pools are checked.
	PoolInterval = 60 * time.Second
	// PolicyInterval is the same for the snapshot policies; this only reads
	// memory.
	PolicyInterval = 60 * time.Second
	// MemoryInterval is the same for the memory error counters of EDAC;
	// this only reads a few files in /sys.
	MemoryInterval = 60 * time.Second
	// driveMaxAge is the maximum age of S.M.A.R.T. data for a check. It is
	// below Debounce, so that an alert is confirmed by a second reading.
	driveMaxAge = 20 * time.Second
)

// retryDelays are the waits after the first and second failed attempt: 3
// attempts within about 10 minutes.
var retryDelays = []time.Duration{3 * time.Minute, 6 * time.Minute}

// debounceOf returns the debounce time of an alert type.
func debounceOf(typ string) time.Duration {
	if typ == TypeDriveTemp {
		return TempDebounce
	}
	return Debounce
}

// Alert types.
const (
	TypePoolState       = "pool_state"
	TypePoolErrors      = "pool_errors"
	TypeDriveHealth     = "drive_health"
	TypeDriveTemp       = "drive_temperature"
	TypeDriveUnreadable = "drive_unreadable"
	// Policies for automatic snapshots: a snapshot that was due is missing,
	// old ones cannot be deleted, or the dataset is gone.
	TypeSnapshotMissing   = "snapshot_missing"
	TypeSnapshotRetention = "snapshot_retention"
	TypeSnapshotOrphaned  = "snapshot_orphaned"
	// A memory controller reports uncorrectable errors (EDAC).
	TypeMemoryErrors = "memory_errors"
)

// Severities.
const (
	SeverityWarning  = "warning"
	SeverityCritical = "critical"
)

// Reason is one finding. Codes are translated by the UI and the mails.
type Reason struct {
	Code   string            `json:"code"`
	Params map[string]string `json:"params,omitempty"`
}

// id tells findings apart that are news of their own, without the numbers.
func (r Reason) id() string {
	return r.Code + "/" + r.Params["attribute"] + "/" + r.Params["snapshot"]
}

// Alert is an active problem as the API shows it.
type Alert struct {
	Type     string `json:"type"`
	Severity string `json:"severity"`
	// Object is the name of the pool or dataset, the kernel name of the
	// drive, or the EDAC name of a memory controller (mc0).
	Object  string    `json:"object"`
	Model   string    `json:"model,omitempty"`
	USB     bool      `json:"usb,omitempty"`
	Reasons []Reason  `json:"reasons"`
	Since   time.Time `json:"since"`
}

// condition is a problem keyed by type and object, persisted in the state
// file (mode 0600 in a 0700 directory).
type condition struct {
	Alert
	// Key identifies the object across reboots: the pool name, the ID of a
	// snapshot policy, the name of a memory controller, or a hash for
	// drives, because kernel names can change.
	Key string `json:"key"`
	// SerialEnd (from driveid.Short), Places (the pools that use a drive)
	// and Devices (those of a pool with a problem) are for the mail body only.
	SerialEnd string   `json:"serial_end,omitempty"`
	Places    []place  `json:"places,omitempty"`
	Devices   []device `json:"devices,omitempty"`
	// Raised is false while the problem is debounced.
	Raised bool `json:"raised"`
	// WorseSince and GoneSince debounce a worsening and a missing object.
	WorseSince time.Time `json:"worse_since,omitzero"`
	GoneSince  time.Time `json:"gone_since,omitzero"`
	// Notified is when the last mail about it was queued; Undelivered is
	// set when that mail was given up.
	Notified    time.Time `json:"notified,omitzero"`
	Undelivered bool      `json:"undelivered,omitempty"`
}

// place is where a drive is used; Vdev is e.g. "mirror-0", or "" for a drive
// that is a vdev of its own.
type place struct {
	Pool string `json:"pool"`
	Vdev string `json:"vdev,omitempty"`
}

// device is a vdev of a pool with a problem. It never holds the name zpool
// uses for a drive.
type device struct {
	// Name is the kernel name of the drive, the path of a file, or the name of
	// a group such as mirror-0; "" if the drive is not known.
	Name  string `json:"name,omitempty"`
	Group bool   `json:"group,omitempty"`
	// Number is the position in Vdev (from 1), or in the pool if Vdev is "".
	Vdev      string `json:"vdev,omitempty"`
	Number    int    `json:"number,omitempty"`
	SerialEnd string `json:"serial_end,omitempty"`
	GUID      string `json:"guid,omitempty"`
	// State is set for the pool state, Errors (read, write, checksum) for errors.
	State  string     `json:"state,omitempty"`
	Errors *[3]uint64 `json:"errors,omitempty"`
}

// poolDevice is what the drive check knows about a device of a pool.
type poolDevice struct{ name, serialEnd string }

func conditionID(typ, key string) string { return typ + ":" + key }

func (c *condition) id() string { return conditionID(c.Type, c.Key) }

// observation is what a check says about one type and object.
type observation struct {
	condition
	result result
}

type result int

const (
	// isUnknown: no statement possible (e.g. drive asleep); keeps the alert.
	isUnknown result = iota
	isClear
	isActive
)

// Kinds of notifications.
const (
	KindRaised   = "raised"
	KindWorsened = "worsened"
	KindReminder = "reminder"
	KindCleared  = "cleared"
	KindGone     = "gone"
)

// item is one notification in a mail. It holds a copy of the condition.
type item struct {
	Kind      string    `json:"kind"`
	Time      time.Time `json:"time"`
	Condition condition `json:"condition"`
}

// outMail is a mail to be sent, with up to three attempts.
type outMail struct {
	// ID is the local part of the Message-ID; it stays the same for all
	// attempts, so that mail programs can recognize duplicates.
	ID          string    `json:"id"`
	Created     time.Time `json:"created"`
	Items       []item    `json:"items"`
	Suppressed  int       `json:"suppressed,omitempty"`
	Attempts    int       `json:"attempts"`
	NextAttempt time.Time `json:"next_attempt"`
}

// Event types of the event log besides the Kind* values.
const (
	EventMailSent       = "mail_sent"
	EventMailFailed     = "mail_failed"
	EventMailSuppressed = "mail_suppressed"
)

// Event is an entry of the event log.
type Event struct {
	ID   uint64    `json:"id"`
	Time time.Time `json:"time"`
	// Type is a Kind* value (the alert it is about is in Alert) or an
	// Event* value.
	Type  string `json:"type"`
	Alert *Alert `json:"alert,omitempty"`
	// Count is the number of notifications in a mail.
	Count int `json:"count,omitempty"`
	// Rejected is how many recipients the mail server refused.
	Rejected int `json:"rejected,omitempty"`
	// Error and Message describe a failed delivery (see SendError).
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
