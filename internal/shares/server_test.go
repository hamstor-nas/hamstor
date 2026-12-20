// SPDX-License-Identifier: AGPL-3.0-only

package shares

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/samba"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

// roles are the global settings of servers that work in another way.
var roles = []struct {
	text string
	want Problem
}{
	{"", Problem{}},
	{"security = user\npassdb backend = tdbsam", Problem{}},
	{"security = ADS", Problem{Code: ProblemRole, Detail: "security = ADS"}}, // testparm fails, too
	{"security = ADS\nrealm = EXAMPLE.TEST\nworkgroup = EXAMPLE", Problem{Code: ProblemRole, Detail: "security = ADS"}},
	{"security = DOMAIN", Problem{Code: ProblemRole, Detail: "security = DOMAIN"}},
	// Samba is a member of the domain in spite of the role.
	{"server role = standalone server\nsecurity = DOMAIN", Problem{Code: ProblemRole, Detail: "security = DOMAIN"}},
	{"server role = member server", Problem{Code: ProblemRole, Detail: "member server"}},
	{"server role = active directory domain controller", Problem{Code: ProblemRole, Detail: "active directory domain controller"}},
	{"server role = classic primary domain controller", Problem{Code: ProblemRole, Detail: "classic primary domain controller"}},
	{"domain logons = yes", Problem{Code: ProblemRole, Detail: "domain logons = yes"}},
	{"passdb backend = ldapsam:ldap://127.0.0.1", Problem{Code: ProblemPassdb}},
	{"passdb backend = smbpasswd", Problem{Code: ProblemPassdb}},
}

// The setup is refused with the reason and changes nothing; the page says it
// before.
func TestOtherServers(t *testing.T) {
	for _, r := range roles[2:] {
		t.Run(r.text, func(t *testing.T) {
			e := newEnv(t)
			e.write("smb.conf", "[global]\n"+r.text+"\n")
			if l := e.get(); l.Setup != SetupNeeded || !slices.Equal(l.Problems, []Problem{r.want}) {
				t.Errorf("%+v", l)
			}
			for _, body := range []string{`{"confirm":true}`, `{"dry_run":true}`} {
				if got := e.refused("/setup", body, CodeConflict); !slices.Equal(got.Problems, []Problem{r.want}) {
					t.Errorf("%+v", got)
				}
			}
			if files, _ := filepath.Glob(filepath.Join(e.dir, "*")); len(files) != 1 {
				t.Errorf("%v", files)
			}
		})
	}
}

