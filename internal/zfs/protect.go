// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
)

// Protected pools: the pools behind the mount targets the running system
// and hamstor itself need. Destructive pool actions (export now, destroy
// later) are refused for them. Each target is resolved with
// `findmnt --target`, which finds the filesystem containing the path (a
// path that is no mount point of its own belongs to its parent's
// filesystem). Only filesystems of type zfs count.
//
// Fail safe: if any target cannot be resolved (findmnt fails, prints
// nothing or something unusable), the protected set is unknown and the
// guarded actions are refused for all pools.

// ProtectedTargets are the mount targets whose pools are protected.
// /usr holds the program (/usr/lib/hamstor); /etc/hamstor and /var/lib/hamstor
// are listed on their own because each may be a dataset of its own.
var ProtectedTargets = []string{"/", "/boot", "/usr", "/var", "/etc/hamstor", "/var/lib/hamstor"}

// protectArgs returns findmnt's arguments for one target. --nofsroot
// drops the "[/subdir]" suffix of bind mounts from SOURCE.
func protectArgs(target string) []string {
	return []string{"--json", "--nofsroot", "--target", target, "--output", "TARGET,SOURCE,FSTYPE"}
}

// Protection is the result of the guard: which pools hold which targets.
type Protection struct {
	// Pools maps a pool name to the protected targets it holds, sorted.
	Pools map[string][]string
	// Datasets maps the datasets mounted there to the same targets.
	Datasets map[string][]string
}

// Targets returns the protected targets of a pool, or nil.
func (p Protection) Targets(pool string) []string { return p.Pools[pool] }

// errProtectionUnknown wraps every reason why the protected set cannot be
// determined.
var errProtectionUnknown = errors.New("cannot determine the protected pools")

// Protection resolves ProtectedTargets now. On any error the result must
// be treated as "every pool is protected".
func (s *Service) Protection(ctx context.Context) (Protection, error) {
	prot := Protection{Pools: map[string][]string{}, Datasets: map[string][]string{}}
	for _, target := range ProtectedTargets {
		// findmnt fails without a message for a missing path; name it.
		if err := s.statPath(target); err != nil {
			reason := "cannot be checked"
			if errors.Is(err, fs.ErrNotExist) {
				reason = "does not exist"
			}
			return Protection{}, fmt.Errorf("%w: %s %s", errProtectionUnknown, target, reason)
		}
		out, err := s.runner.Run(ctx, s.findmntPath, protectArgs(target)...)
		if err != nil {
			return Protection{}, fmt.Errorf("%w: findmnt for %s failed: %s", errProtectionUnknown, target, commandReason(err))
		}
		datasets, err := parseTargetDatasets(out)
		if err != nil {
			return Protection{}, fmt.Errorf("%w: findmnt for %s: %v", errProtectionUnknown, target, err)
		}
		for _, ds := range datasets {
			pool, _, _ := strings.Cut(ds, "/")
			prot.Pools[pool] = append(prot.Pools[pool], target)
			prot.Datasets[ds] = append(prot.Datasets[ds], target)
		}
	}
	for _, t := range prot.Pools {
		sort.Strings(t)
	}
	return prot, nil
}

// commandReason is the short reason of a failed command: its first error
// line, or the exit status.
func commandReason(err error) string {
	var ce *CommandError
	if errors.As(err, &ce) {
		if msg := shortMessage(ce.Stderr); msg != "" {
			return msg
		}
		if ce.Err != nil {
			return shortMessage(ce.Err.Error())
		}
	}
	return shortMessage(err.Error())
}

// parseTargetDatasets returns the ZFS datasets among the filesystems that
// `findmnt --json --target` printed for one target: usually none (not on
// ZFS) or one. Several entries (stacked mounts) are all taken into
// account. Anything unexpected is an error, never "not protected".
func parseTargetDatasets(data []byte) ([]string, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("no output")
	}
	var out struct {
		Filesystems *[]struct {
			Target *string `json:"target"`
			Source *string `json:"source"`
			FSType *string `json:"fstype"`
		} `json:"filesystems"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	if out.Filesystems == nil || len(*out.Filesystems) == 0 {
		return nil, errors.New("no filesystem in the output")
	}
	var datasets []string
	for _, fs := range *out.Filesystems {
		if fs.Target == nil || fs.FSType == nil || fs.Source == nil || *fs.Target == "" || *fs.FSType == "" {
			return nil, errors.New("filesystem entry without target, source or type")
		}
		if *fs.FSType != "zfs" {
			continue
		}
		pool, _, _ := strings.Cut(*fs.Source, "/")
		if !ValidPoolName(pool) {
			return nil, fmt.Errorf("zfs source %q does not start with a valid pool name", cleanText(*fs.Source))
		}
		datasets = append(datasets, *fs.Source)
	}
	return datasets, nil
}
