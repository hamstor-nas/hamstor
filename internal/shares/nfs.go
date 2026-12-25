// SPDX-License-Identifier: AGPL-3.0-only

package shares

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/hamstor-nas/hamstor/internal/accounts"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
	"github.com/hamstor-nas/hamstor/internal/nfs"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// NFS exports of ZFS file systems, NFSv4 over TCP only (docs/NFS.md):
//
//	GET  /api/shares/nfs
//	POST /api/shares/nfs/{setup,create,update,delete}

// nfsPaths are the files and directories of the NFS server.
type nfsPaths struct {
	exports, conf       string // written by hamstor
	mainExports, main   string // of the admin
	exportsDir, confDir string
	procDir             string // /proc/fs/nfsd
	etab, rmtab         string
	mounts, fstab       string // of this machine as a client
}

var defaultNFSPaths = nfsPaths{
	exports: ExportsPath, conf: NFSConfPath,
	mainExports: MainExportsPath, main: NFSMainConfPath,
	exportsDir: filepath.Dir(ExportsPath), confDir: filepath.Dir(NFSConfPath),
	procDir: "/proc/fs/nfsd",
	etab:    "/var/lib/nfs/etab", rmtab: "/var/lib/nfs/rmtab",
	mounts: "/proc/self/mounts", fstab: "/etc/fstab",
}

// Problems of the NFS configuration.
const (
	// ProblemNFSSetting: a file of the admin sets a value of hamstor
	// differently, e.g. vers3=y.
	ProblemNFSSetting = "nfs_setting"
	// ProblemNFSOverridden: with the file of hamstor, a value is still
	// another one; a file read later sets it.
	ProblemNFSOverridden = "nfs_setting_overridden"
	ProblemNFSRootdir    = "nfs_rootdir"
	ProblemNFSKerberos   = "nfs_kerberos"
	ProblemNFSRoot       = "nfs_fsid_root"
	// ProblemNFSv3Clients: clients have mounted over NFSv3.
	ProblemNFSv3Clients = "nfs_v3_clients"
	ProblemNFSInvalid   = "nfs_config_invalid"
)

// Hints about the directory of an export.
const (
	// HintNoWriter: a client may write, but no user except root can, and
	// root on a client is mapped to nobody.
	HintNoWriter = "nfs_root_no_writer"
	// HintNoReader: only root can open the directory.
	HintNoReader = "nfs_root_no_reader"
)

// NFSRoot is the directory of an export with the numbers, which the clients
// must use for the same users.
type NFSRoot struct {
	Owner string   `json:"owner"`
	UID   uint32   `json:"uid"`
	Group string   `json:"group"`
	GID   uint32   `json:"gid"`
	Mode  string   `json:"mode"` // octal
	ACL   bool     `json:"acl"`
	Hints []string `json:"hints"`
}

// ExportInfo is an export with its state.
type ExportInfo struct {
	Export
	Mounted bool     `json:"mounted"`
	Root    *NFSRoot `json:"root"`
	// SMB names the SMB shares of the same dataset.
	SMB []string `json:"smb"`
	// Public are clients outside of private networks.
	Public []string `json:"public"`
	// Overlaps are paths of other exports above or below it.
	Overlaps []string `json:"overlaps"`
}

// ID is a user or group with its number, to set up the same on the clients.
type ID struct {
	Type   string `json:"type"`
	Name   string `json:"name"`
	Number uint32 `json:"number"`
	// Managed: from hamstor.
	Managed bool `json:"managed"`
}

