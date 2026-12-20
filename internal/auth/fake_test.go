// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"context"
	"sync"
	"time"

	"github.com/hamstor-nas/hamstor/internal/secrets"
)

// fakeAuthenticator accepts exactly the configured user/password pairs.
// It exists in test code only; production code has no way to bypass PAM.
type fakeAuthenticator struct {
	users map[string]string
	err   error // returned for every call if set (simulates a PAM error)
	// unavailable, if set, is returned by Available (simulates a missing
	// /etc/pam.d/hamstor).
	unavailable error
	mu          sync.Mutex
	calls       int
}

func (f *fakeAuthenticator) Authenticate(_ context.Context, username string, password secrets.Secret) error {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if pw, ok := f.users[username]; ok && pw == password.Reveal() {
		return nil
	}
	return ErrDenied
}

func (f *fakeAuthenticator) Available() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.unavailable
}

func (f *fakeAuthenticator) setUnavailable(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unavailable = err
}

// fakeGroups maps group names to GIDs and users to their GIDs.
type fakeGroups struct {
	groups map[string]string
	users  map[string][]string
}

func (f fakeGroups) GroupID(name string) (string, error) {
	gid, ok := f.groups[name]
	if !ok {
		return "", ErrGroupNotFound
	}
	return gid, nil
}

func (f fakeGroups) UserGroupIDs(username string) ([]string, error) {
	gids, ok := f.users[username]
	if !ok {
		return nil, ErrUserNotFound
	}
	return gids, nil
}

// fakeClock is a manually advanced clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}
