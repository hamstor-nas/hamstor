// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

// Absolute paths of the programs (Debian 13).
const (
	LsblkPath    = "/usr/bin/lsblk"
	SmartctlPath = "/usr/sbin/smartctl"
)

// SmartTimeout bounds one smartctl call; reading a failing drive can take
// long.
const SmartTimeout = 30 * time.Second

// MaxConcurrentSmartctl is how many smartctl processes may run at once.
const MaxConcurrentSmartctl = 2

// Fixed arguments. Device names and types come only from lsblk and
// smartctl --scan (validated), never from a client.
var (
	lsblkArgs = []string{"-J", "-b", "-o", lsblkColumns}
	scanArgs  = []string{"--scan", "-j"}
	// -n standby: never wake a sleeping drive.
	smartArgs = []string{"-a", "-j", "-n", "standby"}
)

// Service reads drives and S.M.A.R.T. data with a cache per drive.
type Service struct {
	runner       sysexec.Runner
	log          *slog.Logger
	lsblkPath    string
	smartctlPath string
	ttl          time.Duration
	now          func() time.Time
	eval         func(string) (string, error)
	byIDList     func() ([]string, error) // names in ByIDDir
	pools        func(context.Context) (vdevs []PoolVdev, known bool)
	boot         bootPart
	slots        chan struct{}

	mu       sync.Mutex
	cache    map[string]*cacheEntry // by drive name
	scan     []scanDev
	scanAt   time.Time
	checked  bool
	lastMiss bool              // smartctl missing at the last check
	lastErr  bool              // lsblk failed at the last call
	states   map[string]string // last S.M.A.R.T. state per drive, for logging
}

type cacheEntry struct {
	at      time.Time
	res     smartResult
	loading chan struct{} // closed when a running refresh ends
}

// NewService returns the service. ttl is how long S.M.A.R.T. data is
// reused (config drives.smart_cache_seconds); pools lists the pool vdevs;
// known is false if they could not be read (may be nil). log is the application log.
func NewService(runner sysexec.Runner, ttl time.Duration, pools func(context.Context) (vdevs []PoolVdev, known bool), log *slog.Logger) *Service {
	return &Service{
		runner:       runner,
		log:          log,
		lsblkPath:    LsblkPath,
		smartctlPath: SmartctlPath,
		ttl:          ttl,
		now:          time.Now,
		eval:         filepath.EvalSymlinks,
		byIDList:     func() ([]string, error) { return readDirNames(ByIDDir) },
		pools:        pools,
		boot:         readBootPart(EFIDir),
		slots:        make(chan struct{}, MaxConcurrentSmartctl),
		cache:        map[string]*cacheEntry{},
		states:       map[string]string{},
	}
}

// CheckAvailable reports whether smartctl is installed. The first call
// logs one WARN if not; later calls log only changes.
func (s *Service) CheckAvailable() bool {
	fi, err := os.Stat(s.smartctlPath)
	missing := err != nil || fi.IsDir() || fi.Mode()&0o111 == 0

	s.mu.Lock()
	first, prev := !s.checked, s.lastMiss
	s.checked, s.lastMiss = true, missing
	s.mu.Unlock()
	switch {
	case missing && (first || !prev):
		s.log.Warn("S.M.A.R.T. is not available: smartctl not found; install smartmontools", "smartctl", s.smartctlPath)
	case !missing && !first && prev:
		s.log.Info("smartctl is available")
	}
	return !missing
}

// Status lists all drives without the S.M.A.R.T. details.
func (s *Service) Status(ctx context.Context) Status {
	st, _ := s.collect(ctx, "", s.ttl)
	return st
}

// StatusMaxAge is Status with S.M.A.R.T. data that is at most maxAge old,
// also when the cache time is longer (used by the notification checks).
func (s *Service) StatusMaxAge(ctx context.Context, maxAge time.Duration) Status {
	st, _ := s.collect(ctx, "", min(maxAge, s.ttl))
	return st
}

// Drive returns one drive with details; ok is false if it does not exist.
// id must already be validated; it is only compared with lsblk names.
func (s *Service) Drive(ctx context.Context, id string) (Status, *Drive) {
	return s.collect(ctx, id, s.ttl)
}

