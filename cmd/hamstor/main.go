// SPDX-License-Identifier: AGPL-3.0-only

// Command hamstor starts the hamstor web UI: an HTTPS server with the JSON
// API and the embedded frontend.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hamstor-nas/hamstor/internal/accounts"
	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/auth"
	"github.com/hamstor-nas/hamstor/internal/config"
	"github.com/hamstor-nas/hamstor/internal/drives"
	"github.com/hamstor-nas/hamstor/internal/events"
	"github.com/hamstor-nas/hamstor/internal/logging"
	"github.com/hamstor-nas/hamstor/internal/notify"
	"github.com/hamstor-nas/hamstor/internal/samba"
	"github.com/hamstor-nas/hamstor/internal/secrets"
	"github.com/hamstor-nas/hamstor/internal/server"
	"github.com/hamstor-nas/hamstor/internal/shares"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
	"github.com/hamstor-nas/hamstor/internal/sysinfo"
	"github.com/hamstor-nas/hamstor/internal/tlscert"
	"github.com/hamstor-nas/hamstor/internal/version"
	"github.com/hamstor-nas/hamstor/internal/zfs"
	"github.com/hamstor-nas/hamstor/web"
)

// shutdownTimeout bounds how long running requests may take after
// SIGTERM/SIGINT. Then the server closes the remaining connections and
// hamstor exits anyway: a request may wait for a zpool process stuck in
// the kernel, which nothing can end (docs/ZFS.md).
const shutdownTimeout = 10 * time.Second

// alertsInterval is how often the live view looks for changed alerts; this
// only reads memory.
const alertsInterval = 2 * time.Second

// policiesInterval is the same for the snapshot policies.
const policiesInterval = 2 * time.Second

// systemInterval is how often the dashboard gets new system values; this
// only reads /proc.
const systemInterval = 10 * time.Second

// datasetsInterval is the shortest time between two readings of the datasets;
// with many snapshots, each one takes a while.
const datasetsInterval = 10 * time.Second

func main() {
	configDir := flag.String("config-dir", config.DefaultDir, "configuration directory (config.json, TLS certificate and key)")
	stateDir := flag.String("state-dir", config.DefaultStateDir, "state directory (secret key, settings made in the UI, snapshot policies, accounts)")
	listen := flag.String("listen", "", "address and port for the HTTPS server, e.g. :8443 or 127.0.0.1:8443\n(overrides server.bind_address and server.port in config.json)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("hamstor %s\n", version.Version)
		return
	}
	listenSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "listen" {
			listenSet = true
		}
	})

	// Until config.json is loaded, log at the default level.
	logs := logging.New(os.Stderr, slog.LevelInfo)
	if err := run(*configDir, *stateDir, *listen, listenSet, &logs); err != nil {
		logs.App.Error("hamstor stopped with an error", "error", err)
		os.Exit(1)
	}
}

