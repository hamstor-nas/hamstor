// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"sync"
	"time"
)

// ModuleDir exists while the zfs kernel module is loaded.
const ModuleDir = "/sys/module/zfs"

// Service reads the pool state. Every call asks the system again; nothing
// is cached (the system is the single source of truth).
type Service struct {
	runner      Runner
	log         *slog.Logger
	zpoolPath   string
	zfsPath     string
	findmntPath string
	moduleDir   string
	now         func() time.Time
	// statPath checks that a protected path exists (os.Lstat).
	statPath func(string) error

	// State of the last call, so that problems are logged once when they
	// appear and once when they clear, not on every poll.
	mu          sync.Mutex
	checked     bool
	lastReason  string
	lastErr     bool
	lastRootErr bool

	// The last successful result, shown greyed out (marked stale) while
	// reading fails. Display only: never used for decisions, dropped
	// when ZFS becomes unavailable.
	lastGood     []Pool
	lastGoodRoot string
	lastGoodAt   time.Time

	datasets datasetState
}

// NewService returns the service for the real system. log is the
// application log.
func NewService(runner Runner, log *slog.Logger) *Service {
	return &Service{
		runner:      runner,
		log:         log,
		zpoolPath:   ZpoolPath,
		zfsPath:     ZfsPath,
		findmntPath: FindmntPath,
		moduleDir:   ModuleDir,
		now:         time.Now,
		statPath:    func(p string) error { _, err := os.Lstat(p); return err },
	}
}

// CheckAvailable checks for zpool and the kernel module and returns "" or
// the reason why ZFS is not available. The first call logs one WARN if ZFS
// is not available; later calls log only changes.
func (s *Service) CheckAvailable() string {
	reason := ""
	if fi, err := os.Stat(s.zpoolPath); err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
		reason = ReasonZpoolMissing
	} else if _, err := os.Stat(s.moduleDir); err != nil {
		reason = ReasonModuleNotLoaded
	}

	s.mu.Lock()
	first, prev := !s.checked, s.lastReason
	s.checked, s.lastReason = true, reason
	s.mu.Unlock()

	switch {
	case reason != "" && (first || reason != prev):
		s.log.Warn("ZFS is not available; install zfsutils-linux and zfs-dkms and load the module (modprobe zfs)",
			"reason", reason, "zpool", s.zpoolPath, "module", s.moduleDir)
	case reason == "" && !first && prev != "":
		s.log.Info("ZFS is available")
	}
	return reason
}

// Status returns all pools, or why they cannot be shown.
func (s *Service) Status(ctx context.Context) Status {
	if reason := s.CheckAvailable(); reason != "" {
		s.mu.Lock()
		s.lastGood = nil
		s.mu.Unlock()
		return Status{Available: false, Reason: reason, Pools: []Pool{}}
	}
	pools, rootStatus, err := s.pools(ctx)
	s.noteError(err)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		st := Status{Available: true, Error: ErrorCommandFailed, Pools: []Pool{}}
		if s.lastGood != nil {
			// Keep showing the last data, marked as stale.
			at := s.lastGoodAt
			st.StaleSince = &at
			st.RootPoolStatus = s.lastGoodRoot
			st.Pools = append([]Pool(nil), s.lastGood...)
		}
		return st
	}
	// Callers may modify the returned slice (the list handler drops the
	// vdev trees), so the cache keeps its own copy.
	s.lastGood = append([]Pool(nil), pools...)
	s.lastGoodRoot = rootStatus
	s.lastGoodAt = s.now().UTC()
	return Status{Available: true, RootPoolStatus: rootStatus, Pools: pools}
}

func (s *Service) pools(ctx context.Context) ([]Pool, string, error) {
	listOut, err := s.runner.Run(ctx, s.zpoolPath, listArgs...)
	if err != nil {
		return nil, "", err
	}
	pools, skipped, err := parseList(listOut)
	if err != nil {
		return nil, "", err
	}
	for _, name := range skipped {
		s.log.Warn("skipping pool with an invalid name in zpool output", "pool", name)
	}

	statusOut, err := s.runner.Run(ctx, s.zpoolPath, statusArgs...)
	if err != nil {
		return nil, "", err
	}
	details, err := parseStatus(statusOut, s.now())
	if err != nil {
		return nil, "", err
	}
	roots, rootOK := s.rootPools(ctx)
	rootStatus := RootPoolDetected
	if !rootOK {
		rootStatus = RootPoolUnknown
	}

	for i := range pools {
		p := &pools[i]
		p.IsRootPool = roots[p.Name]
		p.Scan = Scan{Function: ScanNone, State: ScanStateNone}
		if d, ok := details[p.Name]; ok {
			p.Scan = d.Scan
			p.DataErrors = d.DataErrors
			p.VdevGroups = d.VdevGroups
			p.StatusText, p.ActionText = d.StatusText, d.ActionText
			// The pool's health comes from "state" in zpool status;
			// zpool list's health property is the fallback.
			if d.Health != HealthUnknown {
				p.Health = d.Health
			}
		}
	}
	if pools == nil {
		pools = []Pool{}
	}
	return pools, rootStatus, nil
}

// rootPools returns the pools holding /, /boot or /usr, and false if the
// detection failed (findmnt error): then no pool is marked and a WARN is
// logged (once until it works again).
func (s *Service) rootPools(ctx context.Context) (map[string]bool, bool) {
	out, err := s.runner.Run(ctx, s.findmntPath, findmntArgs...)
	var ce *CommandError
	if errors.As(err, &ce) && ce.ExitCode == 1 && len(out) == 0 {
		err = nil // findmnt exits 1 when no ZFS dataset is mounted
	}
	var roots map[string]bool
	if err == nil {
		roots, err = parseRootPools(out)
	}

	s.mu.Lock()
	prev := s.lastRootErr
	s.lastRootErr = err != nil
	s.mu.Unlock()
	if err != nil {
		if !prev {
			s.log.Warn("cannot detect the root pool; root_pool_status is unknown", "error", err)
		}
		return map[string]bool{}, false
	}
	return roots, true
}

// noteError logs a failed zpool call once until a call works again.
func (s *Service) noteError(err error) {
	s.mu.Lock()
	prev := s.lastErr
	s.lastErr = err != nil
	s.mu.Unlock()
	switch {
	case err != nil && !prev:
		s.log.Error("reading the ZFS pool state failed", "error", err)
	case err == nil && prev:
		s.log.Info("reading the ZFS pool state works again")
	}
}
