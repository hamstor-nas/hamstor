// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"errors"
	"testing"
)

func TestIsMember(t *testing.T) {
	groups := fakeGroups{
		groups: map[string]string{"hamstor-admin": "1500", "users": "100"},
		users: map[string][]string{
			"primary":       {"1500"},         // admin group as primary group
			"supplementary": {"1000", "1500"}, // admin group as supplementary group
			"other":         {"1000", "100"},
		},
	}
	tests := []struct {
		user string
		want bool
	}{
		{"primary", true},
		{"supplementary", true},
		{"other", false},
	}
	for _, tt := range tests {
		got, err := isMember(groups, tt.user, "hamstor-admin")
		if err != nil || got != tt.want {
			t.Errorf("isMember(%s) = %v, %v; want %v", tt.user, got, err, tt.want)
		}
	}
	if _, err := isMember(groups, "nobody", "hamstor-admin"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("unknown user: err = %v, want ErrUserNotFound", err)
	}
	if _, err := isMember(groups, "primary", "missing"); !errors.Is(err, ErrGroupNotFound) {
		t.Errorf("missing group: err = %v, want ErrGroupNotFound", err)
	}
}

func TestSystemGroupsMissingGroup(t *testing.T) {
	if _, err := (SystemGroups{}).GroupID("hamstor-nonexistent-group"); !errors.Is(err, ErrGroupNotFound) {
		t.Errorf("err = %v, want ErrGroupNotFound", err)
	}
}

func TestSystemGroupsMissingUser(t *testing.T) {
	if _, err := (SystemGroups{}).UserGroupIDs("hamstor-nonexistent-user"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("err = %v, want ErrUserNotFound", err)
	}
}

func TestSystemGroupsRoot(t *testing.T) {
	// root exists on every Debian system with primary group root (GID 0).
	member, err := isMember(SystemGroups{}, "root", "root")
	if err != nil || !member {
		t.Errorf("isMember(root, root) = %v, %v", member, err)
	}
}