// NFSList is the answer of GET /api/shares/nfs.
type NFSList struct {
	Installed bool `json:"installed"`
	// Setup is SetupOK, SetupNeeded or SetupModified.
	Setup   string       `json:"setup"`
	Service *nfs.Service `json:"service"` // null if systemd does not say
	// Helpers are services that run but are not needed (nfs.Helpers).
	Helpers []string `json:"helpers"`
	// HelpersUsed says why they are not masked (Helper* codes), while they
	// run.
	HelpersUsed []Problem `json:"helpers_used"`
	// Clients are connected now; null if that is not known.
	Clients  []nfs.Client `json:"clients"`
	Exports  []ExportInfo `json:"exports"`
	Others   []nfs.Entry  `json:"others"`
	Problems []Problem    `json:"problems"`
	Targets  []Target     `json:"targets"`
	IDs      []ID         `json:"ids"`
	// Error is set if the file systems, accounts or exports could not be
	// read.
	Error string `json:"error,omitempty"`
}

// Error codes of NFS.
const (
	CodeNFSNotInstalled = "nfs_not_installed"
	CodeNFSNotSetUp     = "nfs_not_set_up"
	CodeNFSModified     = "nfs_file_modified"
	CodeNFSConflict     = "nfs_config_conflict"
	CodeNFSNothingToDo  = "nfs_already_set_up"
	CodeNFSOthers       = "nfs_exports_unreadable"
	CodeExportNotFound  = "export_not_found"
	CodeExportTaken     = "dataset_exported_elsewhere"
	CodeInvalidClient   = "invalid_nfs_client"
	CodeExportNoChanges = "export_no_changes"
	CodeExportFailed    = "nfs_export_failed"
	CodeNFSRestart      = "nfs_restart_failed"
	CodeNFSRollback     = "nfs_rollback_failed"
	// CodePublicWrite: a client outside of private networks may write, and
	// the request did not confirm it (confirm_public_write).
	CodePublicWrite = "nfs_public_write_unconfirmed"
)

// ReasonExported: the file system is exported already.
const ReasonExported = "already_exported"

func (s *Service) handleNFSList(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), listTimeout)
	defer cancel()
	l := NFSList{Installed: s.nfsInstalled(), Setup: SetupNeeded, Helpers: []string{}, HelpersUsed: []Problem{}, Exports: []ExportInfo{}, Others: []nfs.Entry{},
		Problems: []Problem{}, Targets: []Target{}, IDs: []ID{}}
	exports, state, err := readExports(s.nfs.exports)
	if err != nil {
		s.Log.Error("cannot read the list of exports", "error", err)
	}
	all, err := s.Accounts(ctx)
	if err != nil {
		s.Log.Error("cannot read the accounts for the exports", "error", err)
		l.Error = CodeInternal
	}
	for _, u := range all.Users {
		l.IDs = append(l.IDs, ID{TypeUser, u.Name, u.UID, u.Kind == accounts.KindManaged})
	}
	for _, g := range all.Groups {
		l.IDs = append(l.IDs, ID{TypeGroup, g.Name, g.GID, g.Kind == accounts.KindManaged})
	}
	file, err := s.Filesystems(ctx)
	if err != nil {
		s.Log.Warn("cannot read the file systems for the exports", "error", err)
		l.Error = CodeDatasets
	}
	l.Targets = exportTargets(file, exports)
	others, err := nfs.ReadEntries(s.nfs.mainExports, s.nfs.exportsDir, s.nfs.exports)
	if err != nil {
		s.Log.Warn("cannot read the other exports", "error", err)
		l.Error = CodeNFSOthers
	}
	if others != nil {
		l.Others = others
	}
	smb, _, _ := readConf(s.conf)
	if l.Installed {
		if st, helpers, err := nfs.ServiceState(ctx, s.runner); err == nil {
			l.Service = &st
			if helpers != nil {
				l.Helpers = helpers
				_, l.HelpersUsed = s.helperUsers(ctx)
			}
		}
		if c, err := nfs.ReadClients(s.nfs.procDir); err == nil {
			l.Clients = c
		}
		l.Setup = s.nfsSetupState(state, l.Service)
		l.Problems = s.nfsProblems(ctx, others, true)
	}
	for _, e := range sortedExports(exports) {
		i := ExportInfo{Export: e, SMB: []string{}, Public: []string{}, Overlaps: []string{}}
		for _, f := range file {
			i.Mounted = i.Mounted || f.Mounted && f.Mountpoint == e.Path
		}
		if i.Mounted {
			if i.Root, err = readNFSRoot(e); err != nil {
				s.Log.Warn("cannot read the directory of an export", "dataset", e.Dataset, "error", err)
			}
		}
		for _, sh := range sorted(smb) {
			if sh.Dataset == e.Dataset {
				i.SMB = append(i.SMB, sh.Name)
			}
		}
		for _, c := range e.Clients {
			if Public(netipPrefix(c.Address)) {
				i.Public = append(i.Public, c.Address)
			}
		}
		i.Overlaps = overlaps(e.Path, others)
		l.Exports = append(l.Exports, i)
	}
	httpjson.Write(w, http.StatusOK, l)
}

