// SPDX-License-Identifier: AGPL-3.0-only

package accounts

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
	"strconv"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/logging"
	"github.com/hamstor-nas/hamstor/internal/samba"
	"github.com/hamstor-nas/hamstor/internal/secrets"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

const (
	basePasswd = `root:x:0:0:root:/root:/bin/bash
daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin
admin1:x:1000:1000:Admin One,,,:/home/admin1:/bin/bash
nobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin
`
	baseGroup = `root:x:0:
daemon:x:1:
sudo:x:27:admin1
docker:x:980:
hamstor-admin:x:989:admin1
admin1:x:1000:
media:x:1500:admin1
nogroup:x:65534:
`
)

// env is the module with its own passwd and group files, and programs that
// change them the way shadow-utils 4.17.4 does (observed on Debian 13).
type env struct {
	t        *testing.T
	svc      *Service
	etc, cfg string
	mux      *http.ServeMux
	appLog   *strings.Builder
	calls    []string
	zfsOn    bool
	// zfs maps "dataset\tproperty" to a value; everything else is 0.
	zfs      map[string]string
	datasets []string
	zfsErr   error
	findOut  string
	findErr  error
	// fail makes a program end with an exit code and a message.
	fail map[string]*sysexec.CommandError
	// idle programs report success without doing anything.
	idle map[string]bool
	user string

	// smb is Samba's password database: enabled or not. passwords is what
	// came through stdin.
	smb       map[string]bool
	passwords map[string]string
	smbErr    error
	blocked   *samba.Blocked
	sessions  map[string]string // PID to user
}

// localNames answers from the same files, plus some from elsewhere (LDAP).
type localNames struct {
	e       *env
	names   []string
	numbers []uint32
}

func (l *localNames) taken(name string) (bool, error) {
	s := l.e.system()
	return s.user(name) != nil || s.group(name) != nil || slices.Contains(l.names, name), nil
}

func (l *localNames) numberTaken(n uint32) (bool, error) {
	return l.e.system().numberUsed(n) || slices.Contains(l.numbers, n), nil
}

func (l *localNames) gid(name string) (uint32, bool) {
	g := l.e.system().group(name)
	if g == nil {
		return 0, false
	}
	return g.gid, true
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, etc: t.TempDir(), cfg: t.TempDir(), appLog: &strings.Builder{}, zfs: map[string]string{},
		datasets: []string{"tank", "tank/a b"}, zfsOn: true, fail: map[string]*sysexec.CommandError{}, idle: map[string]bool{}, user: "admin1",
		smb: map[string]bool{}, passwords: map[string]string{}, sessions: map[string]string{}}
	e.write("passwd", basePasswd)
	e.write("group", baseGroup)
	e.write("mountinfo", "")
	logs := logging.New(e.appLog, slog.LevelDebug)
	e.svc = NewService(Options{StateDir: e.cfg, AdminGroup: PackageGroup, ZFS: func() bool { return e.zfsOn }, Audit: audit.New(logs), Log: logs.App})
	e.svc.etc, e.svc.mountinfo = e.etc, filepath.Join(e.etc, "mountinfo")
	e.svc.runner, e.svc.names = e, &localNames{e: e}
	e.svc.identify = func(*http.Request) (string, string) { return e.user, "192.0.2.1" }
	e.svc.SMBBlocked = func(context.Context) *samba.Blocked { return e.blocked }
	e.blocked = &samba.Blocked{Code: samba.CodeNotInstalled}
	e.mux = http.NewServeMux()
	e.svc.Routes(e.mux)
	return e
}