// The same with the real testparm.
func TestRealRoles(t *testing.T) {
	if _, err := os.Stat(samba.TestparmPath); err != nil {
		t.Skip("testparm is not installed (package samba-common-bin)")
	}
	for _, r := range roles {
		path := filepath.Join(t.TempDir(), "smb.conf")
		if err := os.WriteFile(path, []byte("[global]\n"+r.text+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := samba.Check(t.Context(), sysexec.ExecRunner{}, path)
		if c == nil {
			t.Errorf("%q: %v", r.text, err)
			continue
		}
		got := checkBase(c)
		if got == nil {
			got = &Problem{}
		}
		if *got != r.want {
			t.Errorf("%q: %+v, want %+v", r.text, *got, r.want)
		}
	}
}

// smb.conf becomes a member of a domain after the setup: that is shown, and
// nothing is shared any more, but a share can still be deleted.
func TestDomainAfterSetup(t *testing.T) {
	e := newEnv(t).setup()
	e.ok("/create", createMedia)
	e.calls = nil
	e.write("smb.conf", strings.Replace(e.read("smb.conf"), "[global]\n", "[global]\nsecurity = DOMAIN\n", 1))
	want := []Problem{{Code: ProblemRole, Detail: "security = DOMAIN"}}
	if l := e.get(); l.Setup != SetupOK || !slices.Equal(l.Problems, want) {
		t.Errorf("%+v", l)
	}
	got := e.refused("/create", `{"confirm":true,"name":"new","dataset":"tank","access":[{"type":"user","name":"alice"}]}`, CodeConflict)
	if !slices.Equal(got.Problems, want) {
		t.Errorf("%+v", got)
	}
	e.ok("/delete", `{"confirm":true,"name":"media","confirm_name":"media"}`)
}

// "required" counts behind our line. Before it, ours would lower it.
func TestRequiredEncryption(t *testing.T) {
	const update = `{"confirm":true,"name":"media","comment":"%s","access":[{"type":"user","name":"alice"}]}`
	const required = "   server smb encrypt = required\n"
	lowered := []Problem{{Code: ProblemEncrypt}}

	// Already there at the setup: not lowered silently.
	e := newEnv(t)
	e.write("smb.conf", "[global]\n"+required)
	if l := e.get(); !slices.Equal(l.Problems, lowered) {
		t.Errorf("%+v", l.Problems)
	}
	if got := e.refused("/setup", `{"confirm":true}`, CodeConflict); !slices.Equal(got.Problems, lowered) {
		t.Errorf("%+v", got)
	}
	// The admin adds our line before it.
	e.write("smb.conf", "[global]\n"+includeLine(e.svc.conf)+"\n"+required)
	e.ok("/setup", `{"confirm":true}`)
	if l := e.get(); l.Setup != SetupOK || len(l.Problems) != 0 {
		t.Errorf("%+v", l)
	}

	e = newEnv(t).setup()
	e.ok("/create", createMedia)
	plain, line := e.read("smb.conf"), "   "+includeLine(e.svc.conf)+"\n"
	e.write("smb.conf", strings.Replace(plain, line, line+required, 1))
	if l := e.get(); l.Setup != SetupOK || len(l.Problems) != 0 {
		t.Errorf("%+v", l)
	}
	e.ok("/update", fmt.Sprintf(update, "a"))
	e.write("smb.conf", strings.Replace(plain, line, required+line, 1))
	if l := e.get(); !slices.Equal(l.Problems, lowered) {
		t.Errorf("%+v", l.Problems)
	}
	e.refused("/create", `{"confirm":true,"name":"new","dataset":"tank","access":[{"type":"user","name":"alice"}]}`, CodeConflict)
	e.ok("/update", fmt.Sprintf(update, "b")) // access can be taken away
	// Anything weaker is a setting that is replaced.
	e.write("smb.conf", strings.Replace(plain, line, line+"   server smb encrypt = off\n", 1))
	if l := e.get(); !slices.Equal(l.Problems, []Problem{{Code: ProblemSetting, Detail: "server smb encrypt"}}) {
		t.Errorf("%+v", l.Problems)
	}
}

// The password database is only used if Samba is set up by hamstor, with its
// own database.
func TestPasswordsBlocked(t *testing.T) {
	global := func(text string) func(*env) {
		return func(e *env) {
			e.write("smb.conf", strings.Replace(e.read("smb.conf"), "[global]\n", "[global]\n"+text+"\n", 1))
		}
	}
	behind := func(text string) func(*env) {
		return func(e *env) {
			line := "   " + includeLine(e.svc.conf) + "\n"
			e.write("smb.conf", strings.Replace(e.read("smb.conf"), line, line+text+"\n", 1))
		}
	}
	for name, c := range map[string]struct {
		setup   bool
		change  func(*env)
		code    string
		problem Problem
	}{
		"not installed":         {true, func(e *env) { e.svc.installed = func() bool { return false } }, CodeNotInstalled, Problem{}},
		"not set up":            {false, func(*env) {}, CodeNotSetUp, Problem{}},
		"not set up, ldapsam":   {false, global("passdb backend = ldapsam:ldap://x"), CodeConflict, Problem{Code: ProblemPassdb}},
		"not set up, domain":    {false, global("security = ADS"), CodeConflict, Problem{Code: ProblemRole, Detail: "security = ADS"}},
		"no smb.conf":           {true, func(e *env) { _ = os.Remove(e.svc.smbConf) }, CodeNotSetUp, Problem{}},
		"line removed":          {true, func(e *env) { e.write("smb.conf", debianConf) }, CodeNotSetUp, Problem{}},
		"file removed":          {true, func(e *env) { _ = os.Remove(e.svc.conf) }, CodeNotSetUp, Problem{}},
		"ldapsam before":        {true, global("passdb backend = ldapsam:ldap://x"), CodeConflict, Problem{Code: ProblemPassdb}},
		"ldapsam behind":        {true, behind("passdb backend = ldapsam:ldap://x"), CodeConflict, Problem{Code: ProblemPassdb}},
		"other tdbsam":          {true, behind("passdb backend = tdbsam:/srv/x.tdb"), CodeConflict, Problem{Code: ProblemPassdb}},
		"domain":                {true, global("security = DOMAIN"), CodeConflict, Problem{Code: ProblemRole, Detail: "security = DOMAIN"}},
		"invalid":               {true, global("nonsense = 1"), CodeInvalidConfig, Problem{}},
		"ldapsam in our file":   {true, func(e *env) { e.write("hamstor.conf", e.read("hamstor.conf")+"passdb backend = ldapsam:ldap://x\n") }, CodeConflict, Problem{Code: ProblemPassdb}},
		"set up":                {true, func(*env) {}, "", Problem{}},
		"set up, guest share":   {true, func(e *env) { e.write("smb.conf", e.read("smb.conf")+"[pub]\npath = /srv\nguest ok = yes\n") }, "", Problem{}},
		"set up, file modified": {true, func(e *env) { e.write("hamstor.conf", e.read("hamstor.conf")+"# x\n") }, "", Problem{}},
		"set up, other version": {true, func(e *env) {
			e.write("hamstor.conf", strings.Replace(e.read("hamstor.conf"), headerPrefix+"2", headerPrefix+"1", 1))
		}, "", Problem{}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			if c.setup {
				e.setup()
			}
			c.change(e)
			b := e.svc.PasswordsBlocked(t.Context())
			if b == nil {
				b = &samba.Blocked{}
			}
			if b.Code != c.code || c.problem != (Problem{}) && !slices.Equal(b.Problems, []Problem{c.problem}) {
				t.Errorf("%+v", b)
			}
		})
	}
}
