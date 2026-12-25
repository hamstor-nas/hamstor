// SPDX-License-Identifier: AGPL-3.0-only

// Package sysinfo reads basic facts about the system (host name, uptime,
// load, memory) from /proc, and the memory error counters of EDAC from
// /sys, for the dashboard. It is read-only and runs no commands.
package sysinfo

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/hamstor-nas/hamstor/internal/httpjson"
)

// Info is the answer of GET /api/system and the payload of the "system"
// server-sent event. A value that could not be read is null (empty for the
// host name).
type Info struct {
	Hostname string `json:"hostname"`
	// Version is the version of hamstor.
	Version       string  `json:"version"`
	UptimeSeconds *uint64 `json:"uptime_seconds"`
	// Load is the load average over 1, 5 and 15 minutes; CPUs puts it into
	// relation.
	Load *[3]float64 `json:"load"`
	CPUs int         `json:"cpus"`
	// Memory in bytes.
	Memory *Memory `json:"memory"`
	// ECC are the memory error counters of EDAC.
	ECC ECC `json:"ecc"`
}

// Memory is the main memory. Used is everything that is not available for
// programs; the ZFS cache (ARC) counts as used, as Linux reports it.
type Memory struct {
	Total uint64 `json:"total"`
	Used  uint64 `json:"used"`
}

// Service reads the system facts. Nothing is cached.
type Service struct {
	version string
	log     *slog.Logger
	proc    string // "/proc", or a directory with fixtures in tests
	edac    string // EDACRoot, or a directory with fixtures in tests

	mu     sync.Mutex
	failed bool // the last read had an error, to log it once
}

// NewService returns the service. version is the version of hamstor.
func NewService(version string, log *slog.Logger) *Service {
	return &Service{version: version, log: log, proc: "/proc", edac: EDACRoot}
}

// Routes registers GET /api/system (behind the session middleware).
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/system", func(w http.ResponseWriter, r *http.Request) {
		httpjson.Write(w, http.StatusOK, s.Info(r.Context()))
	})
}

// Info reads the current values. Each one fails on its own.
func (s *Service) Info(context.Context) Info {
	in := Info{Version: s.version, CPUs: runtime.NumCPU()}
	var errs []error
	read := func(name string, parse func([]byte) error) {
		data, err := os.ReadFile(filepath.Join(s.proc, name))
		if err == nil {
			err = parse(data)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	read("sys/kernel/hostname", func(b []byte) error {
		in.Hostname = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, strings.ToValidUTF8(string(b), ""))
		return nil
	})
	read("uptime", func(b []byte) (err error) { in.UptimeSeconds, err = parseUptime(b); return })
	read("loadavg", func(b []byte) (err error) { in.Load, err = parseLoad(b); return })
	read("meminfo", func(b []byte) (err error) { in.Memory, err = parseMemory(b); return })
	var err error
	in.ECC, err = ReadECC(s.edac)
	errs = append(errs, err)
	s.noteError(errors.Join(errs...))
	return in
}

// ECC reads the memory error counters, for the notifications. It logs
// nothing: Info does that for the dashboard.
func (s *Service) ECC() ECC {
	ecc, _ := ReadECC(s.edac)
	return ecc
}

// noteError logs a problem once until reading works again.
func (s *Service) noteError(err error) {
	s.mu.Lock()
	prev := s.failed
	s.failed = err != nil
	s.mu.Unlock()
	if err != nil && !prev {
		s.log.Warn("cannot read all system values", "error", strings.ReplaceAll(err.Error(), "\n", "; "))
	}
}

func parseNumber(s string) (float64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, errors.New("unexpected content")
	}
	return v, nil
}

func parseUptime(b []byte) (*uint64, error) {
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return nil, errors.New("unexpected content")
	}
	v, err := parseNumber(f[0])
	if err != nil {
		return nil, err
	}
	secs := uint64(v)
	return &secs, nil
}

func parseLoad(b []byte) (*[3]float64, error) {
	f := strings.Fields(string(b))
	if len(f) < 3 {
		return nil, errors.New("unexpected content")
	}
	var load [3]float64
	for i := range load {
		v, err := parseNumber(f[i])
		if err != nil {
			return nil, err
		}
		load[i] = v
	}
	return &load, nil
}

func parseMemory(b []byte) (*Memory, error) {
	values := map[string]uint64{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text()) // "MemTotal:  8123456 kB"
		if len(f) == 3 && f[2] == "kB" {
			if v, err := strconv.ParseUint(f[1], 10, 54); err == nil {
				values[f[0]] = v * 1024
			}
		}
	}
	total, ok1 := values["MemTotal:"]
	avail, ok2 := values["MemAvailable:"]
	if !ok1 || !ok2 || total == 0 || avail > total {
		return nil, errors.New("unexpected content")
	}
	return &Memory{Total: total, Used: total - avail}, nil
}
