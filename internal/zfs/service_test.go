// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestValidPoolName(t *testing.T) {
	for name, want := range map[string]bool{
		"tank": true, "Tank_2": true, "my pool": true, "a.b:c-d": true, "c": true, "cache": true, "logs": true,
		"": false, "2tank": false, "_tank": false, "tank/data": false, "tank@snap": false, "tank%": false,
		"mirror": false, "mirrorpool": false, "raidz1": false, "draid": false, "spare1": false, "log": false,
		"c0": false, "c1d0": false, "tänk": false, "tank\n": false, "../etc": false,
		strings.Repeat("a", 255): true, strings.Repeat("a", 256): false,
	} {
		if got := ValidPoolName(name); got != want {
			t.Errorf("ValidPoolName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestParseRootPools(t *testing.T) {
	out := []byte(`{"filesystems":[
		{"target":"/","source":"rpool/ROOT/debian","fstype":"zfs"},
		{"target":"/boot","source":"bpool/BOOT/debian","fstype":"zfs"},
		{"target":"/home","source":"rpool/home","fstype":"zfs"},
		{"target":"/srv/tank","source":"tank","fstype":"zfs"},
		{"target":"/usr","source":"bad%pool/usr","fstype":"zfs"},
		{"target":"/boot","source":"/dev/sda1","fstype":"ext4"}]}`)
	got, err := parseRootPools(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got["rpool"] || !got["bpool"] {
		t.Errorf("root pools %v, want rpool and bpool", got)
	}
	if got, err := parseRootPools(nil); err != nil || len(got) != 0 {
		t.Errorf("empty output: %v %v", got, err)
	}
	if _, err := parseRootPools([]byte("{")); err == nil {
		t.Error("invalid JSON accepted")
	}
}

func TestStatusMarksRootPool(t *testing.T) {
	s, r, _ := testService(t, "real/healthy")
	r.set(FindmntPath, findmntArgs, []byte(`{"filesystems":[{"target":"/","source":"tank/ROOT/debian","fstype":"zfs"}]}`), nil)
	pools := s.Status(context.Background()).Pools
	if pools[0].Name != "scratch" || pools[0].IsRootPool || pools[1].Name != "tank" || !pools[1].IsRootPool {
		t.Errorf("tank holds / and must be the only root pool: %+v", pools)
	}
	if st := s.Status(context.Background()); st.RootPoolStatus != RootPoolDetected {
		t.Errorf("root_pool_status %q, want detected", st.RootPoolStatus)
	}
}

func TestStatusNoRootPoolWhenNothingMounted(t *testing.T) {
	s, _, log := testService(t, "real/healthy") // findmnt exits 1 without output
	st := s.Status(context.Background())
	if st.Pools[0].IsRootPool || st.RootPoolStatus != RootPoolDetected {
		t.Errorf("no ZFS mount means detected, no root pool: %+v", st)
	}
	if log.Len() != 0 {
		t.Errorf("unexpected log output:\n%s", log)
	}
}

func TestStatusFindmntFailureWarnsOnce(t *testing.T) {
	s, r, log := testService(t, "real/healthy")
	r.set(FindmntPath, findmntArgs, nil, &CommandError{Command: "findmnt", ExitCode: -1, Err: errors.New("timed out")})
	for i := 0; i < 3; i++ {
		st := s.Status(context.Background())
		if st.Error != "" || st.Pools[0].IsRootPool || st.RootPoolStatus != RootPoolUnknown {
			t.Fatalf("status %+v", st)
		}
	}
	if n := strings.Count(log.String(), "level=WARN"); n != 1 {
		t.Errorf("%d WARN lines, want 1:\n%s", n, log)
	}
}

func TestStatusUsesFixedCommands(t *testing.T) {
	s, r, _ := testService(t, "real/healthy")
	s.Status(context.Background())
	want := []string{
		s.zpoolPath + " list -j --json-int -p -o name,size,allocated,free,fragmentation,capacity,health,readonly,feature@lz4_compress",
		s.zpoolPath + " status -j --json-int -p",
		FindmntPath + " --json --list --types zfs --output TARGET,SOURCE,FSTYPE",
	}
	if strings.Join(r.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(r.calls, "\n"), strings.Join(want, "\n"))
	}
}

func TestStatusNoPools(t *testing.T) {
	s, r, _ := testService(t, "")
	r.set(s.zpoolPath, listArgs, []byte(`{"output_version":{"command":"zpool list"},"pools":{}}`), nil)
	r.set(s.zpoolPath, statusArgs, []byte(`{"output_version":{"command":"zpool status"},"pools":{}}`), nil)
	st := s.Status(context.Background())
	if !st.Available || st.Error != "" || st.Pools == nil || len(st.Pools) != 0 {
		t.Errorf("status %+v", st)
	}
}

func TestStatusCommandFailure(t *testing.T) {
	s, r, log := testService(t, "")
	failing := &CommandError{Command: "zpool status", ExitCode: 1, Stderr: "boom", Err: errors.New("exit status 1")}
	r.set(s.zpoolPath, listArgs, fixture(t, "real/list-healthy.json"), nil)
	r.set(s.zpoolPath, statusArgs, nil, failing)

	// No earlier result: error and no pools.
	for i := 0; i < 3; i++ {
		st := s.Status(context.Background())
		if !st.Available || st.Error != ErrorCommandFailed || len(st.Pools) != 0 || st.StaleSince != nil {
			t.Fatalf("status %+v", st)
		}
	}
	if n := strings.Count(log.String(), "level=ERROR"); n != 1 || !strings.Contains(log.String(), "boom") {
		t.Errorf("want one ERROR with stderr:\n%s", log)
	}
	r.set(s.zpoolPath, statusArgs, fixture(t, "real/status-healthy.json"), nil)
	if st := s.Status(context.Background()); st.Error != "" || st.StaleSince != nil {
		t.Errorf("after recovery: %+v", st)
	}
	if !strings.Contains(log.String(), "works again") {
		t.Errorf("no recovery message:\n%s", log)
	}
}

func TestStatusStaleData(t *testing.T) {
	s, r, _ := testService(t, "real/healthy")
	clock := testClock
	s.now = func() time.Time { return clock }
	good := s.Status(context.Background())
	if good.Error != "" || len(good.Pools) != 2 {
		t.Fatalf("status %+v", good)
	}
	goodAt := clock

	// A later poll fails: the last data comes back, marked stale with
	// the time of the last successful read.
	clock = clock.Add(time.Minute)
	r.set(s.zpoolPath, statusArgs, nil, &CommandError{Command: "zpool status", ExitCode: -1, Err: errors.New("timed out")})
	for i := 0; i < 2; i++ {
		st := s.Status(context.Background())
		if st.Error != ErrorCommandFailed || st.StaleSince == nil || !st.StaleSince.Equal(goodAt) ||
			len(st.Pools) != 2 || st.Pools[1].Name != "tank" || len(st.Pools[1].VdevGroups) != 1 ||
			st.RootPoolStatus != RootPoolDetected {
			t.Fatalf("stale status %+v", st)
		}
	}

	// The list handler drops the vdev trees of its copy, not of the cache.
	serveAPI(s, "GET", "/api/pools")
	if st := s.Status(context.Background()); len(st.Pools[1].VdevGroups) != 1 {
		t.Error("list handler modified the cached pools")
	}

	// Recovery: fresh data, no longer stale.
	r.set(s.zpoolPath, statusArgs, fixture(t, "real/status-degraded.json"), nil)
	st := s.Status(context.Background())
	if st.Error != "" || st.StaleSince != nil || poolNamed(t, st.Pools, "tank").Health != HealthDegraded {
		t.Errorf("after recovery: %+v", st)
	}

	// ZFS gone in between: the cached data is dropped, so a failing read
	// afterwards shows no stale data.
	r.set(s.zpoolPath, statusArgs, nil, &CommandError{Command: "zpool status", ExitCode: 1, Err: errors.New("exit status 1")})
	if err := os.Remove(s.moduleDir); err != nil {
		t.Fatal(err)
	}
	s.Status(context.Background())
	if err := os.Mkdir(s.moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if st := s.Status(context.Background()); st.Error != ErrorCommandFailed || st.StaleSince != nil || len(st.Pools) != 0 {
		t.Errorf("stale data survived ZFS becoming unavailable: %+v", st)
	}
}

func TestZFSNotAvailable(t *testing.T) {
	s, r, log := testService(t, "real/healthy")

	// Module not loaded.
	if err := os.Remove(s.moduleDir); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		st := s.Status(context.Background())
		if st.Available || st.Reason != ReasonModuleNotLoaded || st.Pools == nil || len(st.Pools) != 0 {
			t.Fatalf("status %+v", st)
		}
	}
	if r.callCount() != 0 {
		t.Errorf("ran %d commands without ZFS", r.callCount())
	}
	if n := strings.Count(log.String(), "level=WARN"); n != 1 {
		t.Errorf("%d WARN lines, want 1:\n%s", n, log)
	}

	// zpool missing.
	if err := os.Remove(s.zpoolPath); err != nil {
		t.Fatal(err)
	}
	if reason := s.CheckAvailable(); reason != ReasonZpoolMissing {
		t.Errorf("reason %q", reason)
	}

	// Both back: available without a restart.
	if err := os.Mkdir(s.moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.zpoolPath, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if st := s.Status(context.Background()); !st.Available || len(st.Pools) != 2 {
		t.Errorf("status %+v", st)
	}
	if !strings.Contains(log.String(), "ZFS is available") {
		t.Errorf("no INFO when ZFS became available:\n%s", log)
	}
}

func TestCheckAvailableStartupWarning(t *testing.T) {
	s, _, log := testService(t, "")
	s.zpoolPath = "/nonexistent/zpool"
	if s.CheckAvailable() != ReasonZpoolMissing {
		t.Fatal("zpool not reported missing")
	}
	if !strings.Contains(log.String(), "level=WARN") || !strings.Contains(log.String(), "reason="+ReasonZpoolMissing) {
		t.Errorf("no startup WARN:\n%s", log)
	}
}
