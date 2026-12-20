// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// --- lsblk -J -b ---

// lsblkColumns are the columns hamstor reads; they are a fixed argument.
const lsblkColumns = "NAME,PATH,TYPE,SIZE,MODEL,SERIAL,ROTA,TRAN,FSTYPE,MOUNTPOINTS,PKNAME,PTTYPE,RO,LOG-SEC,LABEL,PARTTYPE,PARTUUID"

type lsblkJSON struct {
	Blockdevices []lsblkDev `json:"blockdevices"`
}

type lsblkDev struct {
	Name     string     `json:"name"`
	Path     string     `json:"path"`
	Type     string     `json:"type"`
	Size     flexUint   `json:"size"`
	Model    *string    `json:"model"`
	Serial   *string    `json:"serial"`
	Rota     flexBool   `json:"rota"`
	Tran     *string    `json:"tran"`
	Fstype   *string    `json:"fstype"`
	PKName   *string    `json:"pkname"`
	Children []lsblkDev `json:"children"`
	// mountpoints may be [] or [null] (older lsblk); not used for the
	// mapping, so it is accepted in any shape and ignored.
	Mountpoints json.RawMessage `json:"mountpoints"`
}

// flexUint accepts a JSON number or a numeric string.
type flexUint struct {
	v  uint64
	ok bool
}

func (f *flexUint) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(bytes.TrimSpace(b)), `"`)
	if s == "" || s == "null" {
		return nil
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return nil // not a number: unknown
	}
	f.v, f.ok = v, true
	return nil
}

// flexBool accepts true/false, "1"/"0" and 1/0 (lsblk versions differ).
type flexBool struct {
	v  bool
	ok bool
}

func (f *flexBool) UnmarshalJSON(b []byte) error {
	switch strings.Trim(string(bytes.TrimSpace(b)), `"`) {
	case "true", "1":
		f.v, f.ok = true, true
	case "false", "0":
		f.v, f.ok = false, true
	}
	return nil
}

// disk is a top-level drive from lsblk.
type disk struct {
	Name   string
	Path   string
	Size   uint64
	Model  string
	Serial string
	Rota   *bool
	Tran   string
	// Members are the paths of the disk and all its descendants
	// (partitions, crypt, lvm, ...), for the pool mapping.
	Members []string
}

