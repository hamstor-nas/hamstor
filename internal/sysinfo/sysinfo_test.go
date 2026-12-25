// SPDX-License-Identifier: AGPL-3.0-only

package sysinfo

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTest(t *testing.T, files map[string]string) (*Service, *strings.Builder) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var log strings.Builder
	s := NewService("1.2.3", slog.New(slog.NewTextHandler(&log, nil)))
	s.proc = dir
	s.edac = filepath.Join(dir, "edac") // never the real /sys
	return s, &log
}

var good = map[string]string{
	"sys/kernel/hostname": "nas\n",
	"uptime":              "93784.52 181234.10\n",
	"loadavg":             "0.52 0.41 1.30 2/345 12345\n",
	"meminfo":             "MemTotal:        1000 kB\nMemFree:          100 kB\nMemAvailable:     400 kB\nHugePages_Total:       0\n",
}

func TestInfo(t *testing.T) {
	s, log := newTest(t, good)
	in := s.Info(context.Background())
	if in.Hostname != "nas" || in.Version != "1.2.3" || in.CPUs < 1 || *in.UptimeSeconds != 93784 ||
		*in.Load != [3]float64{0.52, 0.41, 1.30} || *in.Memory != (Memory{Total: 1000 * 1024, Used: 600 * 1024}) {
		b, _ := json.Marshal(in)
		t.Errorf("%s", b)
	}
	if log.String() != "" {
		t.Errorf("log: %s", log)
	}
}

// One missing or broken file does not hide the other values.
func TestInfoPartial(t *testing.T) {
	for name, content := range map[string]string{
		"uptime": "", "loadavg": "a b c", "meminfo": "MemTotal: 5 kB\nMemAvailable: 9 kB\n", "sys/kernel/hostname": "missing",
	} {
		files := map[string]string{}
		for k, v := range good {
			files[k] = v
		}
		if content == "missing" {
			delete(files, name)
		} else {
			files[name] = content
		}
		s, log := newTest(t, files)
		in := s.Info(context.Background())
		s.Info(context.Background())
		got := map[string]bool{"uptime": in.UptimeSeconds == nil, "loadavg": in.Load == nil, "meminfo": in.Memory == nil, "sys/kernel/hostname": in.Hostname == ""}
		for k, missing := range got {
			if missing != (k == name) {
				t.Errorf("%s broken: %s missing %v", name, k, missing)
			}
		}
		if n := strings.Count(log.String(), "level=WARN"); n != 1 {
			t.Errorf("%s broken: %d warnings, want 1", name, n)
		}
	}
}

// The real /proc of the build machine can be read.
func TestRealProc(t *testing.T) {
	var log strings.Builder
	in := NewService("x", slog.New(slog.NewTextHandler(&log, nil))).Info(context.Background())
	if in.UptimeSeconds == nil || in.Load == nil || in.Memory == nil || log.String() != "" {
		t.Errorf("missing values, log: %s", &log)
	}
}