// run starts the service and blocks until SIGTERM/SIGINT. It replaces *logs
// with loggers at the level from config.json once that is loaded.
func run(configDir, stateDir, listenFlag string, listenSet bool, logs *logging.Loggers) error {
	logs.App.Info("starting hamstor", "version", version.Version, "config_dir", configDir, "state_dir", stateDir)

	if err := config.EnsureDir("config", configDir); err != nil {
		return err
	}
	if err := config.EnsureDir("state", stateDir); err != nil {
		return err
	}
	cfg, res, err := config.Load(configDir)
	if err != nil {
		return err
	}
	// The log level is read once; changing it requires a restart.
	*logs = logging.New(os.Stderr, cfg.Logging.SlogLevel())
	log := logs.App
	auditLog := audit.New(*logs)

	switch {
	case res.Created:
		log.Info("created configuration file with default values", "path", res.Path)
	case res.MigratedFrom != 0:
		log.Info("migrated configuration file", "path", res.Path,
			"from_version", res.MigratedFrom, "to_version", cfg.ConfigVersion, "backup", res.BackupPath)
	default:
		log.Info("loaded configuration file", "path", res.Path)
	}
	log.Debug("log level", "level", cfg.Logging.Level)

	listen, listenSource, err := config.ResolveListen(listenFlag, listenSet, cfg.Server)
	if err != nil {
		return err
	}

	cert, created, err := tlscert.LoadOrCreate(configDir)
	if err != nil {
		return err
	}
	if created {
		log.Info("generated self-signed TLS certificate", "dir", configDir)
	}

	spa, err := web.Dist()
	if err != nil {
		return fmt.Errorf("load embedded frontend: %w", err)
	}

	// Sessions live in memory only: a restart ends all of them.
	authService := auth.NewService(auth.Config{
		AdminGroup:      cfg.Auth.AdminGroup,
		SessionTimeout:  time.Duration(cfg.Auth.SessionTimeoutMinutes) * time.Minute,
		MaxFailedLogins: cfg.Auth.MaxFailedLogins,
		Lockout:         time.Duration(cfg.Auth.LockoutMinutes) * time.Minute,
		Blocked:         accounts.LoginBlocked(log),
	}, auth.NewPAM(), auth.SystemGroups{}, log)
	log.Info("login via PAM", "pam_service", auth.PAMService, "admin_group", cfg.Auth.AdminGroup)
	_ = authService.CheckAvailable() // logs one ERROR if /etc/pam.d/hamstor is missing

	pools := zfs.NewService(zfs.ExecRunner{}, log)
	pools.CheckAvailable() // logs one WARN if zpool or the kernel module is missing
	poolActions := zfs.NewActions(pools, auditLog, log, cfg.ZFS.ImportSearchPaths)

	// Live updates: polled only while a browser has the stream open.
	hub := events.NewHub(log, authService.SessionValid)
	pollInterval := time.Duration(cfg.ZFS.PollIntervalSeconds) * time.Second
	hub.AddSource("pools", pollInterval, func(ctx context.Context) any { return pools.Status(ctx) })

	hub.AddSource("datasets", max(pollInterval, datasetsInterval), func(ctx context.Context) any { return pools.Datasets(ctx) })

	// Drives: S.M.A.R.T. data is cached per drive; the live view polls no
	// faster than the cache.
	smartCache := time.Duration(cfg.Drives.SmartCacheSeconds) * time.Second
	driveSvc := drives.NewService(sysexec.ExecRunner{Timeout: drives.SmartTimeout}, smartCache, func(ctx context.Context) ([]drives.PoolVdev, bool) {
		st := pools.Status(ctx)
		return drives.PoolVdevsFromZFS(st), st.Error == ""
	}, log)
	poolActions.SetDisks(driveSvc.Disks) // devices for new pools and for replacing a disk
	poolActions.SetRefresh(func() { hub.Refresh("pools", "datasets", "drives", "snapshot_policies") })

	// Automatic snapshots: run also while no browser is open.
	policies := zfs.NewPolicies(poolActions, stateDir)
	hub.AddSource("snapshot_policies", policiesInterval, func(context.Context) any { return policies.Live() })

	wiper := drives.NewWiper(driveSvc, drives.WiperOptions{
		Pools: pools.Status, Lock: poolActions.LockDisk, Refresh: func() { hub.Refresh("pools", "drives") },
		Audit: auditLog, Log: log,
	})
	driveSvc.CheckAvailable() // logs one WARN if smartctl is missing
	hub.AddSource("drives", smartCache, func(ctx context.Context) any { return driveSvc.Status(ctx) })

	// Notifications: checks pools and drives also while no browser is open.
	hostname, err := os.Hostname()
	if err != nil {
		log.Warn("cannot read the host name for notification mails", "error", err)
	}
	system := sysinfo.NewService(version.Version, log)
	notifier, err := notify.New(notify.Options{
		StateDir: stateDir, Secrets: secrets.NewStore(stateDir),
		Pools: pools.Status, Drives: driveSvc.StatusMaxAge,
		Policies: policies.Statuses,
		Memory:   system.ECC,
		Hostname: hostname, Audit: auditLog, Log: log,
	})
	if err != nil {
		return err
	}
	hub.AddSource("alerts", alertsInterval, func(context.Context) any { return notifier.Live() })

	var shareSvc *shares.Service
	accountSvc := accounts.NewService(accounts.Options{
		StateDir: stateDir, AdminGroup: cfg.Auth.AdminGroup,
		ZFS:        func() bool { return pools.CheckAvailable() == "" },
		Shares:     func(kind, name string) ([]string, error) { return shareSvc.Using(kind, name) },
		SMBBlocked: func(ctx context.Context) *samba.Blocked { return shareSvc.PasswordsBlocked(ctx) },
		Audit:      auditLog, Log: log,
	})
	shareSvc = shares.NewService(shares.Options{
		Accounts:    func(ctx context.Context) (accounts.List, error) { return accountSvc.List(ctx, "") },
		Filesystems: pools.Filesystems,
		Lock:        accountSvc.TryLock, LockPool: poolActions.LockPool,
		Audit: auditLog, Log: log,
	})
	poolActions.SetShares(shareSvc.Shares)

	hub.AddSource("system", systemInterval, func(ctx context.Context) any { return system.Info(ctx) })

	srv := &http.Server{
		Handler: server.New(server.Options{
			Version: version.Version, SPA: spa, Log: log, Auth: authService,
			Modules: []server.Module{pools, poolActions, policies, driveSvc, wiper, notifier, accountSvc, shareSvc, system},
			Events:  hub,
		}),
		TLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
		},
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// Errors of the HTTP server itself (e.g. TLS handshake failures)
		// go to the application log.
		ErrorLog: server.NewErrorLog(log),
	}

	// Open event streams would otherwise delay the shutdown.
	srv.RegisterOnShutdown(hub.Close)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", listen, err)
	}
	errCh := make(chan error, 1)
	go func() {
		// Certificate and key come from TLSConfig.
		errCh <- srv.ServeTLS(ln, "", "")
	}()
	log.Info("listening for HTTPS", "address", ln.Addr().String(), "source", listenSource)
	auditLog.Record(audit.Entry{User: audit.SystemUser, Action: "service.start", Target: "hamstor"})

	// Not waited for at the end: the state is on disk after every change,
	// and a check or snapshot may hang in a zpool or zfs process (see
	// shutdownTimeout).
	go notifier.Run(ctx)
	go policies.Run(ctx)

	stopErr := waitAndShutdown(ctx, srv, errCh, shutdownTimeout, log)
	auditLog.Record(audit.Entry{User: audit.SystemUser, Action: "service.stop", Target: "hamstor", Err: stopErr})
	if stopErr != nil {
		return stopErr
	}
	log.Info("hamstor stopped")
	return nil
}

// waitAndShutdown blocks until a signal arrives or the server fails, then
// shuts the server down gracefully for at most timeout. Requests still
// running then are cut off (connections closed, handlers abandoned) and
// the function returns without waiting for them.
func waitAndShutdown(ctx context.Context, srv *http.Server, errCh <-chan error, timeout time.Duration, log *slog.Logger) error {
	select {
	case err := <-errCh:
		return fmt.Errorf("HTTPS server: %w", err)
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		if !errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		log.Warn("requests still running after the shutdown timeout; closing them and exiting",
			"timeout", timeout.String())
		_ = srv.Close()
		return nil
	}
	if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("HTTPS server: %w", err)
	}
	return nil
}
