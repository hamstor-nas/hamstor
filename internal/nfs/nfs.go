// SPDX-License-Identifier: AGPL-3.0-only

// Package nfs runs the programs of the NFS server for the shares module and
// reads what the kernel reports about it: the merged configuration, the
// exports, the versions and the connected clients. It has no API of its own.
// Seen with nfs-utils 2.8 and kernel 6.12 (Debian 13); see docs/NFS.md.
package nfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

// Programs and units.
const (
	ExportfsPath  = "/usr/sbin/exportfs"
	NfsconfPath   = "/usr/sbin/nfsconf"
	MountdPath    = "/usr/sbin/rpc.mountd"
	SystemctlPath = "/usr/bin/systemctl"
	Unit          = "nfs-server.service"
)

// Installed reports whether the NFS server and its tools are there.
func Installed() bool {
	for _, p := range []string{ExportfsPath, NfsconfPath, MountdPath} {
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// Unit states.
type Service struct {
	Running bool `json:"running"`
	// Enabled: started at boot.
	Enabled bool `json:"enabled"`
}

// Helpers are services that NFSv4 does not need, but that Debian starts with
// the server; they open ports of their own.
var Helpers = []string{"rpcbind.socket", "rpcbind.service", "rpc-statd.service"}

// ServiceState asks systemd about the server, and about the helpers that run.
func ServiceState(ctx context.Context, r sysexec.Runner) (Service, []string, error) {
	units := append([]string{Unit}, Helpers...)
	out, err := r.Run(ctx, SystemctlPath, append([]string{"show", "--property=Id,ActiveState,UnitFileState"}, units...)...)
	if err != nil {
		return Service{}, nil, err
	}
	var s Service
	var helpers []string
	// One block per unit, separated by a blank line.
	for block := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n\n") {
		var id string
		active, enabled := false, false
		for line := range strings.Lines(block) {
			k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
			switch k {
			case "Id":
				id = v
			case "ActiveState":
				active = v == "active" || v == "reloading"
			case "UnitFileState":
				enabled = v == "enabled"
			}
		}
		switch {
		case id == Unit:
			s = Service{Running: active, Enabled: enabled}
		case active && slices.Contains(Helpers, id):
			helpers = append(helpers, id)
		}
	}
	return s, helpers, nil
}

// Conf is the merged configuration: section, then key, then value.
type Conf map[string]map[string]string

// Get returns a value, or "".
func (c Conf) Get(section, key string) string { return c[section][key] }

// ReadConf merges a configuration file with its directory "<file>.d" as
// nfs-utils does.
func ReadConf(ctx context.Context, r sysexec.Runner, file string) (Conf, error) {
	out, err := r.Run(ctx, NfsconfPath, "--file", file, "--dump")
	if err != nil {
		return nil, err
	}
	return parseDump(string(out)), nil
}

func parseDump(text string) Conf {
	c := Conf{}
	section := ""
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || line[0] == '#' || line[0] == ';':
		case line[0] == '[':
			// [section] or [section "tag"]
			section = strings.ToLower(strings.TrimSuffix(line[1:], "]"))
			if c[section] == nil {
				c[section] = map[string]string{}
			}
		default:
			k, v, ok := strings.Cut(line, "=")
			if ok && c[section] != nil {
				c[section][strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
			}
		}
	}
	return c
}

// Bool reads a value of nfs.conf: ok is false if it is not a yes or no.
func Bool(v string) (value, ok bool) {
	switch strings.ToLower(v) {
	case "y", "yes", "t", "true", "on", "1":
		return true, true
	case "n", "no", "f", "false", "off", "0":
		return false, true
	}
	return false, false
}

// Versions are what the running server offers, from /proc/fs/nfsd.
type Versions struct {
	// Old: NFSv2 or NFSv3, or UDP.
	Old bool
	// V4: at least one minor version of NFSv4.
	V4 bool
}

// ReadVersions returns what nfsd offers; an error if it does not run.
func ReadVersions(procDir string) (Versions, error) {
	data, err := os.ReadFile(filepath.Join(procDir, "versions"))
	if err != nil {
		return Versions{}, err
	}
	var v Versions
	for f := range strings.FieldsSeq(string(data)) {
		switch {
		case f == "+2" || f == "+3":
			v.Old = true
		case strings.HasPrefix(f, "+4"):
			v.V4 = true
		}
	}
	ports, err := os.ReadFile(filepath.Join(procDir, "portlist"))
	if err != nil {
		return Versions{}, err
	}
	if len(strings.TrimSpace(string(ports))) == 0 {
		return Versions{}, errors.New("nfsd does not listen")
	}
	for line := range strings.Lines(string(ports)) {
		if !strings.HasPrefix(line, "tcp ") {
			v.Old = true // UDP or RDMA
		}
	}
	return v, nil
}

// Client is a connected NFSv4 client.
type Client struct {
	Address string `json:"address"`
	// Minor is the minor version of NFSv4.
	Minor string `json:"minor"`
}

const maxClients = 1000

// ReadClients lists the clients with state on the server. The name of a client
// (its host name) is not read.
func ReadClients(procDir string) ([]Client, error) {
	dirs, err := os.ReadDir(filepath.Join(procDir, "clients"))
	if err != nil {
		return nil, err
	}
	out := []Client{}
	for _, d := range dirs {
		if len(out) == maxClients {
			break
		}
		data, err := os.ReadFile(filepath.Join(procDir, "clients", d.Name(), "info"))
		if err != nil {
			continue // gone in the meantime
		}
		var c Client
		for line := range strings.Lines(string(data)) {
			k, v, _ := strings.Cut(line, ":")
			v = strings.Trim(strings.TrimSpace(v), `"`)
			switch k {
			case "address":
				c.Address = hostOf(v)
			case "minor version":
				if len(v) == 1 && v[0] >= '0' && v[0] <= '9' {
					c.Minor = v
				}
			}
		}
		if c.Address != "" {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b Client) int { return strings.Compare(a.Address, b.Address) })
	return out, nil
}

// hostOf removes the port: "192.0.2.1:801" or "[2001:db8::1]:801".
func hostOf(addr string) string {
	if strings.HasPrefix(addr, "[") {
		h, _, _ := strings.Cut(addr[1:], "]")
		addr = h
	} else if i := strings.LastIndexByte(addr, ':'); i > 0 && strings.Count(addr, ":") == 1 {
		addr = addr[:i]
	}
	if len(addr) > 64 || strings.ContainsFunc(addr, func(r rune) bool { return !strings.ContainsRune("0123456789abcdefABCDEF.:", r) }) {
		return ""
	}
	return addr
}

// Message is the first lines of what a program printed on errors.
func Message(err error) string {
	var ce *sysexec.CommandError
	if !errors.As(err, &ce) {
		return ""
	}
	var out []string
	for line := range strings.Lines(ce.Stderr) {
		line = strings.TrimSpace(strings.ToValidUTF8(line, "?"))
		line = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, line)
		if line == "" {
			continue
		}
		if out = append(out, line); len(out) == 3 {
			break
		}
	}
	return strings.Join(out, " ")
}
