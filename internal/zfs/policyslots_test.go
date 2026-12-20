// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"reflect"
	"testing"
	"time"
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Skipf("no time zone data: %v", err)
	}
	return loc
}

func at(t *testing.T, s string, loc *time.Location) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v.In(loc)
}

func TestSlots(t *testing.T) {
	for _, tc := range []struct{ zone, class, now, current, next string }{
		{"Europe/Berlin", ClassHourly, "2026-12-13T10:59:59+01:00", "2026-12-13T10:00:00+01:00", "2026-12-13T11:00:00+01:00"},
		{"Europe/Berlin", ClassHourly, "2026-12-13T11:00:00+01:00", "2026-12-13T11:00:00+01:00", "2026-12-13T12:00:00+01:00"},
		{"Europe/Berlin", ClassDaily, "2026-12-13T10:59:59+01:00", "2026-12-13T00:00:00+01:00", "2026-12-14T00:00:00+01:00"},
		{"Europe/Berlin", ClassDaily, "2026-12-13T00:00:00+01:00", "2026-12-13T00:00:00+01:00", "2026-12-14T00:00:00+01:00"},
		// A Sunday, a Monday, over the end of the year.
		{"Europe/Berlin", ClassWeekly, "2026-12-13T10:00:00+01:00", "2026-12-07T00:00:00+01:00", "2026-12-14T00:00:00+01:00"},
		{"Europe/Berlin", ClassWeekly, "2026-12-14T00:00:00+01:00", "2026-12-14T00:00:00+01:00", "2026-12-21T00:00:00+01:00"},
		{"Europe/Berlin", ClassWeekly, "2027-01-02T10:00:00+01:00", "2026-12-28T00:00:00+01:00", "2027-01-04T00:00:00+01:00"},
		{"Europe/Berlin", ClassMonthly, "2026-12-31T23:59:59+01:00", "2026-12-01T00:00:00+01:00", "2027-01-01T00:00:00+01:00"},
		{"Europe/Berlin", ClassMonthly, "2027-01-31T10:00:00+01:00", "2027-01-01T00:00:00+01:00", "2027-02-01T00:00:00+01:00"},

		// The clocks go forward: 02:00 does not exist, the day has 23 hours.
		{"Europe/Berlin", ClassHourly, "2026-03-29T01:30:00+01:00", "2026-03-29T01:00:00+01:00", "2026-03-29T03:00:00+02:00"},
		{"Europe/Berlin", ClassHourly, "2026-03-29T03:00:00+02:00", "2026-03-29T03:00:00+02:00", "2026-03-29T04:00:00+02:00"},
		{"Europe/Berlin", ClassDaily, "2026-03-29T12:00:00+02:00", "2026-03-29T00:00:00+01:00", "2026-03-30T00:00:00+02:00"},
		{"Europe/Berlin", ClassWeekly, "2026-03-29T12:00:00+02:00", "2026-03-23T00:00:00+01:00", "2026-03-30T00:00:00+02:00"},
		{"Europe/Berlin", ClassMonthly, "2026-03-29T12:00:00+02:00", "2026-03-01T00:00:00+01:00", "2026-04-01T00:00:00+02:00"},
		// Back: 02:00 exists twice, the day has 25 hours.
		{"Europe/Berlin", ClassHourly, "2026-10-25T02:30:00+02:00", "2026-10-25T02:00:00+02:00", "2026-10-25T02:00:00+01:00"},
		{"Europe/Berlin", ClassHourly, "2026-10-25T02:30:00+01:00", "2026-10-25T02:00:00+01:00", "2026-10-25T03:00:00+01:00"},
		{"Europe/Berlin", ClassDaily, "2026-10-25T02:30:00+01:00", "2026-10-25T00:00:00+02:00", "2026-10-26T00:00:00+01:00"},

		// Forward at midnight: the day starts at 01:00.
		{"America/Santiago", ClassDaily, "2026-09-06T10:00:00-03:00", "2026-09-06T01:00:00-03:00", "2026-09-07T00:00:00-03:00"},
		{"America/Santiago", ClassDaily, "2026-09-05T23:30:00-04:00", "2026-09-05T00:00:00-04:00", "2026-09-06T01:00:00-03:00"},
		// Back at midnight to 23:00: that evening is longer.
		{"America/Santiago", ClassDaily, "2026-04-04T23:30:00-04:00", "2026-04-04T00:00:00-03:00", "2026-04-05T00:00:00-04:00"},
		{"America/Santiago", ClassDaily, "2026-04-05T10:00:00-04:00", "2026-04-05T00:00:00-04:00", "2026-04-06T00:00:00-04:00"},
		// Back from 01:00 to 00:00: midnight exists twice, the first counts.
		{"America/Havana", ClassDaily, "2024-11-03T00:30:00-05:00", "2024-11-03T00:00:00-04:00", "2024-11-04T00:00:00-05:00"},
		{"America/Havana", ClassMonthly, "2024-11-03T00:30:00-05:00", "2024-11-01T00:00:00-04:00", "2024-12-01T00:00:00-05:00"},
		// Full hours of the local time, not of UTC.
		{"Asia/Kolkata", ClassHourly, "2026-12-13T10:59:59+05:30", "2026-12-13T10:00:00+05:30", "2026-12-13T11:00:00+05:30"},
		// A change by half an hour.
		{"Australia/Lord_Howe", ClassHourly, "2026-10-04T02:45:00+11:00", "2026-10-04T02:30:00+11:00", "2026-10-04T03:00:00+11:00"},
	} {
		loc := zone(t, tc.zone)
		now := at(t, tc.now, loc)
		if got := currentSlot(tc.class, now); !got.Equal(at(t, tc.current, loc)) {
			t.Errorf("%s %s: current %s, want %s", tc.class, tc.now, got, tc.current)
		}
		if got := nextSlot(tc.class, now); !got.Equal(at(t, tc.next, loc)) {
			t.Errorf("%s %s: next %s, want %s", tc.class, tc.now, got, tc.next)
		}
	}
}