// collect builds the list; with detailID set, that drive gets its details.
// S.M.A.R.T. data older than maxAge is read again.
func (s *Service) collect(ctx context.Context, detailID string, maxAge time.Duration) (Status, *Drive) {
	if !s.CheckAvailable() {
		return Status{Available: false, Reason: ReasonSmartctlMissing, Drives: []Drive{}}, nil
	}
	out, err := s.runner.Run(ctx, s.lsblkPath, lsblkArgs...)
	var disks []disk
	if err == nil {
		disks, err = parseLsblk(out)
	}
	s.noteListError(err)
	if err != nil {
		return Status{Available: true, Error: ErrorListFailed, Drives: []Drive{}}, nil
	}

	s.prune(disks)
	scan := s.scanDevices(ctx)
	results := s.smartResults(ctx, disks, scan, maxAge)

	var vdevs []PoolVdev
	known := false
	if s.pools != nil {
		vdevs, known = s.pools(ctx)
	}
	uses := mapPools(disks, vdevs, s.eval)

	t, err := s.newTree(out, disks)
	if err != nil {
		s.log.Debug("reading the use of the drives failed", "error", err)
		t = nil
	}

	st := Status{Available: true, Drives: make([]Drive, 0, len(disks))}
	var found *Drive
	for i, dk := range disks {
		d := buildDrive(dk, results[i], uses[dk.Name], false)
		d.Wipe = s.wipeInfo(t, dk, uses[dk.Name], known)
		st.Drives = append(st.Drives, d)
		if dk.Name == detailID {
			full := buildDrive(dk, results[i], uses[dk.Name], true)
			full.Wipe = d.Wipe
			found = &full
		}
	}
	return st, found
}

// scanDevices returns smartctl --scan, cached like the S.M.A.R.T. data.
// A failing scan is not fatal: drives are then queried by their path.
func (s *Service) scanDevices(ctx context.Context) []scanDev {
	s.mu.Lock()
	if s.scan != nil && s.now().Sub(s.scanAt) < s.ttl {
		defer s.mu.Unlock()
		return s.scan
	}
	s.mu.Unlock()
	out, err := s.runner.Run(ctx, s.smartctlPath, scanArgs...)
	devs, perr := parseScan(out)
	if perr != nil {
		if err == nil {
			err = perr
		}
		s.log.Debug("smartctl --scan failed; querying drives by path", "error", err)
		devs = []scanDev{}
	}
	s.mu.Lock()
	s.scan, s.scanAt = devs, s.now()
	s.mu.Unlock()
	return devs
}

// smartResults returns a result per disk, refreshing stale ones. At most
// MaxConcurrentSmartctl processes run at once, and concurrent callers
// share a running refresh of the same drive.
func (s *Service) smartResults(ctx context.Context, disks []disk, scan []scanDev, maxAge time.Duration) []smartResult {
	results := make([]smartResult, len(disks))
	var wg sync.WaitGroup
	for i, dk := range disks {
		wg.Add(1)
		go func(i int, dk disk) {
			defer wg.Done()
			results[i] = s.smartFor(ctx, dk, scan, maxAge)
		}(i, dk)
	}
	wg.Wait()
	return results
}

func (s *Service) smartFor(ctx context.Context, dk disk, scan []scanDev, maxAge time.Duration) smartResult {
	for {
		s.mu.Lock()
		e := s.cache[dk.Name]
		switch {
		case e != nil && e.loading == nil && s.now().Sub(e.at) < maxAge:
			res := e.res
			s.mu.Unlock()
			return res
		case e != nil && e.loading != nil:
			ch := e.loading
			s.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return smartResult{State: SmartStatePending, ExitStatus: -1}
			}
		}
		if e == nil {
			e = &cacheEntry{}
			s.cache[dk.Name] = e
		}
		e.loading = make(chan struct{})
		s.mu.Unlock()

		res := s.query(ctx, dk, scan)
		res.CheckedAt = s.now().UTC()

		s.mu.Lock()
		close(e.loading)
		e.loading = nil
		if res.State != SmartStatePending {
			e.at, e.res = s.now(), res
		}
		s.mu.Unlock()
		s.noteState(dk.Name, res)
		return res
	}
}