// overlaps names other exports above the path (if they reach it) or below it.
func overlaps(p string, others []nfs.Entry) []string {
	out := []string{}
	for _, o := range others {
		clean := path.Clean(o.Path)
		above := strings.HasPrefix(p+"/", strings.TrimSuffix(clean, "/")+"/") && clean != p && o.Crossmnt()
		if (above || strings.HasPrefix(clean, p+"/")) && !slices.Contains(out, clean) {
			out = append(out, clean)
		}
	}
	return out
}

// exportTargets says for every file system whether it can be exported.
func exportTargets(list []zfs.Filesystem, exports []Export) []Target {
	out := targets(list, nil)
	for i := range out {
		if out[i].Reason == "" && findExport(exports, out[i].Dataset) != nil {
			out[i].Reason = ReasonExported
		}
	}
	return out
}

// nfsSetupState works out whether the server uses the settings of hamstor.
func (s *Service) nfsSetupState(exports fileState, svc *nfs.Service) string {
	conf := readNFSConf(s.nfs.conf)
	switch {
	case exports == fileModified || conf == fileModified:
		return SetupModified
	case exports != fileOK || conf != fileOK:
		return SetupNeeded
	}
	// Written, but the server has not been started again since.
	if svc != nil && svc.Running {
		if v, err := nfs.ReadVersions(s.nfs.procDir); err == nil && v.Old {
			return SetupNeeded
		}
	}
	return SetupOK
}

// nfsProblems lists what is in the way: in the files of the admin, and with
// all the files the effective values, if mine.
func (s *Service) nfsProblems(ctx context.Context, others []nfs.Entry, mine bool) []Problem {
	out := []Problem{}
	base, err := s.nfsConfWith(ctx, nil)
	if err != nil {
		return append(out, Problem{Code: ProblemNFSInvalid, Detail: err.Error()})
	}
	for _, set := range nfsdSettings {
		if v := base.Get("nfsd", set.key); v != "" && !sameValue(v, set.value) {
			out = append(out, Problem{Code: ProblemNFSSetting, Detail: set.key + "=" + v})
		}
	}
	// RDMA would open another port (20049).
	if v := base.Get("nfsd", "rdma"); v != "" {
		if on, ok := nfs.Bool(v); !ok || on {
			out = append(out, Problem{Code: ProblemNFSSetting, Detail: "rdma=" + v})
		}
	}
	if v := base.Get("exports", "rootdir"); v != "" {
		out = append(out, Problem{Code: ProblemNFSRootdir, Detail: v})
	}
	for _, e := range others {
		if e.Sec() {
			out = append(out, Problem{Code: ProblemNFSKerberos, Detail: e.Path})
		}
		if e.Root() {
			out = append(out, Problem{Code: ProblemNFSRoot, Detail: e.Path})
		}
	}
	if v, err := nfs.ReadVersions(s.nfs.procDir); err == nil && v.Old {
		if n := countLines(s.nfs.rmtab); n > 0 {
			out = append(out, Problem{Code: ProblemNFSv3Clients, Detail: strconv.Itoa(n)})
		}
	}
	if !mine || len(out) > 0 {
		return out
	}
	eff, err := s.nfsConfWith(ctx, renderNFSConf())
	if err != nil {
		return append(out, Problem{Code: ProblemNFSInvalid, Detail: err.Error()})
	}
	for _, set := range nfsdSettings {
		if v := eff.Get("nfsd", set.key); !sameValue(v, set.value) {
			out = append(out, Problem{Code: ProblemNFSOverridden, Detail: set.key + "=" + v})
		}
	}
	return out
}

