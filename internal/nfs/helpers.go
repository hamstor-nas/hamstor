// SPDX-License-Identifier: AGPL-3.0-only

package nfs

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

// MaskHelpers stops the helpers for good: masked units are not started by
// nfs-server.service (which only wants them), by sockets.target or at boot.
// "systemctl unmask" with the same units undoes it.
var MaskHelpers = append([]string{SystemctlPath, "mask", "--now"}, Helpers...)

// helperUsers are the units that want or need the helpers on Debian 13
// without a further user: the helpers themselves, the NFS server and the
// targets that start them at boot.
var helperUsers = []string{
	"rpcbind.socket", "rpcbind.service", "rpc-statd.service",
	Unit, "nfs-kernel-server.service", "nfs-utils.service",
	"sockets.target", "multi-user.target",
}

// helperDeps are the properties of systemd that list the units that need,
// want or are part of a unit.
const helperDeps = "RequiredBy,RequisiteOf,WantedBy,BoundBy,UpheldBy,ConsistsOf,TriggeredBy"

var unitName = regexp.MustCompile(`^[A-Za-z0-9:_.@\\-]{1,256}$`)

// HelperState is what systemd says about the helpers.
type HelperState struct {
	// Masked: all helpers are masked; there is nothing to do.
	Masked bool
	// Users are other units that need or want one of the helpers.
	Users []string
}

// ReadHelpers asks systemd which other units use the helpers. A name that is
// not a plain unit name counts as a user, under the name "?".
func ReadHelpers(ctx context.Context, r sysexec.Runner) (HelperState, error) {
	out, err := r.Run(ctx, SystemctlPath, append([]string{"show", "--property=Id,LoadState," + helperDeps}, Helpers...)...)
	if err != nil {
		return HelperState{}, err
	}
	st := HelperState{Masked: true}
	seen := 0
	for block := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n\n") {
		seen++
		for line := range strings.Lines(block) {
			k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
			switch {
			case k == "LoadState":
				st.Masked = st.Masked && v == "masked"
			case k != "" && k != "Id" && slices.Contains(strings.Split(helperDeps, ","), k):
				for _, u := range strings.Fields(v) {
					if !unitName.MatchString(u) {
						u = "?"
					}
					if !slices.Contains(helperUsers, u) && !slices.Contains(st.Users, u) {
						st.Users = append(st.Users, u)
					}
				}
			}
		}
	}
	if seen != len(Helpers) {
		return HelperState{}, errors.New("systemctl show: unexpected output")
	}
	slices.Sort(st.Users)
	return st, nil
}

// maxMountLines limits what is read of the mount table and of fstab.
const maxMountLines = 10000

// OldMounts lists the mount points of NFS mounts of this machine as a client
// that may use NFSv2 or NFSv3, which need rpcbind and statd: in the mount
// table (mountsFile, e.g. /proc/self/mounts) the type "nfs" (NFSv4 is "nfs4"),
// in fstab the type "nfs" unless the version is 4, and a missing file is no
// error. The names are cleaned of control characters.
func OldMounts(mountsFile, fstab string) ([]string, error) {
	var out []string
	add := func(p string) {
		p = clean(p)
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	err := eachMount(mountsFile, func(f []string) {
		if f[2] == "nfs" {
			add(f[1])
		}
	})
	if err != nil {
		return nil, err
	}
	err = eachMount(fstab, func(f []string) {
		if f[2] == "nfs" && !version4(f) {
			add(f[1])
		}
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return out, nil
}

// version4 reports whether the options of an fstab line ask for NFSv4.
func version4(f []string) bool {
	if len(f) < 4 {
		return false
	}
	for o := range strings.SplitSeq(f[3], ",") {
		k, v, _ := strings.Cut(o, "=")
		if (k == "vers" || k == "nfsvers") && (v == "4" || strings.HasPrefix(v, "4.")) {
			return true
		}
	}
	return false
}

func eachMount(name string, fn func([]string)) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, 4<<20))
	for n := 0; sc.Scan() && n < maxMountLines; n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if fields := strings.Fields(line); len(fields) >= 3 {
			fn(fields)
		}
	}
	return sc.Err()
}

// clean unescapes a path of the mount table and removes control characters.
func clean(p string) string {
	p = unescape(p)
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, p)
}
