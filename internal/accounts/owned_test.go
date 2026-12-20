// SPDX-License-Identifier: AGPL-3.0-only

package accounts

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/secrets"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

type runnerFunc func(path string, args []string) error

func (f runnerFunc) Run(_ context.Context, path string, args ...string) ([]byte, error) {
	return nil, f(path, args)
}

func (f runnerFunc) RunInput(_ context.Context, _ secrets.Secret, path string, args ...string) ([]byte, error) {
	return nil, f(path, args)
}

func TestSearchMounts(t *testing.T) {
	data := `21 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw
22 21 0:20 / /proc rw - proc proc rw
23 21 8:5 / /var rw shared:2 - ext4 /dev/sda5 rw
24 21 8:5 /log /mnt/my\040logs rw - ext4 /dev/sda5 rw
25 21 0:44 / /tank rw - zfs tank rw
26 21 0:50 / /net rw - nfs4 server:/x rw
27 21 0:51 / /net2 rw - cifs //server/x rw
28 21 0:52 / /tmp rw - tmpfs tmpfs rw
29 21 8:17 /data /srv/with\040space rw - xfs /dev/sdb1 rw
30 21 0:60 /@ /b1 rw - btrfs /dev/sdc rw
31 21 0:60 /@home /b2 rw - btrfs /dev/sdc rw
32 21 0:70 / /fuse rw - fuse.sshfs x rw
broken line
`
	if got := searchMounts([]byte(data)); !slices.Equal(got, []string{"/", "/b1", "/b2", "/srv/with space", "/var"}) {
		t.Errorf("%q", got)
	}
}

func TestOwned(t *testing.T) {
	e := newEnv(t)
	e.write("mountinfo", "29 1 8:1 / / rw - ext4 /dev/x rw\n")
	e.datasets = []string{"tank", "tank/a", "old", "tank/locked"}
	e.zfs["tank\tgroupobjused@1500"], e.zfs["tank\tgroupused@1500"] = "5", "512"
	e.zfs["tank/a\tgroupobjused@1500"] = "2000"
	e.zfs["old\tgroupobjused@1500"], e.zfs["old\tgroupused@1500"] = "-", "512" // a pool without the feature
	e.zfs["tank/locked"] = "-"
	e.findOut, e.findErr = "xxx", &sysexec.CommandError{ExitCode: -1, Err: errors.New("timed out")}
	o := e.svc.owned(t.Context(), "group", 1500)
	if o.Files != 2008 || o.Complete || !slices.Equal(o.Datasets, []DatasetFiles{{"tank/a", 2000}, {"tank", 5}}) || !slices.Equal(o.Unknown, []string{"old", "tank/locked"}) {
		t.Errorf("%+v", o)
	}
	// A pool without the feature, but nothing in it.
	e.datasets, e.findErr = []string{"old"}, nil
	e.zfs["old\tgroupused@1500"] = "0"
	if o := e.svc.owned(t.Context(), "group", 1500); o.Files != 3 || !o.Complete {
		t.Errorf("%+v", o)
	}
	e.zfsErr = errors.New("x")
	if o := e.svc.owned(t.Context(), "group", 1500); o.Complete {
		t.Errorf("%+v", o)
	}
}

func TestParseUsageRejects(t *testing.T) {
	for _, s := range []string{"tank\n", "tank\tuserused@1\tx\n", "tank\tuserused@1\n"} {
		if _, err := parseUsage([]byte(s)); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}
