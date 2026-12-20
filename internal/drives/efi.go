// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The EFI partition this machine was started from need not be mounted, so
// lsblk alone cannot tell it from the EFI partition of an old system disk.
// The firmware knows: the boot entry in use names the partition by its GUID.

// EFIDir exists only on machines started via EFI.
const EFIDir = "/sys/firmware/efi"

// efiGUID is the namespace of the boot variables of the firmware.
const efiGUID = "-8be4df61-93ca-11d2-aa0d-00e098032b8c"

// bootPart is the EFI partition this machine was started from.
type bootPart struct {
	// efi: started via EFI at all.
	efi bool
	// uuid is the partition GUID (lower case); "" if it is not known.
	uuid string
}

// refuses returns why a drive with this partition must not be wiped, or "".
// Only an EFI system partition matters if the one in use is not known.
func (b bootPart) refuses(partUUID string, esp bool) string {
	switch {
	case !b.efi:
		return ""
	case b.uuid != "" && strings.EqualFold(b.uuid, partUUID):
		return NotEFI
	case esp && (b.uuid == "" || partUUID == ""):
		return NotEFIUnknown
	}
	return ""
}

// onDrives returns b without the partition if no drive has it: then the boot
// entry does not tell which EFI partition is in use.
func (b bootPart) onDrives(devs map[string]candidateDev) bootPart {
	for _, d := range devs {
		for _, p := range partitions(d) {
			if b.uuid != "" && strings.EqualFold(b.uuid, deref(p.PartUUID)) {
				return b
			}
		}
	}
	return bootPart{efi: b.efi}
}

func readBootPart(dir string) bootPart {
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return bootPart{}
	}
	b := bootPart{efi: true}
	// Every variable starts with 4 bytes of attributes.
	cur, err := os.ReadFile(filepath.Join(dir, "efivars", "BootCurrent"+efiGUID))
	if err != nil || len(cur) < 6 {
		return b
	}
	name := fmt.Sprintf("Boot%04X%s", binary.LittleEndian.Uint16(cur[4:]), efiGUID)
	entry, err := os.ReadFile(filepath.Join(dir, "efivars", name))
	if err == nil {
		b.uuid = bootEntryPart(entry)
	}
	return b
}

// bootEntryPart returns the GUID of the GPT partition in a boot entry
// (EFI_LOAD_OPTION in the UEFI specification), or "".
func bootEntryPart(v []byte) string {
	if len(v) < 10 {
		return ""
	}
	p := v[10:] // variable attributes, entry attributes, path length
	for {       // the name of the entry, UTF-16, ends with a zero
		if len(p) < 2 {
			return ""
		}
		end := p[0] == 0 && p[1] == 0
		if p = p[2:]; end {
			break
		}
	}
	for len(p) >= 4 {
		size := int(binary.LittleEndian.Uint16(p[2:]))
		if size < 4 || size > len(p) || p[0] == 0x7f {
			return ""
		}
		// Media device path, hard drive; signature type 2 is a GUID.
		if p[0] == 4 && p[1] == 1 && size >= 42 && p[41] == 2 {
			g := p[24:40]
			return fmt.Sprintf("%08x-%04x-%04x-%x-%x", binary.LittleEndian.Uint32(g), binary.LittleEndian.Uint16(g[4:]),
				binary.LittleEndian.Uint16(g[6:]), g[8:10], g[10:])
		}
		p = p[size:]
	}
	return ""
}
