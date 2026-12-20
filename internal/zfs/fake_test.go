// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRunner answers commands from a table keyed by the command line. It
// records the calls; unknown commands fail.
type fakeRunner struct {
	mu      sync.Mutex
	outputs map[string]fakeResult
	calls   []string
}

type fakeResult struct {
	out []byte
	err error
}

func (f *fakeRunner) Run(_ context.Context, path string, args ...string) ([]byte, error) {
	key := commandName(path, args)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, key)
	r, ok := f.outputs[key]
	if !ok {
		return nil, &CommandError{Command: key, ExitCode: 2, Err: io.ErrUnexpectedEOF}
	}
	return r.out, r.err
}

func (f *fakeRunner) set(path string, args []string, out []byte, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.outputs == nil {
		f.outputs = map[string]fakeResult{}
	}
	f.outputs[commandName(path, args)] = fakeResult{out, err}
}

func (f *fakeRunner) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// testClock is 1000 seconds after pass_start of the scan fixtures.
var testClock = time.Unix(1795401000, 0)

// realLists names the zpool list captured together with a real status
// file, where it is not list-healthy.json.
var realLists = map[string]string{
	"scrub-paused":    "real/list-file-backed.json",
	"checksum-errors": "real/list-file-backed.json",
	"faulted":         "real/list-file-backed-degraded.json",
}

// testService returns a service with a fake runner for the given fixture
// scenario ("<name>" for the hand-made <name>-list/-status.json, or
// "real/<name>" for real/list-healthy.json plus real/status-<name>.json), a fake zpool binary and module directory, and a log buffer.
func testService(t *testing.T, scenario string) (*Service, *fakeRunner, *strings.Builder) {
	t.Helper()
	dir := t.TempDir()
	zpool := filepath.Join(dir, "zpool")
	if err := os.WriteFile(zpool, []byte("#!/bin/false\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	zfs := filepath.Join(dir, "zfs")
	if err := os.WriteFile(zfs, []byte("#!/bin/false\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	module := filepath.Join(dir, "module")
	if err := os.Mkdir(module, 0o755); err != nil {
		t.Fatal(err)
	}
	r := &fakeRunner{}
	if scenario != "" {
		listFile, statusFile := scenario+"-list.json", scenario+"-status.json"
		if name, ok := strings.CutPrefix(scenario, "real/"); ok {
			// Real captured output: the file-backed samples have their
			// own zpool list; all others share list-healthy.json.
			listFile, statusFile = "real/list-healthy.json", "real/status-"+name+".json"
			if l, ok := realLists[name]; ok {
				listFile = l
			}
		}
		r.set(zpool, listArgs, fixture(t, listFile), nil)
		r.set(zpool, statusArgs, fixture(t, statusFile), nil)
	}
	r.set(FindmntPath, findmntArgs, nil, &CommandError{Command: "findmnt", ExitCode: 1})
	log := &strings.Builder{}
	s := NewService(r, slog.New(slog.NewTextHandler(log, nil)))
	s.zpoolPath, s.zfsPath, s.moduleDir = zpool, zfs, module
	s.now = func() time.Time { return testClock }
	s.statPath = func(string) error { return nil } // protected paths exist
	return s, r, log
}
