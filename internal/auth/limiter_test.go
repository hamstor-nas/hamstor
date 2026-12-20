// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"fmt"
	"testing"
	"time"
)

func fail(t *testing.T, l *Limiter, ip string) bool {
	t.Helper()
	ok, _ := l.Begin(ip)
	if !ok {
		t.Fatalf("attempt from %s blocked unexpectedly", ip)
	}
	return l.Fail(ip)
}

func TestLimiterLocksAfterMaxFailures(t *testing.T) {
	clock := newFakeClock()
	l := NewLimiter(5, 15*time.Minute, clock.Now)

	for i := 1; i <= 4; i++ {
		if fail(t, l, "192.0.2.1") {
			t.Fatalf("locked after %d failures", i)
		}
	}
	if !fail(t, l, "192.0.2.1") {
		t.Fatal("not locked after 5 failures")
	}
	ok, retry := l.Begin("192.0.2.1")
	if ok || retry != 15*time.Minute {
		t.Fatalf("Begin = %v, %v; want blocked for 15m", ok, retry)
	}
	// Other sources are not affected.
	if ok, _ := l.Begin("192.0.2.2"); !ok {
		t.Error("other source blocked")
	}
}

func TestLimiterLockoutExpires(t *testing.T) {
	clock := newFakeClock()
	l := NewLimiter(2, 15*time.Minute, clock.Now)
	fail(t, l, "192.0.2.1")
	fail(t, l, "192.0.2.1")

	clock.Advance(10 * time.Minute)
	if ok, retry := l.Begin("192.0.2.1"); ok || retry != 5*time.Minute {
		t.Fatalf("Begin = %v, %v; want blocked for 5m more", ok, retry)
	}
	clock.Advance(5 * time.Minute)
	if ok, _ := l.Begin("192.0.2.1"); !ok {
		t.Fatal("still blocked after the lockout")
	}
	// The counter starts from zero again.
	if l.Fail("192.0.2.1") {
		t.Error("locked again after a single failure")
	}
}

func TestLimiterSuccessResets(t *testing.T) {
	l := NewLimiter(3, 15*time.Minute, newFakeClock().Now)
	fail(t, l, "192.0.2.1")
	fail(t, l, "192.0.2.1")
	l.Begin("192.0.2.1")
	l.Succeed("192.0.2.1")
	fail(t, l, "192.0.2.1")
	if fail(t, l, "192.0.2.1") {
		t.Error("success did not reset the counter")
	}
}

func TestLimiterWindow(t *testing.T) {
	clock := newFakeClock()
	l := NewLimiter(3, 15*time.Minute, clock.Now)
	fail(t, l, "192.0.2.1")
	fail(t, l, "192.0.2.1")
	clock.Advance(16 * time.Minute) // failures outside the window are forgotten
	if fail(t, l, "192.0.2.1") {
		t.Error("old failures counted after the window")
	}
	if fail(t, l, "192.0.2.1") {
		t.Error("locked after 2 failures in the new window")
	}
	if !fail(t, l, "192.0.2.1") {
		t.Error("not locked after 3 failures in the window")
	}
}

func TestLimiterCountsPendingAttempts(t *testing.T) {
	l := NewLimiter(3, 15*time.Minute, newFakeClock().Now)
	for i := 0; i < 3; i++ {
		if ok, _ := l.Begin("192.0.2.1"); !ok {
			t.Fatalf("parallel attempt %d blocked", i+1)
		}
	}
	ok, retry := l.Begin("192.0.2.1")
	if ok || retry != time.Second {
		t.Fatalf("4th parallel attempt: %v, %v; want blocked for 1s", ok, retry)
	}
	l.Fail("192.0.2.1")
	l.Fail("192.0.2.1")
	if !l.Fail("192.0.2.1") {
		t.Error("3 failed parallel attempts did not lock")
	}
}

func TestLimiterSweep(t *testing.T) {
	clock := newFakeClock()
	l := NewLimiter(5, 15*time.Minute, clock.Now)
	for i := 0; i < sweepThreshold; i++ {
		fail(t, l, fmt.Sprintf("10.0.%d.%d", i/256, i%256))
	}
	clock.Advance(16 * time.Minute)
	l.Begin("192.0.2.1")
	if n := len(l.sources); n != 1 {
		t.Errorf("%d sources tracked after sweep, want 1", n)
	}
}
