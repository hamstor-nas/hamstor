// SPDX-License-Identifier: AGPL-3.0-only

package shares

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/accounts"
	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/logging"
	"github.com/hamstor-nas/hamstor/internal/samba"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// debianConf is the default of Debian 13 without its comments.
const debianConf = `#======================= Global Settings =======================

[global]
   workgroup = WORKGROUP
   server role = standalone server
   obey pam restrictions = yes
   unix password sync = yes
   pam password change = yes
   map to guest = bad user
   usershare allow guests = yes

#======================= Share Definitions =======================

[homes]
   comment = Home Directories
   browseable = no
   valid users = %S
[printers]
   path = /var/tmp
   printable = yes
[print$]
   path = /var/lib/samba/printers
`

// env is the module with its own files and a testparm that merges them the way
// Samba does.
type env struct {
	t     *testing.T
	svc   *Service
	mux   *http.ServeMux
	dir   string
	log   *strings.Builder
	calls []string
	list  accounts.List
	fs    []zfs.Filesystem
	fail  map[string]error // by program
	down  bool             // smbd does not run
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), log: &strings.Builder{}, fail: map[string]error{}}
	e.list = accounts.List{
		Users:  []accounts.Account{{Name: "alice", UID: 10000, Kind: accounts.KindManaged, SMB: accounts.SMBEnabled, Groups: []string{"family"}}, {Name: "admin1", UID: 1000, Kind: accounts.KindOther}},
		Groups: []accounts.Group{{Name: "family", GID: 10001, Kind: accounts.KindManaged, Members: []string{"alice"}}, {Name: "media", GID: 1500, Kind: accounts.KindOther}},
	}
	e.fs = []zfs.Filesystem{
		{Name: "tank", Pool: "tank", Mountpoint: "/tank", Mounted: true, KeyLoaded: true},
		{Name: "tank/media", Pool: "tank", Mountpoint: "/tank/media", Mounted: true, KeyLoaded: true},
		{Name: "tank/locked", Pool: "tank", Mountpoint: "/tank/locked"},
		{Name: "tank/off", Pool: "tank", Mountpoint: "/tank/off", KeyLoaded: true},
		{Name: "tank/a b", Pool: "tank", Mountpoint: "/tank/a b", Mounted: true, KeyLoaded: true},
		{Name: "rpool/root", Pool: "rpool", Mountpoint: "/", Mounted: true, KeyLoaded: true, Protected: true},
		{Name: "rpool/log", Pool: "rpool", Mountpoint: "/var/log", Mounted: true, KeyLoaded: true},
	}
	logs := logging.New(e.log, slog.LevelDebug)
	open := func() (func(), bool) { return func() {}, true }
	e.svc = NewService(Options{
		Accounts:    func(context.Context) (accounts.List, error) { return e.list, nil },
		Filesystems: func(context.Context) ([]zfs.Filesystem, error) { return e.fs, nil },
		Lock:        open, LockPool: func(string) (func(), bool) { return open() },
		Audit: audit.New(logs), Log: logs.App,
	})
	e.svc.runner, e.svc.installed = e, func() bool { return true }
	e.svc.conf, e.svc.smbConf = filepath.Join(e.dir, "hamstor.conf"), filepath.Join(e.dir, "smb.conf")
	e.svc.now = func() time.Time { return time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC) }
	e.svc.identify = func(*http.Request) (string, string) { return "admin1", "192.0.2.1" }
	e.mux = http.NewServeMux()
	e.svc.Routes(e.mux)
	e.write("smb.conf", debianConf)
	return e
}

func (e *env) write(name, text string) {
	if err := os.WriteFile(filepath.Join(e.dir, name), []byte(text), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) read(name string) string {
	data, _ := os.ReadFile(filepath.Join(e.dir, name))
	return string(data)
}

// allowedCommands are the only command lines that may ever run.
var allowedCommands = []*regexp.Regexp{
	regexp.MustCompile(`^/usr/bin/testparm\|-s\|-v\|/[^|]+$`),
	regexp.MustCompile(`^/usr/bin/smbstatus\|--json$`),
	regexp.MustCompile(`^/usr/bin/smbcontrol\|smbd\|(reload-config|close(-denied)?-share\|[a-z0-9_][a-z0-9_-]*)$`),
	regexp.MustCompile(`^/usr/bin/systemctl\|(show\|smbd.service\|--property=ActiveState,UnitFileState|restart\|smbd.service|try-restart\|nmbd.service)$`),
}

func (e *env) Run(_ context.Context, path string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{path}, args...), "|")
	if !slices.ContainsFunc(allowedCommands, func(r *regexp.Regexp) bool { return r.MatchString(line) }) {
		e.t.Errorf("command not allowedCommands: %s", line)
	}
	e.calls = append(e.calls, line)
	if err := e.fail[path]; err != nil {
		return nil, err
	}
	switch path {
	case samba.TestparmPath:
		return testparm(args[2])
	case samba.SmbstatusPath:
		return []byte(`{"sessions":{},"tcons":{"1":{"service":"media"}}}`), nil
	case samba.SystemctlPath:
		if e.down {
			return []byte("ActiveState=inactive\nUnitFileState=enabled\n"), nil
		}
		return []byte("ActiveState=active\nUnitFileState=enabled\n"), nil
	}
	return nil, nil
}