func sameValue(have, want string) bool {
	h, ok1 := nfs.Bool(have)
	w, ok2 := nfs.Bool(want)
	if ok1 && ok2 {
		return h == w
	}
	return strings.TrimSpace(have) == want
}

func countLines(file string) int {
	data, err := os.ReadFile(file)
	if err != nil {
		return 0
	}
	n := 0
	for line := range strings.Lines(string(data)) {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

// nfsConfWith merges a copy of nfs.conf and the files of its directory, with
// mine as the file of hamstor (or without it, if nil), as the server would.
func (s *Service) nfsConfWith(ctx context.Context, mine []byte) (nfs.Conf, error) {
	dir, err := os.MkdirTemp("", "hamstor-nfs-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "nfs.conf")
	copyFile := func(from, to string) error {
		data, err := os.ReadFile(from)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		return os.WriteFile(to, data, 0o600)
	}
	if err := copyFile(s.nfs.main, file); err != nil {
		return nil, err
	}
	if err := os.Mkdir(file+".d", 0o700); err != nil {
		return nil, err
	}
	names, err := filepath.Glob(filepath.Join(s.nfs.confDir, "*.conf"))
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		if n == s.nfs.conf {
			continue
		}
		if err := copyFile(n, filepath.Join(file+".d", filepath.Base(n))); err != nil {
			return nil, err
		}
	}
	if mine != nil {
		if err := os.WriteFile(filepath.Join(file+".d", filepath.Base(s.nfs.conf)), mine, 0o600); err != nil {
			return nil, err
		}
	}
	ctx, stderr := sysexec.CaptureStderr(ctx)
	c, err := nfs.ReadConf(ctx, s.runner, file)
	if err != nil {
		return nil, errors.New(firstLine(nfs.Message(err), "nfsconf failed"))
	}
	// nfsconf prints errors and goes on.
	if msg := strings.TrimSpace(stderr()); msg != "" {
		return nil, errors.New(firstLine(strings.ReplaceAll(msg, dir+"/nfs.conf", "/etc/nfs.conf"), ""))
	}
	return c, nil
}

func firstLine(s, fallback string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if s == "" {
		return fallback
	}
	return s
}

// netipPrefix reads a client of the file, which is valid.
func netipPrefix(addr string) netip.Prefix {
	_, p, _ := ParseClient(addr)
	return p
}

// readNFSRoot looks at the directory of an export.
func readNFSRoot(e Export) (*NFSRoot, error) {
	st, err := statDir(e.Path)
	if err != nil {
		return nil, err
	}
	r := &NFSRoot{Owner: ownerName(st.Uid), UID: st.Uid, Group: groupName(st.Gid), GID: st.Gid, Mode: fmt.Sprintf("%04o", st.Mode&0o7777), Hints: []string{}}
	if n, err := syscall.Getxattr(e.Path, "system.posix_acl_access", nil); err == nil && n > 0 {
		r.ACL = true
		return r, nil
	}
	// Who is not root: root on a client is nobody here (root_squash).
	can := func(bits uint32) bool {
		return st.Uid != 0 && st.Mode>>6&bits == bits || st.Mode>>3&bits == bits || st.Mode&bits == bits
	}
	write := slices.ContainsFunc(e.Clients, func(c Client) bool { return c.Write })
	switch {
	case !can(needRead):
		r.Hints = append(r.Hints, HintNoReader)
	case write && !can(needWrite):
		r.Hints = append(r.Hints, HintNoWriter)
	}
	return r, nil
}
