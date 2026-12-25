// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/drives"
	"github.com/hamstor-nas/hamstor/internal/secrets"
	"github.com/hamstor-nas/hamstor/internal/sysinfo"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// Files in the state directory.
const (
	// EventDir (mode 0700) holds the files below.
	EventDir  = "notifications"
	stateFile = "state.json"
	eventFile = "events.json"

	stateVersion = 1
	// maxEvents is the length of the event log.
	maxEvents = 200
	// mailTick is how often the mail loop looks for due work.
	mailTick = 5 * time.Second
)

// Options are the dependencies of the service.
type Options struct {
	// StateDir is the state directory; it must exist.
	StateDir string
	Secrets  *secrets.Store
	// Pools and Drives read the current state. maxAge limits the age of
	// S.M.A.R.T. data.
	Pools  func(context.Context) zfs.Status
	Drives func(ctx context.Context, maxAge time.Duration) drives.Status
	// Policies returns the snapshot policies with their state.
	Policies func() []zfs.PolicyStatus
	// Memory reads the memory error counters of EDAC; nil: not watched.
	Memory func() sysinfo.ECC
	// Hostname names this system in the mails.
	Hostname string
	Audit    *audit.Logger
	Log      *slog.Logger
}

// Service watches pools, drives, snapshot policies and memory errors and
// sends mails.
type Service struct {
	o      Options
	log    *slog.Logger
	now    func() time.Time
	sender sender
	helo   string

	settingsPath, statePath, eventPath string

	// saveMu serializes changes of the settings.
	saveMu sync.Mutex

	mu         sync.Mutex
	settings   storedSettings
	state      state
	events     eventLog
	lastTest   time.Time
	saveFailed bool
	// driveWake ends the wait of the drive loop after a settings change.
	driveWake chan struct{}
	// devices are the drives behind the devices of the pools (rememberDevices).
	devices map[string]poolDevice
}

// eventLog is the content of events.json, oldest entry first.
type eventLog struct {
	Version int     `json:"version"`
	NextID  uint64  `json:"next_id"`
	Events  []Event `json:"events"`
}

// New loads the stored settings, alerts and events. A damaged file is
// logged, renamed to <name>.invalid and replaced by the defaults; it does
// not stop hamstor.
func New(o Options) (*Service, error) {
	dir := filepath.Join(o.StateDir, EventDir)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, fmt.Errorf("create notification state directory: %w", err)
	}
	if err := os.Chmod(dir, dirMode); err != nil {
		return nil, fmt.Errorf("set mode of notification state directory: %w", err)
	}
	if o.Hostname == "" || !hostPattern.MatchString(o.Hostname) {
		o.Hostname = "localhost"
	}
	s := &Service{
		o: o, log: o.Log, now: time.Now, helo: o.Hostname,
		sender:       sender{connectTimeout: connectTimeout, sendTimeout: sendTimeout},
		settingsPath: filepath.Join(o.StateDir, SettingsFile),
		statePath:    filepath.Join(dir, stateFile),
		eventPath:    filepath.Join(dir, eventFile),
		state:        newState(),
		events:       eventLog{Version: stateVersion, NextID: 1},
		driveWake:    make(chan struct{}, 1),
		devices:      map[string]poolDevice{},
	}
	var err error
	if s.settings, err = loadSettings(s.settingsPath); err != nil {
		s.log.Error("notification settings are not usable; e-mail is off until they are saved again",
			"path", s.settingsPath, "error", err)
		setAside(s.settingsPath)
	}
	st := newState()
	if s.load(s.statePath, &st, &st.Version) {
		s.state = st
	}
	s.state.afterLoad(s.now())
	ev := s.events
	if s.load(s.eventPath, &ev, &ev.Version) {
		s.events = ev
		// Never reuse an ID, whatever the file says.
		for _, e := range ev.Events {
			s.events.NextID = max(s.events.NextID, e.ID+1)
		}
	}
	return s, nil
}

// load reads a state file into v; false if there is none or it is damaged.
func (s *Service) load(path string, v any, version *int) bool {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err == nil {
		err = json.NewDecoder(bytes.NewReader(data)).Decode(v)
	}
	if err == nil && *version != stateVersion {
		err = fmt.Errorf("version %d is not supported", *version)
	}
	if err != nil {
		s.log.Error("notification state file is not usable; starting without it", "path", path, "error", err)
		setAside(path)
		return false
	}
	return true
}

