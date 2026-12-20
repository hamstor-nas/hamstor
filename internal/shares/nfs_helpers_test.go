// SPDX-License-Identifier: AGPL-3.0-only

package shares

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/nfs"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// nfsEnv simulates the NFS server as seen on Debian 13: nfsconf merges
// nfs.conf with nfs.conf.d, exportfs checks the files and writes etab, and a
// restart makes the kernel offer what the merged configuration says.
type nfsEnv struct {
	*env
	root    string
	running bool
	helpers []string
	// failRestart: the next restarts fail.
	failRestart int
	// badEtab: exportfs succeeds, but writes a read-only export.
	badEtab bool
	// masked: rpcbind and statd are masked. users are further units that
	// want a helper (as WantedBy). maskFails: the mask command fails;
	// maskIgnored: it succeeds, but they keep running.
	masked                 bool
	users                  []string
	maskFails, maskIgnored bool
}

// realExportOptions are the keywords exportfs knows (exports(5)), those with a
// value without it.
var realExportOptions = []string{"rw", "ro", "sync", "async", "secure", "insecure", "wdelay", "no_wdelay", "hide", "nohide", "crossmnt", "nocrossmnt",
	"subtree_check", "no_subtree_check", "root_squash", "no_root_squash", "all_squash", "no_all_squash", "sec", "fsid", "anonuid", "anongid", "mp", "refer", "replicas"}

