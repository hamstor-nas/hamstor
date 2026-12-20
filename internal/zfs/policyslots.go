// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"slices"
	"strings"
	"time"
)

// Classes of automatic snapshots and their slots, the points in time at which
// one is due: every full hour, every midnight, Monday at midnight and the 1st
// at midnight, in the local time of the server (the location of the time
// passed in). Nothing here reads a clock.

// Classes, from the lowest to the highest.
const (
	ClassHourly  = "hourly"
	ClassDaily   = "daily"
	ClassWeekly  = "weekly"
	ClassMonthly = "monthly"
)

// Classes lists them from the highest to the lowest. A snapshot for several
// classes is named after the first of them.
var Classes = []string{ClassMonthly, ClassWeekly, ClassDaily, ClassHourly}

// parseClasses reads a list as it is stored at a snapshot. It is nil if
// anything in it is unknown: then nobody can say whether the snapshot is still
// wanted, and retention leaves it alone.
func parseClasses(s string) []string {
	parts := strings.Split(s, ",")
	for _, p := range parts {
		if !slices.Contains(Classes, p) {
			return nil
		}
	}
	var out []string
	for _, c := range Classes {
		if slices.Contains(parts, c) {
			out = append(out, c)
		}
	}
	return out
}

// currentSlot is the start of the last slot of a class at or before now.
func currentSlot(class string, now time.Time) time.Time {
	y, m, d := now.Date()
	switch class {
	case ClassDaily:
		return startOfDay(y, m, d, now.Location())
	case ClassWeekly:
		return startOfDay(y, m, d-(int(now.Weekday())+6)%7, now.Location())
	case ClassMonthly:
		return startOfDay(y, m, 1, now.Location())
	}
	return startOfHour(now)
}

// nextSlot is the first slot of a class after now.
func nextSlot(class string, now time.Time) time.Time {
	y, m, d := now.Date()
	switch class {
	case ClassDaily:
		return startOfDay(y, m, d+1, now.Location())
	case ClassWeekly:
		return startOfDay(y, m, d+7-(int(now.Weekday())+6)%7, now.Location())
	case ClassMonthly:
		return startOfDay(y, m+1, 1, now.Location())
	}
	next := sinceFullHour(now).Add(time.Hour)
	if _, end := now.ZoneBounds(); !end.IsZero() && end.Before(next) {
		return end
	}
	return next
}

// startOfHour is the last full hour of the local time. When the clocks go
// back, the repeated hour is an hour of its own: it starts when they change.
func startOfHour(now time.Time) time.Time {
	t := sinceFullHour(now)
	if start, _ := now.ZoneBounds(); !start.IsZero() && t.Before(start) {
		return start
	}
	return t
}

// sinceFullHour takes off the minutes and seconds, without a look at changes
// of the clocks.
func sinceFullHour(now time.Time) time.Time {
	return now.Round(0).Add(-time.Duration(now.Minute())*time.Minute - time.Duration(now.Second())*time.Second - time.Duration(now.Nanosecond()))
}

// startOfDay is the first moment of a local day. Where the clocks change at
// midnight, 00:00 can exist twice (the first one counts) or not at all (then
// it is the moment of the change). Day and month may be out of range, as for
// time.Date.
func startOfDay(y int, m time.Month, d int, loc *time.Location) time.Time {
	// At most one change lies between noon and noon.
	before := time.Date(y, m, d-1, 12, 0, 0, 0, loc)
	utc := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	midnight := func(at time.Time) time.Time { // with the offset valid at a time
		_, offset := at.Zone()
		return utc.Add(-time.Duration(offset) * time.Second).In(loc)
	}
	t := midnight(before)
	_, change := before.ZoneBounds()
	if change.IsZero() || t.Before(change) {
		return t
	}
	if t = midnight(change); t.Before(change) {
		return change
	}
	return t
}