// testparm merges a configuration with its includes: the last value counts, and
// a section can be opened again.
func testparm(path string) ([]byte, error) {
	defaults, err := os.ReadFile("../samba/testdata/testparm-v.txt")
	if err != nil {
		return nil, err
	}
	sections := map[string]map[string]string{"global": {}}
	for line := range strings.Lines(string(defaults)) {
		if strings.HasPrefix(line, "[") && !strings.HasPrefix(line, "[global]") {
			break
		}
		if k, v, ok := strings.Cut(strings.TrimSpace(line), " ="); ok {
			sections["global"][k] = strings.TrimSpace(v)
		}
	}
	current := "global"
	var read func(string) error
	read = func(p string) error {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil // Samba goes on without the file
		}
		for line := range strings.Lines(string(data)) {
			line = strings.TrimSpace(line)
			if line == "" || line[0] == '#' || line[0] == ';' {
				continue
			}
			if line[0] == '[' {
				current = strings.ToLower(strings.Trim(line, "[]"))
				if sections[current] == nil {
					sections[current] = map[string]string{}
				}
				continue
			}
			k, v, _ := strings.Cut(line, "=")
			k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
			switch {
			case k == "include":
				if err := read(v); err != nil {
					return err
				}
				continue
			case k == "nonsense":
				return &sysexec.CommandError{Command: "testparm", ExitCode: 1, Stderr: "Load smb config files from x\nUnknown parameter encountered: \"nonsense\"", Err: errors.New("exit status 1")}
			case v == "yes" || v == "no":
				v = strings.ToUpper(v[:1]) + v[1:]
			case v == "mandatory":
				v = "required"
			}
			sections[current][k] = strings.ReplaceAll(v, ",", "")
		}
		return nil
	}
	if err := read(path); err != nil {
		return nil, err
	}
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(sections)) {
		b.WriteString("[" + name + "]\n")
		for _, k := range slices.Sorted(maps.Keys(sections[name])) {
			fmt.Fprintf(&b, "\t%s = %s\n", k, sections[name][k])
		}
	}
	if g := sections["global"]; strings.EqualFold(g["security"], "ads") && g["realm"] == "" {
		// As testparm 4.22: an error, but with all values.
		return []byte(b.String()), &sysexec.CommandError{Command: "testparm", ExitCode: 1, Stderr: "ERROR: The 'security=ADS' mode requires 'realm' parameter to be set!", Err: errors.New("exit status 1")}
	}
	return []byte(b.String()), nil
}

func (e *env) do(method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/shares"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func (e *env) ok(path, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	rec := e.do(http.MethodPost, path, body)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("%s %s: %d %s", path, body, rec.Code, rec.Body)
	}
	return rec
}

// refused sends a request that must be refused and change nothing.
func (e *env) refused(path, body, code string) Error {
	e.t.Helper()
	smb, conf, n := e.read("smb.conf"), e.read("hamstor.conf"), len(e.changes())
	rec := e.do(http.MethodPost, path, body)
	var got Error
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code < 400 || got.Code != code {
		e.t.Errorf("%s %s: %d %s, want %s", path, body, rec.Code, rec.Body, code)
	}
	if e.read("smb.conf") != smb || e.read("hamstor.conf") != conf || len(e.changes()) != n {
		e.t.Errorf("%s %s changed something: %v", path, body, e.changes()[n:])
	}
	return got
}

func (e *env) preview(path, body string) Preview {
	e.t.Helper()
	var p Preview
	if err := json.Unmarshal(e.ok(path, strings.Replace(body, "{", `{"dry_run":true,`, 1)).Body.Bytes(), &p); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *env) get() List {
	e.t.Helper()
	rec := e.do(http.MethodGet, "", "")
	var l List
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil || rec.Code != http.StatusOK {
		e.t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	return l
}

// changes are the commands that do something.
func (e *env) changes() []string {
	var out []string
	for _, c := range e.calls {
		if strings.HasPrefix(c, samba.SmbcontrolPath) || strings.Contains(c, "restart") {
			out = append(out, c)
		}
	}
	return out
}

// setup makes Samba ready.
func (e *env) setup() *env {
	e.t.Helper()
	e.ok("/setup", `{"confirm":true}`)
	e.calls = nil
	return e
}
