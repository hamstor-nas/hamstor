// SPDX-License-Identifier: AGPL-3.0-only

package driveid

import "testing"

// All serial numbers are made up.
func TestShort(t *testing.T) {
	for _, c := range []struct{ name, serial, want string }{
		{"long", "FAKE00000000A1B2", "...A1B2"},
		{"exactly 8", "FAKEA1B2", "...A1B2"},
		{"7", "AKEA1B2", ""},
		{"4", "A1B2", ""},
		{"1", "1", ""},
		{"empty", "", ""},
		{"only spaces", "            ", ""},
		{"spaces around", "  FAKEA1B2  ", "...A1B2"},
		{"short with spaces around", "    A1B2    ", ""},
		{"separator inside", "FK-FAKE0000A1B2", "...A1B2"},
		{"separator at the end", "FAKE0000A1-2", "...A1-2"},
		{"separators do not make it long", "----A1B2----", ""},
		{"control characters", "FAKE0000A1\x00B\n2\x7f", "...A1B2"},
		{"invalid UTF-8", "FAKE0000A1B2\xff", "...A1B2"},
		{"not ASCII", "FAKE0000ÄÖÜß", "...ÄÖÜß"},
		{"7, not ASCII", "ÄÖÜßÄÖÜ", ""},
	} {
		if got := Short(c.serial); got != c.want {
			t.Errorf("%s: Short(%q) = %q, want %q", c.name, c.serial, got, c.want)
		}
	}
}

func TestScrub(t *testing.T) {
	for _, c := range []struct{ in, scrub, links string }{
		{"cannot open '/dev/disk/by-id/ata-FAKE_MODEL_FAKE0000A1B2-part1': busy", "cannot open '[device]': busy", "cannot open '[device]': busy"},
		{"cannot open 'ata-FAKE_MODEL_FAKE0000A1B2': busy", "cannot open '[device]': busy", "cannot open 'ata-FAKE_MODEL_FAKE0000A1B2': busy"},
		{"vdev=wwn-0x5000000000000001-part1, next", "vdev=[device], next", "vdev=[device], next"},
		{"nvme-eui.0000000000000001", "[device]", "[device]"},
		{"(usb-FAKE_FAKE0000A1B2-0:0)", "([device])", "(usb-FAKE_FAKE0000A1B2-0:0)"},
		{"cannot destroy 'usb-backup/a@b': busy", "cannot destroy 'usb-backup/a@b': busy", "cannot destroy 'usb-backup/a@b': busy"},
		{"pool usb-backup", "pool [device]", "pool usb-backup"},
		{"/dev/disk/by-id and /dev/sda", "/dev/disk/by-id and /dev/sda", "/dev/disk/by-id and /dev/sda"},
		{"mirror-0: data-1", "mirror-0: data-1", "mirror-0: data-1"},
	} {
		if got := Scrub(c.in); got != c.scrub {
			t.Errorf("Scrub(%q) = %q, want %q", c.in, got, c.scrub)
		}
		if got := ScrubLinks(c.in); got != c.links {
			t.Errorf("ScrubLinks(%q) = %q, want %q", c.in, got, c.links)
		}
	}
}
