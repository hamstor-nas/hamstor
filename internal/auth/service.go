// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"regexp"
	"sync/atomic"
	"time"

	"github.com/hamstor-nas/hamstor/internal/secrets"
)

// DefaultMinFailureDuration is the minimum time a failed login takes. It
// hides whether the password, the user or the group check failed: pam_unix
// already delays failures by about two seconds, but a failed group check
// would otherwise answer immediately.
const DefaultMinFailureDuration = 2 * time.Second

// MaxConcurrentPAM is the maximum number of PAM calls running at the same
// time. PAM modules may be slow (pam_unix delays failures by about two
// seconds) and each call blocks an OS thread; the per-IP limiter does not
// bound calls from many different sources.
const MaxConcurrentPAM = 4

// DefaultPAMWait is how long a login waits for a free PAM slot before it
// is answered with ErrBusy.
const DefaultPAMWait = 3 * time.Second

// GroupRecheckInterval is how long a successful group check of a session
// is trusted. After that, the next request checks the membership again.
const GroupRecheckInterval = 60 * time.Second

// ErrBusy means all PAM slots stayed occupied for the whole wait time.
var ErrBusy = errors.New("too many logins in progress")

// usernamePattern rejects names that cannot be system users before they
// reach PAM (control characters, ':', '/', overlong input).
var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,31}$`)

// Config holds the login settings (from config.json, section auth).
type Config struct {
	AdminGroup      string
	SessionTimeout  time.Duration
	MaxFailedLogins int
	Lockout         time.Duration
	// Blocked reports accounts that must not sign in although they are in
	// the group (accounts.LoginBlocked); may be nil.
	Blocked func(username string) bool
}

// LockedError is returned while a source IP is blocked.
type LockedError struct {
	RetryAfter time.Duration
}

func (e *LockedError) Error() string {
	return fmt.Sprintf("too many failed logins, retry after %s", e.RetryAfter)
}

// Service performs logins and holds the sessions.
type Service struct {
	cfg      Config
	authn    Authenticator
	groups   GroupResolver
	sessions *Sessions
	limiter  *Limiter
	log      *slog.Logger

	now func() time.Time

	// minFailure is the minimum duration of a failed login (wall clock).
	minFailure time.Duration
	// pamSlots limits concurrent PAM calls to MaxConcurrentPAM.
	pamSlots chan struct{}
	// pamWait is how long to wait for a free PAM slot.
	pamWait time.Duration
	// unavailable records that the authenticator was last found not set
	// up, so that the ERROR is logged once and not on every attempt.
	unavailable atomic.Bool
}

// NewService returns the login service. log is the application log.
func NewService(cfg Config, authn Authenticator, groups GroupResolver, log *slog.Logger) *Service {
	return newService(cfg, authn, groups, log, time.Now)
}

func newService(cfg Config, authn Authenticator, groups GroupResolver, log *slog.Logger, now func() time.Time) *Service {
	return &Service{
		cfg:        cfg,
		authn:      authn,
		groups:     groups,
		sessions:   NewSessions(cfg.SessionTimeout, now),
		limiter:    NewLimiter(cfg.MaxFailedLogins, cfg.Lockout, now),
		log:        log,
		now:        now,
		minFailure: DefaultMinFailureDuration,
		pamSlots:   make(chan struct{}, MaxConcurrentPAM),
		pamWait:    DefaultPAMWait,
	}
}

// Sessions returns the session store.
func (s *Service) Sessions() *Sessions { return s.sessions }

// CheckAvailable checks whether logins are possible (for PAM: whether
// /etc/pam.d/hamstor exists) and logs one ERROR if they are not. Called
// at startup; Login runs the same check on every attempt.
func (s *Service) CheckAvailable() error {
	err := s.authn.Available()
	if err != nil {
		if !s.unavailable.Swap(true) {
			s.log.Error("logins are disabled until PAM is set up", "error", err)
		}
		return ErrUnavailable
	}
	if s.unavailable.Swap(false) {
		s.log.Info("PAM is set up, logins are enabled again")
	}
	return nil
}

// Login checks the credentials of a login attempt from ip and starts a
// session. It returns ErrUnavailable while PAM is not set up,
// *LockedError while the source is blocked, ErrBusy if no PAM slot became
// free in time, and ErrDenied for every other failure, so that callers
// cannot leak the reason.
func (s *Service) Login(ctx context.Context, ip, username string, password secrets.Secret) (string, Session, error) {
	// Fail closed. Not a failed login: the password is never checked.
	if err := s.CheckAvailable(); err != nil {
		return "", Session{}, err
	}
	key := limiterKey(ip)
	ok, retryAfter := s.limiter.Begin(key)
	if !ok {
		return "", Session{}, &LockedError{RetryAfter: retryAfter}
	}
	start := time.Now()

	if err := s.check(ctx, username, password); err != nil {
		if errors.Is(err, ErrBusy) {
			// Not a failed login: the password was never checked.
			s.limiter.Cancel(key)
			return "", Session{}, ErrBusy
		}
		if s.limiter.Fail(key) {
			s.log.Warn("blocking logins from source after too many failed attempts",
				"source_ip", ip, "blocked", key, "failed_attempts", s.cfg.MaxFailedLogins,
				"lockout_minutes", int(s.cfg.Lockout/time.Minute))
		}
		s.padFailure(ctx, start)
		return "", Session{}, ErrDenied
	}
	s.limiter.Succeed(key)

	token, sess, err := s.sessions.Create(username)
	if err != nil {
		return "", Session{}, fmt.Errorf("create session: %w", err)
	}
	return token, sess, nil
}

// check runs the password check and the group check. Only problems of the
// system (PAM configuration, missing group, NSS errors) are logged; normal
// failed attempts are not (logging logins is a future extension).
func (s *Service) check(ctx context.Context, username string, password secrets.Secret) error {
	if !usernamePattern.MatchString(username) || password.IsZero() {
		return ErrDenied
	}
	if err := s.authenticate(ctx, username, password); err != nil {
		if errors.Is(err, ErrBusy) {
			return err
		}
		if !errors.Is(err, ErrDenied) {
			s.log.Error("password check failed", "error", err)
		}
		return ErrDenied
	}
	if !s.adminMember(username) {
		return ErrDenied
	}
	return nil
}

// authenticate runs the PAM check in one of MaxConcurrentPAM slots,
// waiting up to pamWait for a free one.
func (s *Service) authenticate(ctx context.Context, username string, password secrets.Secret) error {
	t := time.NewTimer(s.pamWait)
	defer t.Stop()
	select {
	case s.pamSlots <- struct{}{}:
	case <-t.C:
		return ErrBusy
	case <-ctx.Done():
		return ErrBusy
	}
	defer func() { <-s.pamSlots }()
	return s.authn.Authenticate(ctx, username, password)
}

// adminMember reports whether username is a member of the admin group and not
// blocked.
// A missing group and lookup errors count as "not a member"; they are
// logged because they are problems of the system, not of the user. An
// account that no longer exists is not logged.
func (s *Service) adminMember(username string) bool {
	member, err := isMember(s.groups, username, s.cfg.AdminGroup)
	switch {
	case errors.Is(err, ErrGroupNotFound):
		s.log.Warn("admin group does not exist, access denied; create it or change auth.admin_group",
			"group", s.cfg.AdminGroup)
		return false
	case errors.Is(err, ErrUserNotFound):
		return false
	case err != nil:
		s.log.Error("group check failed", "group", s.cfg.AdminGroup, "error", err)
		return false
	}
	return member && (s.cfg.Blocked == nil || !s.cfg.Blocked(username))
}

// limiterKey is the unit for counting failed logins: the address itself
// for IPv4 (including IPv4-mapped IPv6), the /64 network for IPv6, since
// one IPv6 client usually controls a whole /64.
func limiterKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String()
	}
	return netip.PrefixFrom(addr.WithZone(""), 64).Masked().String()
}

// padFailure waits until at least minFailure has passed since start.
func (s *Service) padFailure(ctx context.Context, start time.Time) {
	wait := s.minFailure - time.Since(start)
	if wait <= 0 {
		return
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}