func newNFSEnv(t *testing.T) *nfsEnv {
	e := &nfsEnv{env: newEnv(t), running: true, helpers: []string{"rpcbind.socket", "rpc-statd.service"}}
	e.root = filepath.Join(e.dir, "nfs")
	e.svc.nfs = nfsPaths{
		exports: filepath.Join(e.root, "exports.d/hamstor.exports"), conf: filepath.Join(e.root, "nfs.conf.d/hamstor.conf"),
		mainExports: filepath.Join(e.root, "exports"), main: filepath.Join(e.root, "nfs.conf"),
		exportsDir: filepath.Join(e.root, "exports.d"), confDir: filepath.Join(e.root, "nfs.conf.d"),
		procDir: filepath.Join(e.root, "proc"),
		etab:    filepath.Join(e.root, "etab"), rmtab: filepath.Join(e.root, "rmtab"),
		mounts: filepath.Join(e.root, "mounts"), fstab: filepath.Join(e.root, "fstab"),
	}
	e.svc.nfsInstalled = func() bool { return true }
	e.svc.runner = e
	for _, d := range []string{"nfs.conf.d", "proc/clients"} {
		if err := os.MkdirAll(filepath.Join(e.root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// As Debian installs it: everything commented out, and NFSv3 on.
	e.put("nfs.conf", "[general]\npipefs-directory=/run/rpc_pipefs\n[nfsd]\n# vers3=y\n[mountd]\nmanage-gids=y\n")
	e.put("exports", "# /etc/exports: the access control list\n")
	e.put("proc/versions", "+3 +4 +4.1 +4.2\n")
	e.put("proc/portlist", "tcp 2049\nudp 2049\n")
	e.put("mounts", "/dev/sda1 / ext4 rw,relatime 0 0\nproc /proc proc rw 0 0\n")
	e.put("fstab", "# <file system> <mount point> <type> <options> <dump> <pass>\nUUID=x / ext4 errors=remount-ro 0 1\n")
	return e
}

func (e *nfsEnv) put(name, text string) {
	p := filepath.Join(e.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *nfsEnv) get(name string) string {
	data, _ := os.ReadFile(filepath.Join(e.root, name))
	return string(data)
}

var nfsCommands = []*regexp.Regexp{
	regexp.MustCompile(`^/usr/sbin/exportfs\|-r$`),
	regexp.MustCompile(`^/usr/sbin/nfsconf\|--file\|/[^|]+/nfs\.conf\|--dump$`),
	regexp.MustCompile(`^/usr/bin/systemctl\|show\|--property=Id,ActiveState,UnitFileState\|nfs-server\.service\|rpcbind\.socket\|rpcbind\.service\|rpc-statd\.service$`),
	regexp.MustCompile(`^/usr/bin/systemctl\|restart\|nfs-server\.service$`),
	regexp.MustCompile(`^/usr/bin/systemctl\|show\|--property=Id,LoadState,RequiredBy,RequisiteOf,WantedBy,BoundBy,UpheldBy,ConsistsOf,TriggeredBy\|rpcbind\.socket\|rpcbind\.service\|rpc-statd\.service$`),
	regexp.MustCompile(`^/usr/bin/systemctl\|mask\|--now\|rpcbind\.socket\|rpcbind\.service\|rpc-statd\.service$`),
}

// helperDeps is what systemd says on Debian 13 after installing
// nfs-kernel-server (taken from the Claude development VM).
var helperDeps = map[string]string{
	"rpcbind.socket":    "RequiredBy=rpc-statd.service rpcbind.service\nWantedBy=nfs-server.service sockets.target\nTriggeredBy=",
	"rpcbind.service":   "RequiredBy=\nWantedBy=multi-user.target\nTriggeredBy=rpcbind.socket",
	"rpc-statd.service": "RequiredBy=\nWantedBy=nfs-server.service\nTriggeredBy=",
}

func (e *nfsEnv) Run(ctx context.Context, path string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{path}, args...), "|")
	if !slices.ContainsFunc(nfsCommands, func(r *regexp.Regexp) bool { return r.MatchString(line) }) {
		return e.env.Run(ctx, path, args...)
	}
	e.calls = append(e.calls, line)
	if err := e.fail[path+" "+args[0]]; err != nil {
		return nil, err
	}
	switch {
	case path == nfs.NfsconfPath:
		c, msg := mergeNFSConf(args[1])
		sysexec.NoteStderr(ctx, msg)
		return []byte(c), nil
	case path == nfs.ExportfsPath:
		return nil, e.exportfs()
	case args[0] == "show" && strings.Contains(args[1], "LoadState"):
		var b strings.Builder
		load := map[bool]string{true: "masked", false: "loaded"}[e.masked]
		for i, h := range nfs.Helpers {
			if i > 0 {
				b.WriteString("\n")
			}
			deps := helperDeps[h]
			if h == "rpcbind.service" && len(e.users) > 0 {
				deps = "RequiredBy=" + strings.Join(e.users, " ") + "\nWantedBy=multi-user.target\nTriggeredBy=rpcbind.socket"
			}
			fmt.Fprintf(&b, "Id=%s\nLoadState=%s\n%s\nRequisiteOf=\nBoundBy=\nUpheldBy=\nConsistsOf=\n", h, load, deps)
		}
		return []byte(b.String()), nil
	case args[0] == "mask":
		if e.maskFails {
			return nil, &sysexec.CommandError{Command: "systemctl", ExitCode: 1, Stderr: "Failed to mask unit: Access denied", Err: errors.New("exit status 1")}
		}
		if !e.maskIgnored {
			e.masked, e.helpers = true, nil
		}
		return nil, nil
	case args[0] == "show":
		var b strings.Builder
		state := map[bool]string{true: "active", false: "inactive"}
		fmt.Fprintf(&b, "Id=nfs-server.service\nActiveState=%s\nUnitFileState=enabled\n", state[e.running])
		for _, h := range nfs.Helpers {
			fmt.Fprintf(&b, "\nId=%s\nActiveState=%s\nUnitFileState=enabled\n", h, state[slices.Contains(e.helpers, h)])
		}
		return []byte(b.String()), nil
	case args[0] == "restart":
		if e.failRestart > 0 {
			e.failRestart--
			e.running = false
			return nil, &sysexec.CommandError{Command: "systemctl", ExitCode: 1, Stderr: "Job for nfs-server.service failed.", Err: errors.New("exit status 1")}
		}
		e.running = true
		c, _ := mergeNFSConf(e.svc.nfs.main)
		conf := nfs.Conf{}
		section := ""
		for l := range strings.Lines(c) {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, "[") {
				section = strings.Trim(l, "[]")
				conf[section] = map[string]string{}
			} else if k, v, ok := strings.Cut(l, " = "); ok {
				conf[section][k] = v
			}
		}
		on := func(key string, def bool) bool {
			if v, ok := nfs.Bool(conf.Get("nfsd", key)); ok {
				return v
			}
			return def
		}
		versions := []string{map[bool]string{true: "+3", false: "-3"}[on("vers3", true)], "+4", "+4.1", "+4.2"}
		e.put("proc/versions", strings.Join(versions, " ")+"\n")
		ports := "tcp 2049\n"
		if on("udp", true) {
			ports += "udp 2049\n"
		}
		e.put("proc/portlist", ports)
		return nil, e.exportfs()
	}
	return nil, nil
}

// mergeNFSConf does what nfsconf --dump does: the file, then the files of its
// directory in the order of their names; the last value counts.
func mergeNFSConf(file string) (string, string) {
	conf := map[string]map[string]string{}
	var msg string
	read := func(p string) {
		data, err := os.ReadFile(p)
		if err != nil {
			return
		}
		section := ""
		for n, l := range slices.Collect(strings.Lines(string(data))) {
			l = strings.TrimSpace(l)
			switch {
			case l == "" || l[0] == '#':
			case l[0] == '[':
				if !strings.HasSuffix(l, "]") {
					msg += fmt.Sprintf("nfsconf: config error at %s:%d: non-matched ']', ignoring until next section\n", p, n+1)
					section = ""
					continue
				}
				section = strings.Trim(l, "[]")
				if conf[section] == nil {
					conf[section] = map[string]string{}
				}
			default:
				k, v, ok := strings.Cut(l, "=")
				if !ok {
					msg += fmt.Sprintf("nfsconf: config error at %s:%d: line not empty and not an assignment\n", p, n+1)
					continue
				}
				if section != "" {
					conf[section][strings.TrimSpace(k)] = strings.TrimSpace(v)
				}
			}
		}
	}
	read(file)
	names, _ := filepath.Glob(file + ".d/*.conf")
	slices.Sort(names)
	for _, n := range names {
		read(n)
	}
	var b strings.Builder
	for _, s := range slices.Sorted(maps.Keys(conf)) {
		b.WriteString("[" + s + "]\n")
		for _, k := range slices.Sorted(maps.Keys(conf[s])) {
			fmt.Fprintf(&b, " %s = %s\n", k, conf[s][k])
		}
		b.WriteString("\n")
	}
	return b.String(), msg
}

// exportfs reads all export files, writes etab and fails as the real one does
// on unknown options and missing paths, but goes on with the rest.
func (e *nfsEnv) exportfs() error {
	files := []string{e.svc.nfs.mainExports}
	names, _ := filepath.Glob(filepath.Join(e.svc.nfs.exportsDir, "*.exports"))
	slices.Sort(names)
	files = append(files, names...)
	var etab, errs strings.Builder
	for _, f := range files {
		data, _ := os.ReadFile(f)
		for n, l := range slices.Collect(strings.Lines(string(data))) {
			words := strings.Fields(strings.SplitN(l, "#", 2)[0])
			if len(words) == 0 {
				continue
			}
			p := words[0]
			if !strings.HasPrefix(p, "/srv/") && p != "/srv" && !slices.ContainsFunc(e.fs, func(f zfs.Filesystem) bool { return f.Mounted && f.Mountpoint == p }) {
				fmt.Fprintf(&errs, "exportfs: Failed to stat %s: No such file or directory\n", p)
			}
			for _, w := range words[1:] {
				client, opts, _ := strings.Cut(w, "(")
				opts = strings.TrimSuffix(opts, ")")
				for o := range strings.SplitSeq(opts, ",") {
					k, _, _ := strings.Cut(o, "=")
					if !slices.Contains(realExportOptions, k) {
						fmt.Fprintf(&errs, "exportfs: %s:%d: unknown keyword \"%s\"\n", f, n+1, o)
					}
				}
				if e.badEtab {
					opts = strings.ReplaceAll(opts, "rw", "ro")
				}
				fmt.Fprintf(&etab, "%s\t%s(%s,wdelay,hide,secure_locks,acl,no_pnfs,anonuid=65534,anongid=65534,%s)\n", p, client, opts, opts)
			}
		}
	}
	e.put("etab", etab.String())
	if errs.Len() > 0 {
		return &sysexec.CommandError{Command: "exportfs", ExitCode: 1, Stderr: errs.String(), Err: errors.New("exit status 1")}
	}
	return nil
}

func (e *nfsEnv) nfsOK(path, body string) map[string]any {
	e.t.Helper()
	rec := e.ok("/nfs"+path, body)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return m
}

func (e *nfsEnv) nfsPreview(path, body string) NFSPreview {
	e.t.Helper()
	var p NFSPreview
	if err := json.Unmarshal(e.ok("/nfs"+path, strings.Replace(strings.Replace(body, "{}", `{"dry_run":true}`, 1), "{\"", `{"dry_run":true,"`, 1)).Body.Bytes(), &p); err != nil {
		e.t.Fatal(err)
	}
	return p
}

// nfsRefused sends a request that must be refused and change neither a file
// nor the server.
func (e *nfsEnv) nfsRefused(path, body, code string) Error {
	e.t.Helper()
	before := e.files()
	n := len(e.nfsChanges())
	rec := e.do(http.MethodPost, "/nfs"+path, body)
	var got Error
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code < 400 || got.Code != code {
		e.t.Errorf("%s %s: %d %s, want %s", path, body, rec.Code, rec.Body, code)
	}
	if after := e.files(); !maps.Equal(before, after) || len(e.nfsChanges()) != n {
		e.t.Errorf("%s %s changed something: %v", path, body, e.nfsChanges()[n:])
	}
	return got
}

// files are the contents of all files of the server.
func (e *nfsEnv) files() map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(e.root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.Contains(p, "/proc/") {
			data, _ := os.ReadFile(p)
			out[p] = string(data)
		}
		return nil
	})
	return out
}

func (e *nfsEnv) nfsChanges() []string {
	var out []string
	for _, c := range e.calls {
		if strings.HasPrefix(c, nfs.ExportfsPath) || strings.Contains(c, "|restart|") {
			out = append(out, c)
		}
	}
	return out
}

func (e *nfsEnv) list() NFSList {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/nfs", "")
	var l NFSList
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil || rec.Code != http.StatusOK {
		e.t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	return l
}

// nfsSetup makes the server ready.
func (e *nfsEnv) nfsSetup() *nfsEnv {
	e.t.Helper()
	e.nfsOK("/setup", `{"confirm":true}`)
	e.calls = nil
	return e
}