func (e *env) write(name, text string) {
	if err := os.WriteFile(filepath.Join(e.etc, name), []byte(text), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) append(name, line string) {
	data, _ := os.ReadFile(filepath.Join(e.etc, name))
	e.write(name, string(data)+line+"\n")
}

// replace changes a file as somebody on the command line would.
func (e *env) replace(name, old, repl string) {
	data, _ := os.ReadFile(filepath.Join(e.etc, name))
	if !strings.Contains(string(data), old) {
		e.t.Fatalf("%s has no %q:\n%s", name, old, data)
	}
	e.write(name, strings.Replace(string(data), old, repl, 1))
}

func (e *env) system() *system {
	s, err := readSystem(e.etc)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *env) registry() *registry {
	r, err := readRegistry(e.cfg)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// allowed are the only command lines that may ever run.
var allowed = []*regexp.Regexp{
	regexp.MustCompile(`^/usr/sbin/useradd\|-M\|-U\|-u\|[0-9]+\|-d\|/nonexistent\|-s\|/usr/sbin/nologin\|-K\|SUB_UID_COUNT=0\|-K\|SUB_GID_COUNT=0\|-c\|[^:|]*,,,,hamstor=[0-9a-f]{16}\|[a-z_][a-z0-9_-]*$`),
	regexp.MustCompile(`^/usr/sbin/usermod\|-c\|[^:|]*,,,,hamstor=[0-9a-f]{16}\|[a-z_][a-z0-9_-]*$`),
	regexp.MustCompile(`^/usr/sbin/(userdel|groupdel)\|[a-z_][a-z0-9_-]*$`),
	regexp.MustCompile(`^/usr/sbin/groupadd\|-g\|[0-9]+\|[a-z_][a-z0-9_-]*$`),
	regexp.MustCompile(`^/usr/bin/gpasswd\|-[ad]\|[a-z_][a-z0-9_-]*\|[a-z_][a-z0-9_-]*$`),
	regexp.MustCompile(`^/usr/sbin/zfs\|get\|-Hp\|-t\|filesystem\|-o\|name,property,value\|[a-z0-9@,]+$`),
	regexp.MustCompile(`^/usr/bin/smbpasswd\|(-s\|-a|-e|-d)\|[a-z_][a-z0-9_-]*$`),
	regexp.MustCompile(`^/usr/bin/pdbedit\|(-L\|-v|-x\|-u\|[a-z_][a-z0-9_-]*)$`),
	regexp.MustCompile(`^/usr/bin/smbstatus\|--json$`),
	regexp.MustCompile(`^/usr/bin/smbcontrol\|[0-9]+\|shutdown$`),
	regexp.MustCompile(`^/usr/bin/find(\|/[^|]*)+\|-xdev\|-[ug]id\|[0-9]+\|-printf\|x$`),
}

func (e *env) Run(_ context.Context, path string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{path}, args...), "|")
	if !slices.ContainsFunc(allowed, func(r *regexp.Regexp) bool { return r.MatchString(line) }) {
		e.t.Errorf("command not allowed: %s", line)
	}
	e.calls = append(e.calls, line)
	switch path {
	case zfs.ZfsPath:
		return e.zfsGet(args[len(args)-1])
	case FindPath:
		return []byte(e.findOut), e.findErr
	}
	if err := e.fail[path]; err != nil {
		err.Command, err.Err = sysexec.CommandName(path, args), errors.New("exit status")
		return nil, err
	}
	if e.idle[path] && args[0] != "-L" {
		return nil, nil
	}
	name := args[len(args)-1]
	switch path {
	case samba.PdbeditPath:
		if args[0] == "-x" {
			delete(e.smb, name)
			return nil, nil
		}
		return e.pdbedit(), e.smbErr
	case samba.SmbpasswdPath:
		// As Samba 4.22: a new password enables the account.
		e.smb[name] = args[0] != "-d"
	case samba.SmbstatusPath:
		var list []string
		for pid, user := range e.sessions {
			list = append(list, fmt.Sprintf(`"%s":{"username":%q,"server_id":{"pid":"%s"}}`, pid, user, pid))
		}
		return []byte(`{"sessions":{` + strings.Join(list, ",") + `},"tcons":{}}`), nil
	case samba.SmbcontrolPath:
		delete(e.sessions, args[0])
	case UseraddPath:
		e.append("passwd", fmt.Sprintf("%s:x:%s:%s:%s:%s:%s", name, args[3], args[3], args[13], args[5], args[7]))
		e.append("group", fmt.Sprintf("%s:x:%s:", name, args[3]))
	case UsermodPath:
		e.edit("passwd", name, func(f []string) []string { f[4] = args[1]; return f })
	case UserdelPath:
		e.edit("passwd", name, func([]string) []string { return nil })
		e.edit("group", "", func(f []string) []string {
			members := slices.DeleteFunc(strings.Split(f[3], ","), func(m string) bool { return m == name })
			f[3] = strings.Join(members, ",")
			if f[0] == name && f[3] == "" {
				return nil
			}
			return f
		})
	case GroupaddPath:
		e.append("group", fmt.Sprintf("%s:x:%s:", name, args[1]))
	case GroupdelPath:
		e.edit("group", name, func([]string) []string { return nil })
	case GpasswdPath:
		e.edit("group", name, func(f []string) []string {
			members := slices.DeleteFunc(strings.Split(f[3], ","), func(m string) bool { return m == "" || m == args[1] })
			if args[0] == "-a" {
				members = append(members, args[1])
			}
			f[3] = strings.Join(members, ",")
			return f
		})
	}
	return nil, nil
}