// Run checks and sends until ctx ends.
func (s *Service) Run(ctx context.Context) {
	var wg sync.WaitGroup
	loops := []func(context.Context){s.poolLoop, s.driveLoop, s.policyLoop, s.mailLoop}
	if s.o.Memory != nil {
		loops = append(loops, s.memoryLoop)
	}
	for _, loop := range loops {
		wg.Add(1)
		go func() {
			defer wg.Done()
			loop(ctx)
		}()
	}
	wg.Wait()
}

func (s *Service) poolLoop(ctx context.Context) {
	for ctx.Err() == nil {
		wait := s.checkPools(ctx)
		sleep(ctx, wait, nil)
	}
}

func (s *Service) driveLoop(ctx context.Context) {
	for ctx.Err() == nil {
		wait := s.checkDrives(ctx)
		sleep(ctx, wait, s.driveWake)
	}
}

func (s *Service) policyLoop(ctx context.Context) {
	for ctx.Err() == nil {
		sleep(ctx, s.checkPolicies(), nil)
	}
}

func (s *Service) memoryLoop(ctx context.Context) {
	for ctx.Err() == nil {
		sleep(ctx, s.checkMemory(), nil)
	}
}

func (s *Service) mailLoop(ctx context.Context) {
	for ctx.Err() == nil {
		s.sendDue(ctx)
		sleep(ctx, mailTick, nil)
	}
}

func sleep(ctx context.Context, d time.Duration, wake <-chan struct{}) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	case <-wake:
	}
}

var (
	poolTypes  = []string{TypePoolState, TypePoolErrors}
	driveTypes = []string{TypeDriveHealth, TypeDriveTemp, TypeDriveUnreadable}

	policyTypes = []string{TypeSnapshotMissing, TypeSnapshotRetention, TypeSnapshotOrphaned}
	memoryTypes = []string{TypeMemoryErrors}
)

