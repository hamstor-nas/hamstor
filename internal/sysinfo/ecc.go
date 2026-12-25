// SPDX-License-Identifier: AGPL-3.0-only

package sysinfo

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// EDACRoot is where the kernel's EDAC drivers report memory errors.
const EDACRoot = "/sys/devices/system/edac"

// Limits for what is read from sysfs.
const (
	maxControllers = 64
	maxModules     = 128
	maxLabel       = 64
	maxCounterFile = 64
)

// ECC is what the EDAC drivers of the kernel report about the memory. All of
// it is only read; hamstor never writes to an EDAC file (reset_counters,
// sdram_scrub_rate).
type ECC struct {
	// Detected: EDAC lists at least one memory controller. Not detected is
	// not "no ECC": the EDAC driver may not be loaded, and a VM shows
	// nothing either.
	Detected bool `json:"detected"`
	// Unreadable: the list of memory controllers could not be read (another
	// problem than that it does not exist).
	Unreadable  bool               `json:"unreadable,omitempty"`
	Controllers []MemoryController `json:"controllers"`
}

// MemoryController is one EDAC memory controller (mc0, mc1, ...). The
// counters are errors since the system started (or since somebody reset
// them); nil if the file is missing or does not hold a number.
type MemoryController struct {
	Name          string  `json:"name"`
	Corrected     *uint64 `json:"corrected"`
	Uncorrectable *uint64 `json:"uncorrectable"`
	// The errors of the counters above that could not be assigned to a
	// module; only if the driver reports them.
	CorrectedNoInfo     *uint64 `json:"corrected_noinfo,omitempty"`
	UncorrectableNoInfo *uint64 `json:"uncorrectable_noinfo,omitempty"`
	// Modules are the memory modules (dimm*, rank*) or, from older drivers,
	// the chip-select rows (csrow*).
	Modules []MemoryModule `json:"modules"`
}

// MemoryModule is one module or row of a controller, with the label the
// firmware or the driver gives it (e.g. the name on the board).
type MemoryModule struct {
	Name          string  `json:"name"`
	Label         string  `json:"label"`
	Corrected     *uint64 `json:"corrected"`
	Uncorrectable *uint64 `json:"uncorrectable"`
}

var (
	controllerPattern = regexp.MustCompile(`^mc([0-9]{1,4})$`)
	modulePattern     = regexp.MustCompile(`^(dimm|rank|csrow)([0-9]{1,4})$`)
	channelPattern    = regexp.MustCompile(`^ch[0-9]{1,3}_dimm_label$`)
)

// ReadECC reads the EDAC counters below root (EDACRoot, or a directory with
// fixtures in tests). A value that cannot be read is nil and named in the
// error; the rest is still returned.
func ReadECC(root string) (ECC, error) {
	out := ECC{Controllers: []MemoryController{}}
	dir := filepath.Join(root, "mc")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		out.Unreadable = true
		return out, fmt.Errorf("edac: %w", err)
	}
	var errs []error
	for _, name := range numbered(entries, controllerPattern, maxControllers) {
		path := filepath.Join(dir, name)
		if !isDir(path) {
			continue
		}
		c := MemoryController{Name: name, Modules: []MemoryModule{}}
		c.Corrected = counter(path, "ce_count", &errs)
		c.Uncorrectable = counter(path, "ue_count", &errs)
		c.CorrectedNoInfo = optionalCounter(path, "ce_noinfo_count", &errs)
		c.UncorrectableNoInfo = optionalCounter(path, "ue_noinfo_count", &errs)
		c.Modules = modules(path, &errs)
		out.Controllers = append(out.Controllers, c)
	}
	out.Detected = len(out.Controllers) > 0
	return out, errors.Join(errs...)
}

