// SPDX-License-Identifier: AGPL-3.0-only

// Package auth implements the login to the web UI: password check via PAM,
// admin group check, in-memory sessions with CSRF tokens and brute-force
// protection per source IP.
//
// There is deliberately no way to disable PAM or to accept any password at
// runtime. The only Authenticator besides PAM is a fake in test code.
package auth

import (
	"context"
	"errors"
	"fmt"
	"os/user"
	"slices"

	"github.com/hamstor-nas/hamstor/internal/secrets"
)

// ErrDenied means the credentials were rejected (wrong password, unknown
// user, expired account, ...). Callers must not tell these cases apart in
// responses to the client.
var ErrDenied = errors.New("authentication denied")

// Authenticator checks a user name and password.
type Authenticator interface {
	// Authenticate returns nil if the credentials are valid and the account
	// may be used, ErrDenied if they are rejected, or another error if the
	// check itself failed (e.g. broken PAM configuration).
	Authenticate(ctx context.Context, username string, password secrets.Secret) error
	// Available returns nil if the authenticator is set up and may be
	// used. A non-nil error means logins are refused without calling
	// Authenticate (fail closed).
	Available() error
}

// ErrUnavailable means logins are refused because the authenticator is not
// set up (for PAM: /etc/pam.d/hamstor is missing).
var ErrUnavailable = errors.New("login is not available")

// ErrGroupNotFound means the configured admin group does not exist.
var ErrGroupNotFound = errors.New("admin group does not exist")

// ErrUserNotFound means the user account does not exist (any more).
var ErrUserNotFound = errors.New("user does not exist")

// GroupResolver looks up group membership. The production implementation
// uses the system databases (NSS) via os/user.
type GroupResolver interface {
	// GroupID returns the GID of the named group, or ErrGroupNotFound.
	GroupID(name string) (string, error)
	// UserGroupIDs returns the GIDs of all groups of the user, primary and
	// supplementary, or ErrUserNotFound.
	UserGroupIDs(username string) ([]string, error)
}

// SystemGroups is the GroupResolver for the local system.
type SystemGroups struct{}

// GroupID implements GroupResolver.
func (SystemGroups) GroupID(name string) (string, error) {
	g, err := user.LookupGroup(name)
	var unknown user.UnknownGroupError
	if errors.As(err, &unknown) {
		return "", ErrGroupNotFound
	}
	if err != nil {
		return "", fmt.Errorf("look up group: %w", err)
	}
	return g.Gid, nil
}

// UserGroupIDs implements GroupResolver.
func (SystemGroups) UserGroupIDs(username string) ([]string, error) {
	u, err := user.Lookup(username)
	var unknown user.UnknownUserError
	if errors.As(err, &unknown) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("look up user: %w", err)
	}
	// GroupIds includes the primary group (getgrouplist); add it
	// explicitly anyway, in case an NSS backend leaves it out.
	gids, err := u.GroupIds()
	if err != nil {
		return nil, fmt.Errorf("look up groups of user: %w", err)
	}
	return append(gids, u.Gid), nil
}

// isMember reports whether the user belongs to the group, as primary or
// supplementary group. A missing group yields ErrGroupNotFound.
func isMember(groups GroupResolver, username, group string) (bool, error) {
	gid, err := groups.GroupID(group)
	if err != nil {
		return false, err
	}
	gids, err := groups.UserGroupIDs(username)
	if err != nil {
		return false, err
	}
	return slices.Contains(gids, gid), nil
}
