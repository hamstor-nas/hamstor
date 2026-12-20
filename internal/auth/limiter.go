// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"sync"
	"time"
)

// Limiter counts failed logins per source IP. After max failures within the
// window, the source is blocked for the lockout duration. A successful login
// resets the counter. State is kept in memory only.
//
// Attempts in progress count towards the limit, so that parallel requests
// cannot get more than max password checks past it.
type Limiter struct {
	max     int
	window  time.Duration
	lockout time.Duration
	now     func() time.Time

	mu      sync.Mutex
	sources map[string]*source
}

type source struct {
	failures    int
	windowStart time.Time
	pending     int
	lockedUntil time.Time
}

// NewLimiter returns a limiter. The window for counting failures is the
// lockout duration.
func NewLimiter(maxFailures int, lockout time.Duration, now func() time.Time) *Limiter {
	return &Limiter{
		max:     maxFailures,
		window:  lockout,
		lockout: lockout,
		now:     now,
		sources: map[string]*source{},
	}
}

// Begin registers a login attempt from ip. If the source is blocked, it
// returns false and how long the client should wait. Otherwise the caller
// must call exactly one of Fail or Succeed afterwards.
func (l *Limiter) Begin(ip string) (ok bool, retryAfter time.Duration) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	s := l.sources[ip]
	if s == nil {
		if len(l.sources) >= sweepThreshold {
			l.sweepLocked(now)
		}
		s = &source{windowStart: now}
		l.sources[ip] = s
	}
	if now.Before(s.lockedUntil) {
		return false, s.lockedUntil.Sub(now)
	}
	if now.Sub(s.windowStart) >= l.window {
		s.failures, s.windowStart = 0, now
	}
	if s.failures+s.pending >= l.max {
		// Only reachable while other attempts are still running.
		return false, time.Second
	}
	s.pending++
	return true, 0
}

// Fail records a failed attempt. It returns true if this failure started a
// lockout.
func (l *Limiter) Fail(ip string) (locked bool) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	s := l.sources[ip]
	if s == nil {
		return false
	}
	s.pending--
	if now.Sub(s.windowStart) >= l.window {
		s.failures, s.windowStart = 0, now
	}
	s.failures++
	if s.failures >= l.max {
		s.failures = 0
		s.lockedUntil = now.Add(l.lockout)
		return true
	}
	return false
}

// Cancel ends an attempt that was not decided (e.g. no PAM slot was free);
// it counts neither as failure nor as success.
func (l *Limiter) Cancel(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s := l.sources[ip]; s != nil {
		s.pending--
	}
}

// Succeed records a successful login and resets the counter of the source.
func (l *Limiter) Succeed(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	s := l.sources[ip]
	if s == nil {
		return
	}
	s.pending--
	s.failures = 0
	l.sweepLocked(l.now())
}

// sweepThreshold is the number of tracked sources above which a new source
// triggers a sweep.
const sweepThreshold = 1024

// sweepLocked removes sources that are neither blocked, nor counting, nor
// busy, so that the map does not grow without bound.
func (l *Limiter) sweepLocked(now time.Time) {
	for ip, s := range l.sources {
		idle := s.pending == 0 && !now.Before(s.lockedUntil) &&
			(s.failures == 0 || now.Sub(s.windowStart) >= l.window)
		if idle {
			delete(l.sources, ip)
		}
	}
}
