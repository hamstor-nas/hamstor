// SPDX-License-Identifier: AGPL-3.0-only

// Package driveid is the one place that decides how much of a drive's
// identity may appear outside the UI: in notifications, logs, audit records
// and the future bug report. There a drive is named by its kernel name and
// position, plus the form of the serial number that Short returns. Full serial
// numbers, by-id names and WWNs never appear there.
package driveid

import (
	"regexp"
	"strings"
	"unicode"
)

const (
	// shown is how many characters of a serial number Short shows.
	shown = 4
	// minLength is the length from which on Short shows anything, so that
	// at least half of a serial number stays hidden.
	minLength = 8
)

// Short returns the display form of a serial number: "..." and its last 4
// characters, e.g. "...A1B2". It is "" if the serial number has fewer than 8
// letters and digits: then no part of it may be shown. Characters that cannot
// be printed are dropped; separators do not count for the length.
func Short(serial string) string {
	var r []rune
	count := 0
	for _, c := range serial {
		if c == unicode.ReplacementChar || !unicode.IsPrint(c) {
			continue
		}
		r = append(r, c)
		if unicode.IsLetter(c) || unicode.IsDigit(c) {
			count++
		}
	}
	if count < minLength {
		return ""
	}
	r = []rune(strings.TrimSpace(string(r)))
	return "..." + string(r[len(r)-shown:])
}

// Hidden replaces what must not be shown.
const Hidden = "[device]"

var (
	// linkPattern matches what is certainly a device link or WWN.
	linkPattern = regexp.MustCompile(`/dev/disk/by-[a-z]+/[^\s'",;)\]]+|\bwwn-0x[0-9A-Fa-f]+[^\s'",;)\]]*|\bnvme-(?:eui|nvme|uuid)\.[^\s'",;)\]]+`)
	// namePattern also matches bare by-id names. A pool can have such a
	// name, too (usb-backup), so it is for free text only.
	namePattern = regexp.MustCompile(`(^|[\s'"(\[=:,])((?:wwn|ata|scsi|nvme|usb|virtio|mmc)-[^\s'",;)\]]+)`)
)

// ScrubLinks replaces device links and WWNs in a value, e.g. of a log field.
func ScrubLinks(s string) string { return linkPattern.ReplaceAllLiteralString(s, Hidden) }

// Scrub replaces device links and everything that looks like a by-id name in
// free text, such as the output of a command. Names with "/" or "@" are
// datasets and snapshots and stay.
func Scrub(s string) string {
	return namePattern.ReplaceAllStringFunc(ScrubLinks(s), func(m string) string {
		if strings.ContainsAny(m, "/@") {
			return m
		}
		i := namePattern.FindStringSubmatchIndex(m)[4]
		return m[:i] + Hidden
	})
}
