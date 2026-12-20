// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

// fakeRunner answers commands from a table keyed by the command line and
// records the calls. smartctl answers carry an exit status; like the real
// runner, a non-zero status returns the output together with an error.
type fakeRunner struct {
	mu      sync.Mutex
	outputs map[string]fakeResult
	calls   []string
	// block, if set, is waited for in every smartctl -a call.
	block   chan struct{}
	active  int
	maxSeen int
}

type fakeResult struct {
	out  []byte
	exit int
}

func (f *fakeRunner) Run(ctx context.Context, path string, args ...string) ([]byte, error) {
	key := sysexec.CommandName(path, args)
	f.mu.Lock()
	f.calls = append(f.calls, key)
	f.active++
	if f.active > f.maxSeen {
		f.maxSeen = f.active
	}
	r, ok := f.outputs[key]
	block := f.block
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()
	if block != nil && strings.Contains(key, " -a ") {
		select {
		case <-block:
		case <-ctx.Done():
		}
	}
	if !ok {
		return nil, &sysexec.CommandError{Command: key, ExitCode: 2, Err: errors.New("unknown command in test")}
	}
	if r.exit != 0 {
		return r.out, &sysexec.CommandError{Command: key, ExitCode: r.exit, Err: errors.New("exit status")}
	}
	return r.out, nil
}

func (f *fakeRunner) set(key string, out []byte, exit int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.outputs == nil {
		f.outputs = map[string]fakeResult{}
	}
	f.outputs[key] = fakeResult{out, exit}
}

func (f *fakeRunner) count(substr string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.Contains(c, substr) {
			n++
		}
	}
	return n
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type testEnv struct {
	svc   *Service
	r     *fakeRunner
	log   *strings.Builder
	clock *time.Time
	pools []PoolVdev
}

// newEnv returns a service with a fake runner and a fake smartctl binary.
func newEnv(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()
	smartctl := filepath.Join(dir, "smartctl")
	if err := os.WriteFile(smartctl, []byte("#!/bin/false\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := &testEnv{r: &fakeRunner{}, log: &strings.Builder{}}
	now := time.Unix(1795500000, 0)
	e.clock = &now
	e.svc = NewService(e.r, time.Minute, func(context.Context) ([]PoolVdev, bool) { return e.pools, true }, slog.New(slog.NewTextHandler(e.log, nil)))
	e.svc.smartctlPath = smartctl
	e.svc.now = func() time.Time { return *e.clock }
	e.svc.eval = func(p string) (string, error) { return p, nil }
	return e
}

// smart sets the answer of smartctl for a device; the exit status is
// taken from the fixture.
func (e *testEnv) smart(t *testing.T, dtype, dev, file string) {
	t.Helper()
	b := fixture(t, file)
	e.r.set(e.smartCmd(dtype, dev), b, parseSmart(b).ExitStatus)
}

// smartCmd is the command line the service runs for a device; dtype is the
// type passed with -d, or "" without it.
func (e *testEnv) smartCmd(dtype, dev string) string {
	if dtype == "" {
		return e.svc.smartctlPath + " -a -j -n standby " + dev
	}
	return e.svc.smartctlPath + " -a -j -n standby -d " + dtype + " " + dev
}

func (e *testEnv) lsblk(b []byte) { e.r.set(LsblkPath+" "+strings.Join(lsblkArgs, " "), b, 0) }

func (e *testEnv) scan(b []byte) { e.r.set(e.svc.smartctlPath+" --scan -j", b, 0) }

// handmade sets up the hand-made lsblk, scan and smartctl fixtures.
func handmade(t *testing.T) *testEnv {
	e := newEnv(t)
	e.lsblk(fixture(t, "lsblk-handmade.json"))
	e.scan(fixture(t, "scan-handmade.json"))
	for _, s := range []struct{ typ, dev, file string }{
		{"sat", "/dev/sdb", "smart-hdd-healthy.json"},
		{"sat", "/dev/sdc", "smart-hdd-pending.json"},
		{"sat", "/dev/sdd", "smart-standby.json"},
		{"sat", "/dev/sde", "smart-exit-bits.json"},
		{"", "/dev/vda", "smart-qemu-no-smart.json"},
		{"nvme", "/dev/nvme1", "smart-nvme-critical-warning.json"},
	} {
		e.smart(t, s.typ, s.dev, s.file)
	}
	return e
}

func driveByID(t *testing.T, st Status, id string) Drive {
	t.Helper()
	for _, d := range st.Drives {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("drive %s missing in %+v", id, st.Drives)
	return Drive{}
}

func reasonCodes(h Health) string {
	var c []string
	for _, r := range h.Reasons {
		c = append(c, r.Code+":"+r.Severity)
	}
	return strings.Join(c, ",")
}
