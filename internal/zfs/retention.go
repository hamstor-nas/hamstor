// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"fmt"
	"slices"
)

// Keep says how many snapshots of each class a policy keeps; 0 switches the
// class off.
type Keep struct {
	Hourly  int `json:"hourly"`
	Daily   int `json:"daily"`
	Weekly  int `json:"weekly"`
	Monthly int `json:"monthly"`
}

// MaxKeep is the largest number per class.
const MaxKeep = 999

// String is how the audit log shows it.
func (k Keep) String() string {
	return fmt.Sprintf("hourly:%d,daily:%d,weekly:%d,monthly:%d", k.Hourly, k.Daily, k.Weekly, k.Monthly)
}

func (k Keep) of(class string) int {
	switch class {
	case ClassHourly:
		return k.Hourly
	case ClassDaily:
		return k.Daily
	case ClassWeekly:
		return k.Weekly
	case ClassMonthly:
		return k.Monthly
	}
	return 0
}

// managedBy reports whether a snapshot belongs to a policy: an automatic one
// of its dataset, with its ID and known classes. Those of a removed policy, or
// of a dataset it was cloned from, belong to none.
func (s *Snapshot) managedBy(p Policy) bool {
	return s.Automatic && s.Policy == p.ID && s.Dataset == p.Dataset && len(s.Classes) > 0 && ValidSnapshotName(s.Name)
}

// expired returns the snapshots that a policy does not keep any more, oldest
// first. snaps are those of its dataset, newest first. For each class, the
// newest ones with that class are kept; a snapshot goes only if none of its
// classes keeps it. Whether it can be destroyed is not checked here.
func expired(p Policy, snaps []Snapshot) []Snapshot {
	var out []Snapshot
	count := map[string]int{}
	for _, s := range snaps {
		if !s.managedBy(p) {
			continue
		}
		keep := false
		for _, c := range s.Classes {
			count[c]++
			keep = keep || count[c] <= p.Keep.of(c)
		}
		if !keep {
			out = append(out, s)
		}
	}
	slices.Reverse(out)
	return out
}

// BlockedSnapshot is an expired snapshot that cannot be destroyed.
type BlockedSnapshot struct {
	Snapshot string `json:"snapshot"`
	// Code says why; Message is zfs's, if zfs refused.
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// splitBlocked takes out the snapshots with holds or clones.
func splitBlocked(snaps []Snapshot) (free []Snapshot, blocked []BlockedSnapshot) {
	for _, s := range snaps {
		switch {
		case s.Holds > 0:
			blocked = append(blocked, BlockedSnapshot{Snapshot: s.Name, Code: CodeSnapshotHasHolds})
		case len(s.Clones) > 0:
			blocked = append(blocked, BlockedSnapshot{Snapshot: s.Name, Code: CodeSnapshotHasClones})
		default:
			free = append(free, s)
		}
	}
	return free, blocked
}
