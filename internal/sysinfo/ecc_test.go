// SPDX-License-Identifier: AGPL-3.0-only

package sysinfo

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// edacTree writes a simulated /sys/devices/system/edac. A value "<dir>"
// makes a directory; nil content makes a file that cannot be read.
func edacTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, name)
		if content == "<dir>" {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// mc is a controller with the given counters and no modules.
func mc(name, ce, ue string) map[string]string {
	return map[string]string{"mc/" + name + "/ce_count": ce, "mc/" + name + "/ue_count": ue, "mc/" + name + "/mc_name": "Test IMC\n"}
}

func merge(maps ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range maps {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

func val(p *uint64) string {
	if p == nil {
		return "unknown"
	}
	b, _ := json.Marshal(*p)
	return string(b)
}

// summary is "mc0 ce/ue" per controller, for short comparisons.
func summary(e ECC) string {
	var parts []string
	for _, c := range e.Controllers {
		parts = append(parts, c.Name+" "+val(c.Corrected)+"/"+val(c.Uncorrectable))
	}
	return strings.Join(parts, ", ")
}

func TestReadECC(t *testing.T) {
	for _, c := range []struct {
		name     string
		files    map[string]string
		detected bool
		want     string
		errs     int
	}{
		{"no edac directory", map[string]string{}, false, "", 0},
		{"edac without mc", map[string]string{"mc": "<dir>"}, false, "", 0},
		{"no controller, other entries", map[string]string{"mc/power/control": "auto\n", "mc/uevent": ""}, false, "", 0},
		{"one controller with zeros", mc("mc0", "0\n", "0\n"), true, "mc0 0/0", 0},
		{"corrected errors only", mc("mc0", "17\n", "0\n"), true, "mc0 17/0", 0},
		{"uncorrectable errors", mc("mc0", "3\n", "2\n"), true, "mc0 3/2", 0},
		{"two controllers, sorted by number", merge(mc("mc10", "0", "1"), mc("mc2", "5", "0")), true, "mc2 5/0, mc10 0/1", 0},
		{"malformed counters", merge(mc("mc0", "many\n", "-1\n"), mc("mc1", "4 5\n", "")), true, "mc0 unknown/unknown, mc1 unknown/unknown", 4},
		{"too large", mc("mc0", "18446744073709551616\n", strings.Repeat("1", 100)), true, "mc0 unknown/unknown", 2},
		{"missing counter", map[string]string{"mc/mc0/ce_count": "1\n"}, true, "mc0 1/unknown", 1},
		{"a file instead of a controller directory", map[string]string{"mc/mc0": "x"}, false, "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, err := ReadECC(edacTree(t, c.files))
			if e.Detected != c.detected || summary(e) != c.want || e.Unreadable || e.Controllers == nil {
				t.Errorf("detected %v, %q, want %v, %q", e.Detected, summary(e), c.detected, c.want)
			}
			if n := 0; err != nil {
				n = len(strings.Split(err.Error(), "\n"))
				if n != c.errs {
					t.Errorf("%d errors, want %d: %v", n, c.errs, err)
				}
			} else if c.errs != 0 {
				t.Errorf("no error, want %d", c.errs)
			}
		})
	}
}

func TestReadECCModules(t *testing.T) {
	root := edacTree(t, merge(mc("mc0", "5", "1"), map[string]string{
		"mc/mc0/ce_noinfo_count":     "1\n",
		"mc/mc0/ue_noinfo_count":     "0\n",
		"mc/mc0/dimm1/dimm_label":    "DIMM_B1\n",
		"mc/mc0/dimm1/dimm_ce_count": "0\n",
		"mc/mc0/dimm1/dimm_ue_count": "1\n",
		"mc/mc0/dimm0/dimm_label":    "CPU_SrcID#0_MC#0_Chan#0_DIMM#0\x07\n",
		"mc/mc0/dimm0/dimm_ce_count": "4\n",
		"mc/mc0/dimm0/dimm_ue_count": "x\n",
		// Older drivers show the same as rows; they are not counted twice.
		"mc/mc0/csrow0/ce_count":       "4\n",
		"mc/mc0/csrow0/ue_count":       "0\n",
		"mc/mc0/csrow0/ch0_dimm_label": "DIMM_A1\n",
	}, mc("mc1", "0", "0"), map[string]string{
		"mc/mc1/csrow0/ce_count":       "2\n",
		"mc/mc1/csrow0/ue_count":       "0\n",
		"mc/mc1/csrow0/ch0_dimm_label": "DIMM_C1\n",
		"mc/mc1/csrow0/ch1_dimm_label": "DIMM_C2\n",
		"mc/mc1/csrow0/ch0_ce_count":   "2\n",
	}))
	e, err := ReadECC(root)
	if err == nil || !strings.Contains(err.Error(), "dimm0/dimm_ue_count") || strings.Count(err.Error(), "\n") != 0 {
		t.Errorf("error %v", err)
	}
	c := e.Controllers[0]
	if val(c.CorrectedNoInfo) != "1" || val(c.UncorrectableNoInfo) != "0" || len(c.Modules) != 2 ||
		c.Modules[0].Name != "dimm0" || c.Modules[0].Label != "CPU_SrcID#0_MC#0_Chan#0_DIMM#0" || val(c.Modules[0].Corrected) != "4" || c.Modules[0].Uncorrectable != nil ||
		c.Modules[1].Label != "DIMM_B1" || val(c.Modules[1].Uncorrectable) != "1" {
		b, _ := json.Marshal(c)
		t.Errorf("%s", b)
	}
	c = e.Controllers[1]
	if c.CorrectedNoInfo != nil || len(c.Modules) != 1 || c.Modules[0].Name != "csrow0" || c.Modules[0].Label != "DIMM_C1, DIMM_C2" || val(c.Modules[0].Corrected) != "2" {
		b, _ := json.Marshal(c)
		t.Errorf("%s", b)
	}
}

func TestReadECCUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	root := edacTree(t, mc("mc0", "1", "0"))
	if err := os.Chmod(filepath.Join(root, "mc/mc0/ue_count"), 0); err != nil {
		t.Fatal(err)
	}
	if e, err := ReadECC(root); err == nil || summary(e) != "mc0 1/unknown" {
		t.Errorf("%q %v", summary(e), err)
	}
	if err := os.Chmod(filepath.Join(root, "mc"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "mc"), 0o755) })
	if e, err := ReadECC(root); err == nil || !e.Unreadable || e.Detected || len(e.Controllers) != 0 {
		t.Errorf("%+v %v", e, err)
	}
}

// The dashboard gets the counters with the other values; a broken counter is
// logged once, like the other values.
func TestInfoECC(t *testing.T) {
	s, log := newTest(t, good)
	if in := s.Info(context.Background()); in.ECC.Detected || in.ECC.Controllers == nil || log.String() != "" {
		t.Errorf("%+v %s", in.ECC, log)
	}
	b, _ := json.Marshal(s.Info(context.Background()).ECC)
	if string(b) != `{"detected":false,"controllers":[]}` {
		t.Errorf("%s", b)
	}
	s.edac = edacTree(t, mc("mc0", "2", "oops"))
	in := s.Info(context.Background())
	s.Info(context.Background())
	if summary(in.ECC) != "mc0 2/unknown" || in.Memory == nil || strings.Count(log.String(), "level=WARN") != 1 || !strings.Contains(log.String(), "ue_count") {
		t.Errorf("%q %s", summary(in.ECC), log)
	}
	if summary(s.ECC()) != "mc0 2/unknown" {
		t.Error(summary(s.ECC()))
	}
}
