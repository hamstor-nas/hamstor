// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/drives"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// The loops check at once, react to a new interval and end with the context.
func TestRun(t *testing.T) {
	e := newEnv(t)
	var pools, drv atomic.Int32
	e.svc.o.Pools = func(context.Context) zfs.Status { pools.Add(1); return e.pools }
	e.svc.o.Drives = func(_ context.Context, maxAge time.Duration) drives.Status {
		if maxAge >= Debounce {
			t.Errorf("max age %v would let one reading confirm itself", maxAge)
		}
		drv.Add(1)
		return e.drives
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.svc.Run(ctx); close(done) }()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for range 200 {
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timeout: " + what)
	}
	wait("first checks", func() bool { return pools.Load() == 1 && drv.Load() == 1 })
	if rec := e.do("PUT", settingsPath, `{"drive_check_interval_seconds":60}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	wait("check after a new interval", func() bool { return drv.Load() == 2 })
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run does not end")
	}
}
