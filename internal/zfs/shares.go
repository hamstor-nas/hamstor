// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"net/http"
	"slices"
	"strings"
)

// Network shares (internal/shares) serve the mountpoints of file systems. A
// dataset that is shared is not destroyed or moved: the share would then serve
// an empty directory of the file system below.

// Share is a share of a file system.
type Share struct{ Name, Dataset, Path string }

// Error codes.
const (
	CodeDatasetShared = "dataset_shared"
	CodeSharesUnknown = "shares_unknown"
)

// SetShares sets the function that lists the shares now. An error refuses
// what would need the answer.
func (a *Actions) SetShares(f func() ([]Share, error)) { a.shares = f }

// LockPool reserves a pool while something else depends on its datasets.
func (a *Actions) LockPool(name string) (unlock func(), ok bool) {
	if !a.lock(name) {
		return nil, false
	}
	return func() { a.unlock(name) }, true
}

// checkShared refuses an action on a file system that is shared; with below,
// also if one below it is.
func (a *Actions) checkShared(set *datasetSet, name string, below bool) error {
	if a.shares == nil {
		return nil
	}
	list, err := a.shares()
	if err != nil {
		a.log.Warn("the shares cannot be read; refusing the action", "error", err)
		return reject(http.StatusConflict, CodeSharesUnknown)
	}
	affected := func(dataset string) bool {
		return dataset == name || below && strings.HasPrefix(dataset, name+"/")
	}
	var names []string
	for _, s := range list {
		// The name of the dataset can have changed, or the path.
		hit := affected(s.Dataset)
		for i := range set.list {
			d := &set.list[i]
			hit = hit || d.Mountpoint == s.Path && affected(d.Name)
		}
		if hit {
			names = append(names, s.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	slices.Sort(names)
	return &actionError{status: http.StatusConflict, code: CodeDatasetShared, message: someNames(names), refused: true}
}

// sharesOfPool names the shares for the preview of an export. Exporting is not
// refused: the shares work again after the import.
func (a *Actions) sharesOfPool(pool string) []string {
	if a.shares == nil {
		return nil
	}
	list, err := a.shares()
	if err != nil {
		a.log.Warn("the shares cannot be read", "error", err)
		return nil
	}
	var names []string
	for _, s := range list {
		if p, _, _ := strings.Cut(s.Dataset, "/"); p == pool {
			names = append(names, s.Name)
		}
	}
	slices.Sort(names)
	return names
}

// Filesystem is a file system as the shares module needs it.
type Filesystem struct {
	Name, Pool, Mountpoint string
	Mounted, KeyLoaded     bool
	// Protected: it holds a part of the running system.
	Protected bool
}

// Filesystems reads the file systems now; never a stale result.
func (s *Service) Filesystems(ctx context.Context) ([]Filesystem, error) {
	set, err := s.readDatasets(ctx)
	if err != nil {
		return nil, err
	}
	prot, err := s.Protection(ctx)
	if err != nil {
		return nil, err
	}
	var out []Filesystem
	for i := range set.list {
		d := &set.list[i]
		if d.Type != TypeFilesystem {
			continue
		}
		_, protected := prot.Datasets[d.Name]
		out = append(out, Filesystem{d.Name, d.Pool, d.Mountpoint, d.Mounted, d.KeyLoaded, protected})
	}
	return out, nil
}