// RunInput keeps the password, so that a test can look for it elsewhere.
func (e *env) RunInput(ctx context.Context, in secrets.Secret, path string, args ...string) ([]byte, error) {
	if path != samba.SmbpasswdPath || args[0] != "-s" {
		e.t.Errorf("unexpected input for %s", path)
	}
	out, err := e.Run(ctx, path, args...)
	if err == nil && !e.idle[path] {
		e.passwords[args[len(args)-1]] = in.Reveal()
	}
	return out, err
}

func (e *env) pdbedit() []byte {
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(e.smb)) {
		flags := "[U          ]"
		if !e.smb[name] {
			flags = "[DU         ]"
		}
		b.WriteString("---------------\nUnix username:        " + name + "\nNT username:          \nAccount Flags:        " + flags + "\nPassword last set:    Mon, 14 Dec 2026 22:51:11 CET\n")
	}
	return []byte(b.String())
}

// edit changes the line of name, or all lines without one; nil removes it.
func (e *env) edit(file, name string, change func([]string) []string) {
	data, _ := os.ReadFile(filepath.Join(e.etc, file))
	var out strings.Builder
	for line := range strings.Lines(string(data)) {
		f := strings.Split(strings.TrimSpace(line), ":")
		if name == "" || f[0] == name {
			if f = change(f); f == nil {
				continue
			}
		}
		out.WriteString(strings.Join(f, ":") + "\n")
	}
	e.write(file, out.String())
}

func (e *env) zfsGet(props string) ([]byte, error) {
	if e.zfsErr != nil {
		return nil, e.zfsErr
	}
	var b strings.Builder
	for _, d := range e.datasets {
		for p := range strings.SplitSeq(props, ",") {
			v, ok := e.zfs[d+"\t"+p]
			if !ok {
				v, ok = e.zfs[d]
			}
			if !ok {
				v = "0"
			}
			b.WriteString(d + "\t" + p + "\t" + v + "\n")
		}
	}
	return []byte(b.String()), nil
}

// do sends a request; body is a JSON object.
func (e *env) do(method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/accounts"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

// ok sends a request that must work.
func (e *env) ok(path, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	rec := e.do(http.MethodPost, path, body)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("%s %s: %d %s", path, body, rec.Code, rec.Body)
	}
	return rec
}

// refused sends a request that must be refused with the code, without any
// change.
func (e *env) refused(path, body, code string) Error {
	e.t.Helper()
	before := e.changes()
	rec := e.do(http.MethodPost, path, body)
	var got Error
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code < 400 || got.Code != code {
		e.t.Errorf("%s %s: %d %s, want %s", path, body, rec.Code, rec.Body, code)
	}
	if after := e.changes(); len(after) != len(before) {
		e.t.Errorf("%s %s ran %v", path, body, after[len(before):])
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

// changes are the commands besides those that only read.
func (e *env) changes() []string {
	return slices.DeleteFunc(slices.Clone(e.calls), func(c string) bool {
		return strings.HasPrefix(c, zfs.ZfsPath) || strings.HasPrefix(c, FindPath) || strings.HasPrefix(c, samba.SmbstatusPath) || c == samba.PdbeditPath+"|-L|-v"
	})
}

func (e *env) list() List {
	e.t.Helper()
	rec := e.do(http.MethodGet, "", "")
	var l List
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil || rec.Code != http.StatusOK {
		e.t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	return l
}

func (e *env) account(name string) Account {
	e.t.Helper()
	for _, a := range e.list().Users {
		if a.Name == name {
			return a
		}
	}
	e.t.Fatalf("no account %s", name)
	return Account{}
}

func (e *env) group(name string) Group {
	e.t.Helper()
	for _, g := range e.list().Groups {
		if g.Name == name {
			return g
		}
	}
	e.t.Fatalf("no group %s", name)
	return Group{}
}

// create makes an account (users) or group (groups).
func (e *env) create(object, name string, number int) {
	e.t.Helper()
	n := ""
	if number != 0 {
		n = `,"number":` + strconv.Itoa(number)
	}
	e.ok("/"+object+"/create", `{"confirm":true,"name":"`+name+`"`+n+`}`)
}

// audits returns the audit records as "action target result [reason]".
func (e *env) audits() []string {
	var out []string
	field := func(line, key string) string {
		m := regexp.MustCompile(` ` + key + `=("[^"]*"|\S*)`).FindStringSubmatch(line)
		if m == nil {
			return ""
		}
		return strings.Trim(m[1], `"`)
	}
	for line := range strings.Lines(e.appLog.String()) {
		if strings.Contains(line, "log_type=audit") {
			out = append(out, strings.TrimSpace(field(line, "action")+" "+field(line, "target")+" "+field(line, "result")+" "+field(line, "reason")))
		}
	}
	return out
}