// query runs smartctl for one drive (in one of the slots).
func (s *Service) query(ctx context.Context, dk disk, scan []scanDev) smartResult {
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return smartResult{State: SmartStatePending, ExitStatus: -1}
	}
	defer func() { <-s.slots }()

	target, dtype := dk.Path, ""
	if d, ok := scanFor(scan, dk); ok {
		target = d.Name
		if helpfulType.MatchString(d.Type) {
			dtype = d.Type
		}
	}
	res := s.runSmartctl(ctx, dk, dtype, target)
	if dtype != "" && typeMayBeWrong(res) {
		// Ask once more and let smartctl detect the type. If that fails
		// (e.g. unknown USB bridge), the first answer stands. "Unsupported"
		// does not replace a read error: that would hide the warning.
		again := s.runSmartctl(ctx, dk, "", target)
		if again.State != SmartStateError && !(res.State == SmartStateError && again.State == SmartStateUnsupported) {
			res = again
		}
	}
	return res
}

// typeMayBeWrong reports whether an answer to a query with -d can come from
// a wrong device type. A sleeping drive is never asked again, nor is one for
// which smartctl gave no answer at all (e.g. a timeout).
func typeMayBeWrong(res smartResult) bool {
	switch res.State {
	case SmartStateUnsupported, SmartStateNoData:
		return true
	case SmartStateError:
		return res.data != nil
	}
	return false
}

// runSmartctl runs smartctl once; with an empty dtype smartctl detects the
// device type itself.
func (s *Service) runSmartctl(ctx context.Context, dk disk, dtype, target string) smartResult {
	args := append([]string(nil), smartArgs...)
	if dtype != "" {
		args = append(args, "-d", dtype)
	}
	args = append(args, target)
	ctx, cancel := context.WithTimeout(ctx, SmartTimeout)
	defer cancel()
	out, err := s.runner.Run(ctx, s.smartctlPath, args...)
	res := parseSmart(out)
	var ce *sysexec.CommandError
	if res.State == SmartStateError && err != nil && !errors.As(err, &ce) {
		s.log.Debug("smartctl failed", "device", dk.Name, "error", err)
	}
	return res
}

// noteState logs a WARN when a drive's S.M.A.R.T. becomes unavailable
// (unsupported, no data or error) and an INFO when it works again. Only the device
// name is logged, never the serial number.
func (s *Service) noteState(name string, res smartResult) {
	if res.State == SmartStatePending {
		return
	}
	s.mu.Lock()
	prev, seen := s.states[name]
	s.states[name] = res.State
	s.mu.Unlock()
	if seen && prev == res.State {
		return
	}
	switch res.State {
	case SmartStateUnsupported:
		s.log.Warn("drive has no S.M.A.R.T. support", "device", name)
	case SmartStateNoData:
		s.log.Warn("no S.M.A.R.T. data readable from drive, its health is not monitored", "device", name, "exit_status", res.ExitStatus)
	case SmartStateError:
		s.log.Warn("cannot read S.M.A.R.T. data of drive", "device", name, "exit_status", res.ExitStatus)
	case SmartStateOK, SmartStateStandby:
		if seen && (prev == SmartStateUnsupported || prev == SmartStateNoData || prev == SmartStateError) {
			s.log.Info("S.M.A.R.T. data of drive readable again", "device", name)
		}
	}
}

// noteListError logs a failed lsblk call once until it works again.
func (s *Service) noteListError(err error) {
	s.mu.Lock()
	prev := s.lastErr
	s.lastErr = err != nil
	s.mu.Unlock()
	switch {
	case err != nil && !prev:
		s.log.Error("reading the drive list failed", "error", err)
	case err == nil && prev:
		s.log.Info("reading the drive list works again")
	}
}

// prune forgets cached data of drives that are gone.
func (s *Service) prune(disks []disk) {
	keep := make(map[string]bool, len(disks))
	for _, dk := range disks {
		keep[dk.Name] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, e := range s.cache {
		if !keep[name] && e.loading == nil {
			delete(s.cache, name)
			delete(s.states, name)
		}
	}
}