// Over a whole year, the slots follow each other without a gap or a duplicate:
// whatever the time, the current slot is the last one passed, and the next one
// becomes the current one.
func TestSlotsOverAYear(t *testing.T) {
	for _, name := range []string{"UTC", "Europe/Berlin", "America/Santiago", "America/Havana", "Asia/Kolkata", "Australia/Lord_Howe"} {
		loc := zone(t, name)
		for class, want := range map[string][2]int{ClassHourly: {8784, 8786}, ClassDaily: {366, 366}, ClassWeekly: {53, 53}, ClassMonthly: {12, 12}} {
			start := time.Date(2024, 1, 1, 0, 0, 0, 0, loc)
			slot, count := currentSlot(class, start), 0
			next := nextSlot(class, start)
			for now := start; now.Year() == 2024; now = now.Add(10 * time.Minute) {
				cur := currentSlot(class, now)
				if cur.After(now) || !nextSlot(class, now).After(now) {
					t.Fatalf("%s %s: current %s, next %s", name, now, cur, nextSlot(class, now))
				}
				if now.Equal(start) || !cur.Equal(slot) {
					if !now.Equal(start) && !cur.Equal(next) {
						t.Fatalf("%s %s: slot %s, expected %s", name, now, cur, next)
					}
					count++
					slot, next = cur, nextSlot(class, cur)
				}
			}
			if count < want[0] || count > want[1] {
				t.Errorf("%s %s: %d slots, want %v", name, class, count, want)
			}
		}
	}
}

func TestParseClasses(t *testing.T) {
	for in, want := range map[string][]string{
		"hourly": {ClassHourly}, "hourly,monthly": {ClassMonthly, ClassHourly}, "monthly,weekly,daily,hourly": Classes, "daily,daily": {ClassDaily},
		"": nil, "-": nil, "yearly": nil, "daily,yearly": nil, "daily,": nil, "Daily": nil, "daily hourly": nil,
	} {
		if got := parseClasses(in); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v", in, got)
		}
	}
}