// namePattern is a kernel block device name as hamstor accepts it.
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9]{0,31}$`)

// ignoredPrefixes are virtual or removable devices that are not drives.
var ignoredPrefixes = []string{"loop", "ram", "zram", "nbd", "sr", "fd", "md"}

// parseLsblk returns the drives: top-level devices of type disk, without
// virtual devices. Children are walked recursively; lsblk's pkname is not
// used (for lvm it names dm-N, which matches no NAME).
func parseLsblk(data []byte) ([]disk, error) {
	var out lsblkJSON
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parse lsblk output: %w", err)
	}
	var disks []disk
	for _, d := range out.Blockdevices {
		if d.Type != "disk" || !namePattern.MatchString(d.Name) || ignored(d.Name) || d.Path != "/dev/"+d.Name {
			continue
		}
		dk := disk{
			Name:   d.Name,
			Path:   d.Path,
			Size:   d.Size.v,
			Model:  cleanText(deref(d.Model)),
			Serial: cleanText(deref(d.Serial)),
			Tran:   strings.ToLower(cleanText(deref(d.Tran))),
		}
		if d.Rota.ok {
			r := d.Rota.v
			dk.Rota = &r
		}
		collectMembers(d, &dk.Members, 0)
		disks = append(disks, dk)
	}
	return disks, nil
}

func collectMembers(d lsblkDev, out *[]string, depth int) {
	if d.Path != "" {
		*out = append(*out, d.Path)
	}
	if d.Name != "" {
		*out = append(*out, "/dev/"+d.Name)
	}
	if depth > 8 {
		return
	}
	for _, c := range d.Children {
		collectMembers(c, out, depth+1)
	}
}

func ignored(name string) bool {
	for _, p := range ignoredPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// --- smartctl --scan -j ---

type scanJSON struct {
	Devices []scanDev `json:"devices"`
}

type scanDev struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Protocol string `json:"protocol"`
}

// devicePathPattern and deviceTypePattern restrict what goes from smartctl's
// scan into a smartctl command line.
var (
	devicePathPattern = regexp.MustCompile(`^/dev/[a-z][a-z0-9]{0,31}$`)
	deviceTypePattern = regexp.MustCompile(`^[a-z0-9]{1,24}$`)
)

// parseScan returns the scanned devices with valid names and simple types
// (RAID controller types like "megaraid,0" are out of scope and skipped).
func parseScan(data []byte) ([]scanDev, error) {
	var out scanJSON
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parse smartctl --scan output: %w", err)
	}
	var devs []scanDev
	for _, d := range out.Devices {
		if devicePathPattern.MatchString(d.Name) && deviceTypePattern.MatchString(d.Type) {
			devs = append(devs, d)
		}
	}
	return devs, nil
}

// scanFor finds the scan entry of an lsblk disk: the same path, or for
// NVMe the controller (/dev/nvme0 for /dev/nvme0n1).
func scanFor(devs []scanDev, dk disk) (scanDev, bool) {
	for _, d := range devs {
		if d.Name == dk.Path {
			return d, true
		}
	}
	if m := nvmeNamespace.FindStringSubmatch(dk.Name); m != nil {
		for _, d := range devs {
			if d.Name == "/dev/"+m[1] {
				return d, true
			}
		}
	}
	return scanDev{}, false
}

// helpfulType matches the device types that smartctl needs to be told:
// SAT and USB bridge types and NVMe. The scan does not open the
// drives and prints "scsi" for SATA drives too; passing that on
// keeps smartctl from detecting SAT, so such drives are queried without -d.
var helpfulType = regexp.MustCompile(`^(sat|nvme|usb[a-z0-9]+|snt[a-z0-9]+)$`)

var nvmeNamespace = regexp.MustCompile(`^(nvme[0-9]+)n[0-9]+$`)

// --- smartctl -a -j ---

type smartJSON struct {
	Smartctl struct {
		ExitStatus *int `json:"exit_status"`
		Messages   []struct {
			String   string `json:"string"`
			Severity string `json:"severity"`
		} `json:"messages"`
	} `json:"smartctl"`
	Device struct {
		Name     string `json:"name"`
		InfoName string `json:"info_name"`
		Type     string `json:"type"`
		Protocol string `json:"protocol"`
	} `json:"device"`
	ModelFamily  string `json:"model_family"`
	ModelName    string `json:"model_name"`
	SerialNumber string `json:"serial_number"`
	Firmware     string `json:"firmware_version"`
	UserCapacity *struct {
		Bytes *uint64 `json:"bytes"`
	} `json:"user_capacity"`
	RotationRate *int `json:"rotation_rate"`
	SmartSupport *struct {
		Available *bool `json:"available"`
		Enabled   *bool `json:"enabled"`
	} `json:"smart_support"`
	SmartStatus *struct {
		Passed *bool `json:"passed"`
	} `json:"smart_status"`
	ATAAttributes *struct {
		Table []struct {
			ID         int    `json:"id"`
			Name       string `json:"name"`
			Value      *int   `json:"value"`
			Worst      *int   `json:"worst"`
			Thresh     *int   `json:"thresh"`
			WhenFailed string `json:"when_failed"`
			Flags      struct {
				Prefailure bool `json:"prefailure"`
			} `json:"flags"`
			Raw struct {
				Value  *int64 `json:"value"`
				String string `json:"string"`
			} `json:"raw"`
		} `json:"table"`
	} `json:"ata_smart_attributes"`
	PowerOnTime *struct {
		Hours *uint64 `json:"hours"`
	} `json:"power_on_time"`
	Temperature *struct {
		Current          *int `json:"current"`
		OpLimitMax       *int `json:"op_limit_max"`
		CriticalLimitMax *int `json:"critical_limit_max"`
	} `json:"temperature"`
	NVMeLog *struct {
		CriticalWarning         *int64  `json:"critical_warning"`
		AvailableSpare          *int64  `json:"available_spare"`
		AvailableSpareThreshold *int64  `json:"available_spare_threshold"`
		PercentageUsed          *int64  `json:"percentage_used"`
		MediaErrors             *int64  `json:"media_errors"`
		NumErrLogEntries        *int64  `json:"num_err_log_entries"`
		UnsafeShutdowns         *int64  `json:"unsafe_shutdowns"`
		PowerCycles             *int64  `json:"power_cycles"`
		DataUnitsRead           *int64  `json:"data_units_read"`
		DataUnitsWritten        *int64  `json:"data_units_written"`
		PowerOnHours            *uint64 `json:"power_on_hours"`
	} `json:"nvme_smart_health_information_log"`
	ATAErrorLog *struct {
		Summary *struct {
			Count *int64 `json:"count"`
		} `json:"summary"`
		Extended *struct {
			Count *int64 `json:"count"`
		} `json:"extended"`
	} `json:"ata_smart_error_log"`
	ATASelfTestLog *struct {
		Standard *ataSelfTests `json:"standard"` // smartctl -a
		Extended *ataSelfTests `json:"extended"` // smartctl -x
	} `json:"ata_smart_self_test_log"`
	NVMeSelfTestLog *struct {
		Table []struct {
			Code struct {
				String string `json:"string"`
			} `json:"self_test_code"`
			Result struct {
				Value  *int   `json:"value"`
				String string `json:"string"`
			} `json:"self_test_result"`
			PowerOnHours *uint64 `json:"power_on_hours"`
		} `json:"table"`
	} `json:"nvme_self_test_log"`
}

// ataSelfTests is an ATA self-test log. An interrupted test has no "passed".
type ataSelfTests struct {
	Table []struct {
		Type struct {
			String string `json:"string"`
		} `json:"type"`
		Status struct {
			String string `json:"string"`
			Passed *bool  `json:"passed"`
		} `json:"status"`
		LifetimeHours *uint64 `json:"lifetime_hours"`
	} `json:"table"`
}

// smartctl exit status bits (see smartctl(8), "RETURN VALUES").
const (
	exitCommandLine = 1 << 0 // command line did not parse
	exitOpenFailed  = 1 << 1 // device open failed, or in standby with -n
	exitSmartFailed = 1 << 2 // some SMART command failed
)

// smartResult is the parsed answer of smartctl for one drive.
type smartResult struct {
	State      string
	ExitStatus int
	CheckedAt  time.Time // when smartctl ran (zero if never)
	data       *smartJSON
}

var standbyPattern = regexp.MustCompile(`(?i)\b(standby|sleep)\b`)
var unsupportedPattern = regexp.MustCompile(`(?i)(lacks smart|smart support is:\s*unavailable|not support smart)`)

// parseSmart derives the state from smartctl's JSON. The exit status is a
// bit mask: non-zero values with valid JSON (e.g. 24 = failing status and
// attributes at threshold) are normal results, not errors. Only missing
// or unreadable JSON, a command line error or a failed open are errors.
func parseSmart(data []byte) smartResult {
	var s smartJSON
	if len(bytes.TrimSpace(data)) == 0 || json.Unmarshal(data, &s) != nil {
		return smartResult{State: SmartStateError, ExitStatus: -1}
	}
	exit := 0
	if s.Smartctl.ExitStatus != nil {
		exit = *s.Smartctl.ExitStatus
	}
	res := smartResult{ExitStatus: exit, data: &s}
	msgs := strings.Join(messages(&s), "\n")
	// Data is only what the health can be judged by: empty objects must not
	// end up as "ok".
	hasData := s.SmartStatus != nil && s.SmartStatus.Passed != nil ||
		s.ATAAttributes != nil && len(s.ATAAttributes.Table) > 0 ||
		s.NVMeLog != nil && s.NVMeLog.CriticalWarning != nil
	switch {
	case exit&exitCommandLine != 0:
		res.State = SmartStateError
	case exit&exitOpenFailed != 0 && standbyPattern.MatchString(msgs) && !hasData:
		res.State = SmartStateStandby
	case s.SmartSupport != nil && s.SmartSupport.Available != nil && !*s.SmartSupport.Available:
		res.State = SmartStateUnsupported
	case !hasData && unsupportedPattern.MatchString(msgs):
		res.State = SmartStateUnsupported
	case exit&exitOpenFailed != 0 && !hasData:
		res.State = SmartStateError
	case !hasData:
		// Valid JSON, no S.M.A.R.T. data, and the drive does not say that
		// it has no S.M.A.R.T. (e.g. support is there but disabled).
		res.State = SmartStateNoData
	default:
		res.State = SmartStateOK
	}
	return res
}

func messages(s *smartJSON) []string {
	var out []string
	for _, m := range s.Smartctl.Messages {
		if t := cleanText(m.String); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// --- helpers ---

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

const maxTextLen = 256

// cleanText makes text from command output safe to pass on: invalid UTF-8
// and control characters replaced, length limited.
func cleanText(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxTextLen {
		s = s[:maxTextLen]
	}
	if utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range strings.ToValidUTF8(s, "�") {
		if unicode.IsControl(r) {
			r = '�'
		}
		b.WriteRune(r)
	}
	return b.String()
}