// numbered returns the names that match pattern, sorted by their number.
func numbered(entries []os.DirEntry, pattern *regexp.Regexp, limit int) []string {
	type entry struct {
		name string
		n    int
	}
	var list []entry
	for _, e := range entries {
		m := pattern.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[len(m)-1])
		list = append(list, entry{e.Name(), n})
	}
	slices.SortFunc(list, func(a, b entry) int {
		if c := cmp.Compare(a.n, b.n); c != 0 {
			return c
		}
		return cmp.Compare(a.name, b.name)
	})
	var out []string
	for i, e := range list {
		if i == limit {
			break
		}
		out = append(out, e.name)
	}
	return out
}

// modules lists the modules of a controller: dimm* and rank* of the current
// EDAC interface, or csrow* if there are none of those.
func modules(path string, errs *[]error) []MemoryModule {
	out := []MemoryModule{}
	entries, err := os.ReadDir(path)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("edac %s: %w", filepath.Base(path), err))
		return out
	}
	var dimms, rows []string
	for _, name := range numbered(entries, modulePattern, 4*maxModules) {
		if strings.HasPrefix(name, "csrow") {
			rows = append(rows, name)
		} else {
			dimms = append(dimms, name)
		}
	}
	if len(dimms) > 0 {
		for _, name := range dimms {
			p := filepath.Join(path, name)
			if !isDir(p) {
				continue
			}
			out = append(out, MemoryModule{Name: name, Label: label(p, "dimm_label"),
				Corrected: counter(p, "dimm_ce_count", errs), Uncorrectable: counter(p, "dimm_ue_count", errs)})
		}
	} else {
		for _, name := range rows {
			p := filepath.Join(path, name)
			if !isDir(p) {
				continue
			}
			out = append(out, MemoryModule{Name: name, Label: rowLabel(p),
				Corrected: counter(p, "ce_count", errs), Uncorrectable: counter(p, "ue_count", errs)})
		}
	}
	if len(out) > maxModules {
		out = out[:maxModules]
	}
	return out
}

// rowLabel joins the labels of the channels of a csrow.
func rowLabel(path string) string {
	entries, err := os.ReadDir(path)
	if err != nil {
		return ""
	}
	var labels []string
	for _, e := range entries {
		if channelPattern.MatchString(e.Name()) {
			if l := label(path, e.Name()); l != "" && !slices.Contains(labels, l) {
				labels = append(labels, l)
			}
		}
	}
	return cleanLabel(strings.Join(labels, ", "))
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// counter reads a counter file; nil (and an error) if it is missing or
// holds anything but one number.
func counter(dir, name string, errs *[]error) *uint64 {
	v, err := readCounter(filepath.Join(dir, name))
	if err != nil {
		*errs = append(*errs, fmt.Errorf("edac %s/%s: %w", filepath.Base(dir), name, err))
		return nil
	}
	return v
}

// optionalCounter is counter for a file that not every driver has.
func optionalCounter(dir, name string, errs *[]error) *uint64 {
	if _, err := os.Stat(filepath.Join(dir, name)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return counter(dir, name, errs)
}

func readCounter(path string) (*uint64, error) {
	data, err := readSmall(path, maxCounterFile)
	if err != nil {
		return nil, err
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return nil, errors.New("unexpected content")
	}
	return &v, nil
}

// label reads a label; "" if there is none or it cannot be read.
func label(dir, name string) string {
	data, err := readSmall(filepath.Join(dir, name), 4*maxLabel)
	if err != nil {
		return ""
	}
	return cleanLabel(string(data))
}

// cleanLabel keeps a label printable and short. Labels come from the
// firmware or the driver, e.g. "CPU_SrcID#0_MC#0_Chan#0_DIMM#0" or "DIMM_A1".
func cleanLabel(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxLabel {
		s = string(r[:maxLabel])
	}
	return s
}

// readSmall reads at most limit bytes of a file (opened read-only); a
// longer one is an error.
func readSmall(path string, limit int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("too long")
	}
	return data, nil
}