// checkPools checks the pools once and returns the time until the next
// check. While the state cannot be read, alerts stay as they are.
func (s *Service) checkPools(ctx context.Context) time.Duration {
	st := s.o.Pools(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	list, ok := observePools(st, s.devices)
	now := s.now()
	if ok && ctx.Err() == nil {
		s.applyLocked(poolTypes, list, now, false)
	}
	return s.state.nextCheck(poolTypes, now, PoolInterval)
}

// checkDrives checks the drives once, see checkPools.
func (s *Service) checkDrives(ctx context.Context) time.Duration {
	st := s.o.Drives(ctx, driveMaxAge)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if ctx.Err() == nil {
		if list, changed, ok := observeDrives(st, s.state.Readable); ok {
			rememberDevices(st.Drives, s.devices)
			s.state.limitReadable(list)
			s.applyLocked(driveTypes, list, now, changed)
		}
	}
	return s.state.nextCheck(driveTypes, now, s.settings.driveInterval())
}

// checkPolicies checks the snapshot policies once, see checkPools.
func (s *Service) checkPolicies() time.Duration {
	list := observePolicies(s.o.Policies())
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.applyLocked(policyTypes, list, now, false)
	return s.state.nextCheck(policyTypes, now, PolicyInterval)
}

// checkMemory checks the memory error counters once, see checkPools. While
// the list of memory controllers cannot be read, alerts stay as they are.
func (s *Service) checkMemory() time.Duration {
	list, ok := observeMemory(s.o.Memory())
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if ok {
		s.applyLocked(memoryTypes, list, now, false)
	}
	return s.state.nextCheck(memoryTypes, now, MemoryInterval)
}

func (s *Service) applyLocked(types []string, list []observation, now time.Time, changed bool) {
	before := len(s.state.Conditions)
	events := s.state.apply(types, list, s.settings.Settings, now)
	queued := s.state.queueDue(s.settings.Settings, now)
	for _, e := range events {
		s.logAlert(e)
	}
	s.addEventsLocked(events...)
	// Updated counters alone are not written; they are read again anyway.
	if changed || queued || len(events) > 0 || len(s.state.Conditions) != before {
		s.saveStateLocked()
	}
}

// logAlert logs the kernel device name, pool or dataset name and the finding codes
// only, never a serial number.
func (s *Service) logAlert(e Event) {
	codes := make([]string, 0, len(e.Alert.Reasons))
	for _, r := range e.Alert.Reasons {
		codes = append(codes, r.Code)
	}
	level := slog.LevelWarn
	if e.Type == KindCleared || e.Type == KindGone {
		level = slog.LevelInfo
	}
	s.log.Log(context.Background(), level, "alert "+e.Type, "type", e.Alert.Type, "object", e.Alert.Object,
		"severity", e.Alert.Severity, "reasons", codes)
}

func (s *Service) addEventsLocked(events ...Event) {
	if len(events) == 0 {
		return
	}
	for _, e := range events {
		e.ID = s.events.NextID
		s.events.NextID++
		s.events.Events = append(s.events.Events, e)
	}
	if n := len(s.events.Events) - maxEvents; n > 0 {
		s.events.Events = append([]Event(nil), s.events.Events[n:]...)
	}
	s.noteSave(writeJSON(s.eventPath, s.events))
}

func (s *Service) saveStateLocked() { s.noteSave(writeJSON(s.statePath, s.state)) }

// noteSave logs a failed write once until writing works again.
func (s *Service) noteSave(err error) {
	if err != nil && !s.saveFailed {
		s.log.Error("cannot write the notification state", "error", err)
	}
	s.saveFailed = err != nil
}

// sendDue queues reminders, forms batches and sends what is due, one mail
// after the other. The lock is not held while sending.
func (s *Service) sendDue(ctx context.Context) {
	s.mu.Lock()
	now := s.now()
	queued := s.state.queueDue(s.settings.Settings, now)
	events, changed := s.state.batch(now)
	s.addEventsLocked(events...)
	if len(events) > 0 {
		s.log.Warn("mail limit reached; further notifications are suppressed", "mails_per_hour", MaxMailsPerHour)
	}
	if queued || changed {
		s.saveStateLocked()
	}
	s.mu.Unlock()

	for ctx.Err() == nil {
		s.mu.Lock()
		i := s.state.dueMail(s.now())
		if i < 0 {
			s.mu.Unlock()
			return
		}
		m, set := s.state.Outbox[i], s.settings
		s.mu.Unlock()

		tr := translator(locales[set.Language])
		rejected, err := s.send(ctx, set, m.ID, tr.subject(m, s.o.Hostname), tr.body(m, s.o.Hostname))
		if ctx.Err() != nil && err != nil {
			return // shutdown: try again after the restart
		}
		s.finish(m, rejected, err)
	}
}

func (s *Service) finish(m outMail, rejected int, err *SendError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.log.Warn("sending a notification mail failed", "attempt", m.Attempts+1, "attempts", len(retryDelays)+1, "error", err)
	} else {
		s.log.Info("notification mail sent", "notifications", len(m.Items), "rejected_recipients", rejected)
	}
	if ev := s.state.attempted(m.ID, rejected, err, s.now()); ev != nil {
		s.addEventsLocked(*ev)
	}
	s.saveStateLocked()
}

// send decrypts the password and delivers one mail.
func (s *Service) send(ctx context.Context, set storedSettings, id, subject, body string) (int, *SendError) {
	var password secrets.Secret
	if set.PasswordEncrypted != "" {
		var err error
		if password, err = s.o.Secrets.Decrypt(set.PasswordEncrypted); err != nil {
			return 0, &SendError{Code: SendSecretUnavailable, Message: err.Error()}
		}
	}
	rejected, err := s.sender.send(ctx, set.Settings, password, s.helo, message(set.Settings, id, subject, body, s.now()))
	var se *SendError
	if errors.As(err, &se) {
		return 0, se
	}
	return rejected, nil
}

// Live is the payload of the "alerts" server-sent event. LastEvent changes
// with every new entry of the event log.
type Live struct {
	Alerts    []Alert `json:"alerts"`
	LastEvent uint64  `json:"last_event"`
}

// Live returns the active alerts and the ID of the newest event.
func (s *Service) Live() Live {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Live{Alerts: s.state.alerts(), LastEvent: s.events.NextID - 1}
}
