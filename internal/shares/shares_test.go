// SPDX-License-Identifier: AGPL-3.0-only

package shares

import (
	"errors"
	"flag"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/accounts"
	"github.com/hamstor-nas/hamstor/internal/samba"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

var update = flag.Bool("update", false, "write the golden files")

var golden = []Share{
	{Name: "photos", Dataset: "tank/photos", Path: "/tank/photos", Comment: "Ännes & Bens Fotos", ReadOnly: true,
		Access: []Access{{TypeGroup, "family", true}, {TypeUser, "alice", false}}},
	{Name: "media", Dataset: "tank/media", Path: "/tank/media",
		Access: []Access{{TypeUser, "bob", true}, {TypeGroup, "family", true}, {TypeUser, "alice", false}}},
}

func TestGoldenFile(t *testing.T) {
	const file = "testdata/hamstor.conf"
	got := render(golden)
	if *update {
		if err := os.WriteFile(file, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil || string(got) != string(want) {
		t.Errorf("differs from %s (%v); check it and run with -update:\n%s", file, err, got)
	}
	shares, state, err := readConf(file)
	if err != nil || state != fileOK || len(shares) != 2 || shares[1].Comment != golden[0].Comment || !shares[1].Access[1].Write {
		t.Errorf("%v %v %+v", state, err, shares)
	}
}

// Samba itself must read the generated file as it is meant, also under
// Debian's smb.conf and one that changes the defaults of all shares.
func TestRealTestparm(t *testing.T) {
	if _, err := os.Stat(samba.TestparmPath); err != nil {
		t.Skip("testparm is not installed (package samba-common-bin)")
	}
	hostile := strings.Replace(debianConf, "[global]\n", "[global]\n   write list = eve\n   admin users = eve\n   force user = root\n   guest ok = yes\n   wide links = yes\n   read only = no\n   valid users = eve\n", 1)
	for name, text := range map[string]string{"debian": debianConf, "hostile defaults": hostile} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			conf, smb := filepath.Join(dir, "hamstor.conf"), filepath.Join(dir, "smb.conf")
			c := scanSmbConf([]byte(text), conf)
			for path, data := range map[string]string{conf: string(render(golden)), smb: c.withInclude(conf)} {
				if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			eff, err := samba.Check(t.Context(), sysexec.ExecRunner{}, smb)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range verify(eff, golden) {
				t.Errorf("%+v", p)
			}
			if f := foreign(eff, golden); len(f) != 0 {
				t.Errorf("%+v", f)
			}
		})
	}
}

func TestNames(t *testing.T) {
	for name, want := range map[string]bool{"media": true, "a-b_1": true, strings.Repeat("a", 32): true, "": false, "Media": false, "a b": false,
		"-a": false, "a$": false, "a]": false, "ä": false, "a\n": false, strings.Repeat("a", 33): false} {
		if ValidName(name) != want {
			t.Errorf("%q", name)
		}
	}
	for c, want := range map[string]bool{"": true, "Anna's films & more (2026)": true, "Größe": true, "a%U": false, `a\`: false, `"a"`: false, "a\nb": false, " a": false, "a;b": false, strings.Repeat("ä", 65): false} {
		if ValidComment(c) != want {
			t.Errorf("%q", c)
		}
	}
	for p, want := range map[string]bool{"/tank/media": true, "/srv/x": true, "/home/a": true, "/opt": true, "/etc/hamstor/x": false, "/var/lib/hamstor/x": false, "/var/log": false, "/": false, "/etc": false, "/etcetera": true, "/usr": false} {
		if got := validPath(p) && !systemPath(p); got != want {
			t.Errorf("%q: %v", p, got)
		}
	}
	for _, p := range []string{"", "tank", "/a/../b", "/a/./b", "/a//b", "/a b", "/a%U", "/a/", "/a\nb"} {
		if validPath(p) {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestSmbConf(t *testing.T) {
	const conf = "/etc/samba/hamstor.conf"
	for name, c := range map[string]struct {
		text, manual string
		included     bool
	}{
		"debian":              {debianConf, "", false},
		"no sections":         {"workgroup = A\n", ManualGlobal, false},
		"no global":           {"[media]\npath = /x\n", ManualGlobal, false},
		"two globals":         {"[global]\n[x]\npath = /x\n[global]\n", ManualGlobal, false},
		"before the global":   {"workgroup = A\n[global]\n", ManualGlobal, false},
		"registry":            {"[global]\ninclude = registry\n", ManualInclude, false},
		"registry backend":    {"[global]\nConfig  Backend = registry\n", ManualInclude, false},
		"other file":          {"[global]\nconfig file = /x\n", ManualInclude, false},
		"windows line ends":   {"[global]\r\n", ManualEncoding, false},
		"odd comment":         {"[global]\n# a \\\nworkgroup = A\n", ManualEncoding, false},
		"included":            {"[global]\n   Include = /etc/samba/hamstor.conf\n", "", true},
		"included, quoted":    {"[global]\ninclude=\"/etc/samba/hamstor.conf\"\n", "", true},
		"commented":           {"[global]\n; include = /etc/samba/hamstor.conf\n", "", false},
		"included in a share": {"[global]\n[x]\ninclude = /etc/samba/hamstor.conf\n", "", false},
	} {
		got := scanSmbConf([]byte(c.text), conf)
		if got.manual != c.manual || got.included != c.included {
			t.Errorf("%s: %q %v", name, got.manual, got.included)
		}
	}
	// One line more, at the end of the global settings; nothing else.
	c := scanSmbConf([]byte(debianConf), conf)
	got := c.withInclude(conf)
	line := "   include = /etc/samba/hamstor.conf\n"
	if strings.Replace(got, line, "", 1) != debianConf || !strings.Contains(got, "usershare allow guests = yes\n"+line+"\n#=====") {
		t.Errorf("%s", got)
	}
	// Behind a continued line, and without a line break at the end.
	c = scanSmbConf([]byte("[global]\n a = b \\\n  c"), conf)
	if got := c.withInclude(conf); got != "[global]\n a = b \\\n  c\n"+line {
		t.Errorf("%q", got)
	}
	c = scanSmbConf([]byte(got), conf)
	if c.replaceInclude(conf, "") != debianConf || !strings.Contains(c.replaceInclude(conf, "/x"), "\ninclude = /x\n") {
		t.Errorf("%q", c.replaceInclude(conf, ""))
	}
}

func TestSetup(t *testing.T) {
	e := newEnv(t)
	l := e.get()
	if l.Setup != SetupNeeded || !l.Installed || l.Service == nil || !l.Service.Running {
		t.Errorf("%+v", l)
	}
	const create = `{"confirm":true,"name":"media","dataset":"tank/media","access":[{"type":"user","name":"alice"}]}`
	e.refused("/create", create, CodeNotSetUp)
	p := e.preview("/setup", `{"name":""}`)
	if p.Line != includeLine(e.svc.conf) || !strings.HasSuffix(p.Backup, "smb.conf.hamstor-20261214-200000") || !strings.Contains(p.Config, "server min protocol = SMB3_00") ||
		!slices.Equal(p.Commands, []string{"/usr/bin/systemctl restart smbd.service", "/usr/bin/systemctl try-restart nmbd.service"}) {
		t.Errorf("%+v", p)
	}
	if e.read("smb.conf") != debianConf || len(e.changes()) != 0 {
		t.Error("the preview changed something")
	}
	e.refused("/setup", `{}`, "confirmation_required")
	e.ok("/setup", `{"confirm":true}`)
	if e.read("smb.conf.hamstor-20261214-200000") != debianConf || strings.Count(e.read("smb.conf"), "include =") != 1 {
		t.Errorf("%s", e.read("smb.conf"))
	}
	if l := e.get(); l.Setup != SetupOK || len(l.Problems) != 0 || len(l.Others) != 0 {
		t.Errorf("%+v", l)
	}
	e.refused("/setup", `{"confirm":true}`, CodeNothingToDo)

	// Another version wrote the file: again, but no second line.
	e.write("hamstor.conf", strings.Replace(e.read("hamstor.conf"), headerPrefix+"2", headerPrefix+"0001", 1))
	e.write("hamstor.conf", strings.Replace(e.read("hamstor.conf"), headerPrefix+"0001", headerPrefix+"1", 1))
	if l := e.get(); l.Setup != SetupNeeded {
		t.Errorf("%+v", l)
	}
	e.ok("/setup", `{"confirm":true}`)
	if strings.Count(e.read("smb.conf"), "include =") != 1 {
		t.Errorf("%s", e.read("smb.conf"))
	}
}

func TestSetupRefused(t *testing.T) {
	for name, c := range map[string]struct {
		change  func(*env)
		code    string
		problem Problem
	}{
		"not installed": {func(e *env) { e.svc.installed = func() bool { return false } }, CodeNotInstalled, Problem{}},
		"link": {func(e *env) {
			_ = os.Rename(e.svc.smbConf, e.svc.smbConf+".real")
			_ = os.Symlink(e.svc.smbConf+".real", e.svc.smbConf)
		}, CodeManual, Problem{}},
		"invalid before":    {func(e *env) { e.write("smb.conf", "[global]\nnonsense = 1\n") }, CodeInvalidConfig, Problem{}},
		"guests":            {func(e *env) { e.write("smb.conf", debianConf+"[pub]\npath = /srv/pub\nguest ok = yes\n") }, CodeConflict, Problem{Code: ProblemGuest, Detail: "pub"}},
		"homes switched on": {func(e *env) { e.write("smb.conf", debianConf+"[homes]\navailable = yes\n") }, CodeConflict, Problem{Code: ProblemSetting, Detail: "[homes]"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			c.change(e)
			got := e.refused("/setup", `{"confirm":true}`, c.code)
			if c.problem != (Problem{}) && !slices.Equal(got.Problems, []Problem{c.problem}) {
				t.Errorf("%+v", got.Problems)
			}
			if files, _ := filepath.Glob(e.svc.smbConf + ".hamstor-*"); len(files) != 0 {
				t.Errorf("%v", files)
			}
		})
	}
	// The admin has added the line; now it works without touching smb.conf.
	e := newEnv(t)
	text := "[global]\r\ninclude = " + e.svc.conf + "\r\n"
	e.write("smb.conf", text)
	if l := e.get(); l.Setup != SetupNeeded {
		t.Errorf("%+v", l)
	}
	e.ok("/setup", `{"confirm":true}`)
	if e.read("smb.conf") != text {
		t.Error("smb.conf was changed")
	}
}

const createMedia = `{"confirm":true,"name":"media","dataset":"tank/media","comment":"Films","access":[{"type":"group","name":"family","write":true},{"type":"user","name":"alice"}]}`

func TestCreate(t *testing.T) {
	e := newEnv(t).setup()
	p := e.preview("/create", createMedia)
	for _, want := range []string{"[media]", "\tpath = /tank/media\n", "\tvalid users = alice, +family\n", "\tread list = alice\n", "\twrite list = +family\n", "\tguest ok = no\n"} {
		if !strings.Contains(p.Config, want) {
			t.Errorf("no %q in\n%s", want, p.Config)
		}
	}
	if len(e.changes()) != 0 || strings.Contains(e.read("hamstor.conf"), "[media]") {
		t.Error("the preview changed something")
	}
	e.ok("/create", createMedia)
	if !slices.Equal(e.changes(), []string{"/usr/bin/smbcontrol|smbd|reload-config"}) {
		t.Errorf("%v", e.changes())
	}
	l := e.get()
	if len(l.Shares) != 1 || l.Shares[0].Dataset != "tank/media" || !l.Shares[0].Mounted || l.Shares[0].Connections != 1 || len(l.Shares[0].Missing) != 0 || len(l.Problems) != 0 {
		t.Errorf("%+v", l)
	}
	if fi, _ := os.Stat(e.svc.conf); fi.Mode() != 0o644 {
		t.Errorf("%v", fi.Mode())
	}
	if !strings.Contains(e.log.String(), "action=share.create target=media dataset=tank/media result=success") || !strings.Contains(e.log.String(), "new_write=group:family") {
		t.Errorf("%s", e.log)
	}
	reasons := map[string]string{}
	for _, x := range l.Targets {
		reasons[x.Dataset] = x.Reason
	}
	for ds, want := range map[string]string{"tank": "", "tank/media": ReasonShared, "tank/locked": ReasonKey, "tank/off": ReasonNotMounted, "tank/a b": ReasonPath, "rpool/root": ReasonProtected, "rpool/log": ReasonProtected} {
		if reasons[ds] != want {
			t.Errorf("%s: %q", ds, reasons[ds])
		}
	}

	with := func(field string) string {
		return `{"confirm":true,"name":"new","dataset":"tank","access":[{"type":"user","name":"alice"}],` + field + `}`
	}
	for body, code := range map[string]string{
		createMedia:                            CodeNameTaken,
		with(`"name":"Media"`):                 CodeInvalidName,
		with(`"name":"homes"`):                 CodeReservedName,
		with(`"name":"global"`):                CodeReservedName,
		with(`"name":"print$"`):                CodeInvalidName,
		with(`"name":"a]\n[b"`):                CodeInvalidName,
		with(`"comment":"a\n guest ok = yes"`): CodeInvalidComment,
		with(`"access":[]`):                    CodeInvalidAccess,
		with(`"access":[{"type":"user","name":"alice"},{"type":"user","name":"alice","write":true}]`): CodeInvalidAccess,
		with(`"access":[{"type":"netgroup","name":"alice"}]`):                                         CodeInvalidAccess,
		with(`"access":[{"type":"user","name":"a, root"}]`):                                           CodeInvalidAccess,
		with(`"access":[{"type":"user","name":"admin1"}]`):                                            CodeUnknownAccess,
		with(`"access":[{"type":"group","name":"media"}]`):                                            CodeUnknownAccess,
		with(`"access":[{"type":"group","name":"alice"}]`):                                            CodeUnknownAccess,
		with(`"dataset":"tank/media"`):                                                                CodeNotShareable,
		with(`"dataset":"tank/locked"`):                                                               CodeNotShareable,
		with(`"dataset":"rpool/root"`):                                                                CodeNotShareable,
		with(`"dataset":"/tank"`):                                                                     CodeDatasetNotFound,
		with(`"path":"/etc"`):                                                                         "bad_request",
	} {
		e.refused("/create", body, code)
	}
	// A share of smb.conf with that name, also if it was added later.
	e.write("smb.conf", e.read("smb.conf")+"[NEW]\npath = /x\n")
	e.refused("/create", with(`"comment":""`), CodeNameTaken)
}

func TestUpdate(t *testing.T) {
	e := newEnv(t).setup()
	e.ok("/create", createMedia)
	e.calls = nil
	body := `{"confirm":true,"name":"media","comment":"Films","read_only":true,"access":[{"type":"group","name":"family","write":true},{"type":"user","name":"alice"}]}`
	e.ok("/update", body)
	conf := e.read("hamstor.conf")
	if !strings.Contains(conf, "\tread list = alice, +family\n\twrite list =\n") || !strings.Contains(conf, `"name":"family","write":true`) {
		t.Errorf("%s", conf)
	}
	if !slices.Equal(e.changes(), []string{"/usr/bin/smbcontrol|smbd|reload-config", "/usr/bin/smbcontrol|smbd|close-denied-share|media"}) {
		t.Errorf("%v", e.changes())
	}
	e.refused("/update", body, CodeNoChanges)
	e.refused("/update", strings.Replace(body, `"media"`, `"other"`, 1), CodeShareNotFound)
	// The dataset cannot be changed.
	e.refused("/update", strings.Replace(body, `"comment"`, `"dataset":"tank","comment"`, 1), CodeInvalidName)

	// Samba does not run, or does not answer: the file is right, and the
	// answer says so.
	e.down = true
	if rec := e.ok("/update", strings.Replace(body, "Films", "a", 1)); !strings.Contains(rec.Body.String(), WarnNotRunning) {
		t.Errorf("%s", rec.Body)
	}
	e.down = false
	e.fail[samba.SmbcontrolPath] = errors.New("x")
	if rec := e.ok("/update", strings.Replace(body, "Films", "b", 1)); !strings.Contains(rec.Body.String(), WarnReload) {
		t.Errorf("%s", rec.Body)
	}
}

func TestDelete(t *testing.T) {
	e := newEnv(t).setup()
	e.ok("/create", createMedia)
	e.calls = nil
	e.refused("/delete", `{"confirm":true,"name":"media"}`, "confirmation_required")
	e.refused("/delete", `{"confirm":true,"name":"media","confirm_name":"medi"}`, "confirmation_mismatch")
	// Access can be taken away also if smb.conf has changed in the meantime.
	e.write("smb.conf", e.read("smb.conf")+"[pub]\npath = /srv/pub\nguest ok = yes\n[global]\nsmb ports = 139 445\n")
	l := e.get()
	if !slices.Contains(l.Problems, Problem{Code: ProblemGuest, Detail: "pub"}) || !slices.Contains(l.Problems, Problem{Code: ProblemSetting, Detail: "smb ports"}) || len(l.Others) != 1 || !l.Others[0].Guest {
		t.Errorf("%+v", l)
	}
	e.refused("/create", `{"confirm":true,"name":"new","dataset":"tank","access":[{"type":"user","name":"alice"}]}`, CodeConflict)
	e.ok("/delete", `{"confirm":true,"name":"media","confirm_name":"media"}`)
	if strings.Contains(e.read("hamstor.conf"), "media") || !slices.Equal(e.changes(), []string{"/usr/bin/smbcontrol|smbd|reload-config", "/usr/bin/smbcontrol|smbd|close-share|media"}) {
		t.Errorf("%v", e.changes())
	}
}

// Somebody has edited the file: it is shown, but not written.
func TestModifiedFile(t *testing.T) {
	for name, change := range map[string]func(string) string{
		"line added":  func(s string) string { return strings.Replace(s, "\tguest ok = no", "\tguest ok = yes", 1) },
		"share added": func(s string) string { return s + "[x]\npath = /x\n" },
		"broken list": func(s string) string { return strings.Replace(s, `"dataset"`, `"dateset"`, 1) },
		"no access":   func(s string) string { return strings.Replace(s, `"access":[`, `"access":[],"x":[`, 1) },
		"empty":       func(string) string { return "" },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t).setup()
			e.ok("/create", createMedia)
			e.write("hamstor.conf", change(e.read("hamstor.conf")))
			e.calls = nil
			if l := e.get(); l.Setup != SetupModified {
				t.Errorf("%+v", l)
			}
			e.refused("/delete", `{"confirm":true,"name":"media","confirm_name":"media"}`, CodeModified)
			e.refused("/setup", `{"confirm":true}`, CodeModified)
		})
	}
}

// For the other modules: which datasets and accounts are used. If the list
// cannot be read, they must get an error.
func TestUsing(t *testing.T) {
	e := newEnv(t).setup()
	e.ok("/create", createMedia)
	list, err := e.svc.Shares()
	if err != nil || len(list) != 1 || list[0].Dataset != "tank/media" || list[0].Path != "/tank/media" {
		t.Errorf("%v %v", list, err)
	}
	for _, c := range []struct {
		kind, name string
		want       int
	}{{"user", "alice", 1}, {"group", "alice", 0}, {"", "family", 1}, {"", "bob", 0}} {
		if got, err := e.svc.Using(c.kind, c.name); err != nil || len(got) != c.want {
			t.Errorf("%v: %v %v", c, got, err)
		}
	}
	e.write("hamstor.conf", "x")
	if _, err := e.svc.Shares(); err == nil {
		t.Error("no error")
	}
	if _, err := e.svc.Using("", "alice"); err == nil {
		t.Error("no error")
	}
}

func TestMissingPeople(t *testing.T) {
	e := newEnv(t).setup()
	e.ok("/create", createMedia)
	e.list.Users = nil
	if l := e.get(); len(l.Shares[0].Missing) != 1 || l.Shares[0].Missing[0].Name != "alice" {
		t.Errorf("%+v", l.Shares)
	}
	e.list.Error = accounts.CodeRegistryRead
	e.refused("/update", `{"confirm":true,"name":"media","access":[{"type":"group","name":"family"}]}`, CodeInternal)
	if l := e.get(); len(l.Shares[0].Missing) != 0 || l.Error != accounts.CodeRegistryRead {
		t.Errorf("%+v", l)
	}
}

func TestRoot(t *testing.T) {
	dir := t.TempDir()
	gid := uint32(os.Getgid())
	who := people{
		users:  map[string]accounts.Account{"alice": {Name: "alice", UID: 10000, Groups: []string{"family"}}, "bob": {Name: "bob", UID: 10002}},
		groups: map[string]accounts.Group{"family": {Name: "family", GID: gid}},
	}
	sh := Share{Path: dir, Access: []Access{{TypeGroup, "family", true}, {TypeUser, "alice", true}, {TypeUser, "bob", false}}}
	names := func(r *Root) (out []string) {
		for _, a := range r.Blocked {
			out = append(out, a.Name)
		}
		return out
	}
	for mode, want := range map[os.FileMode][]string{0o755: {"family", "alice"}, 0o775: nil, 0o770: {"bob"}, 0o700: {"family", "alice", "bob"}} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		r, err := readRoot(sh, who)
		if err != nil {
			t.Fatal(err)
		}
		// The directories above belong to the test.
		if up, _ := statDir(filepath.Dir(dir)); up.Mode&0o011 != 0o011 {
			t.Skip("the temporary directory is private")
		}
		if got := names(r); !slices.Equal(got, want) {
			t.Errorf("%o: %v, want %v", mode, got, want)
		}
	}
	sh = Share{Path: dir, Access: []Access{{TypeGroup, "family", true}}}
	if r, err := readRoot(sh, who); err != nil || len(r.Blocked) == 1 && len(r.Commands) != 2 {
		t.Errorf("%+v %v", r, err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[int]string{1: "chmod 2770 " + dir, 2: "chmod 2775 " + dir} {
		sh.Access = []Access{{TypeGroup, "family", true}, {TypeUser, "bob", false}}[:n]
		if r, err := readRoot(sh, who); err != nil || len(r.Commands) != 2 || r.Commands[0] != "chown root:family "+dir || r.Commands[1] != want {
			t.Errorf("%+v %v", r, err)
		}
	}
	sh.ReadOnly = true
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if r, err := readRoot(sh, who); err != nil || len(r.Blocked) != 0 {
		t.Errorf("%+v %v", r, err)
	}
	link := filepath.Join(t.TempDir(), "l")
	_ = os.Symlink(dir, link)
	if _, err := readRoot(Share{Path: link}, who); err == nil {
		t.Error("a link was followed")
	}
}

func TestLocks(t *testing.T) {
	e := newEnv(t).setup()
	e.svc.LockPool = func(string) (func(), bool) { return nil, false }
	e.refused("/create", createMedia, "action_in_progress")
	e.svc.Lock = func() (func(), bool) { return nil, false }
	e.refused("/delete", `{"confirm":true,"name":"media","confirm_name":"media"}`, "action_in_progress")
	if rec := e.do(http.MethodPost, "/rename", `{}`); rec.Code != http.StatusNotFound {
		t.Errorf("%d", rec.Code)
	}
}
