// SPDX-License-Identifier: AGPL-3.0-only

package accounts

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/sysexec"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

func TestNames(t *testing.T) {
	for name, want := range map[string]bool{"alice": true, "_a": true, "a-1_b": true, strings.Repeat("a", 32): true,
		"": false, "Alice": false, "1a": false, "-a": false, "a b": false, "a:b": false, "ä": false, "a\n": false, "a$": false, strings.Repeat("a", 33): false} {
		if ValidName(name) != want {
			t.Errorf("ValidName(%q) = %v", name, !want)
		}
	}
	for s, want := range map[string]bool{"": true, "Älice Müller-Lüdenscheidt": true, "李": true, strings.Repeat("ä", 64): true,
		strings.Repeat("a", 65): false, "a:b": false, "a,b": false, "a\nb": false, " a": false, "a\x00": false, "a\u202eb": false, "\xff": false} {
		if ValidDisplayName(s) != want {
			t.Errorf("ValidDisplayName(%q) = %v", s, !want)
		}
	}
	for text, want := range map[string][2]string{
		"Alice,,,,hamstor=0123456789abcdef": {"Alice", "0123456789abcdef"}, "Alice": {"Alice", ""},
		// Only the last field counts: users can change the others with chfn.
		"Alice,hamstor=0123456789abcdef,,,": {"Alice", ""}, "hamstor=0123456789abcdef": {"hamstor=0123456789abcdef", ""},
		"Alice,,,,hamstor=0123": {"Alice", ""}, "Alice,,,,hamstor=0123456789abcdef,x": {"Alice", ""},
	} {
		if d, id := parseComment(text); d != want[0] || id != want[1] {
			t.Errorf("parseComment(%q) = %q %q", text, d, id)
		}
	}
}

func TestCreateUser(t *testing.T) {
	e := newEnv(t)
	body := `{"name":"alice","display_name":"Älice Example"}`
	p := e.preview("/users/create", body)
	if p.Number != 10000 || p.Confirm != zfs.ConfirmSimple || len(p.Warnings) != 0 || len(p.Commands) != 1 ||
		!strings.Contains(p.Commands[0], "'Älice Example,,,,hamstor=<id>' alice") {
		t.Errorf("%+v", p)
	}
	if len(e.changes()) != 0 || len(e.audits()) != 0 {
		t.Errorf("the preview changed something: %v %v", e.changes(), e.audits())
	}
	if _, err := os.Stat(filepath.Join(e.cfg, RegistryFile)); err == nil {
		t.Error("the preview wrote the registry")
	}
	e.refused("/users/create", body, zfs.CodeConfirmationRequired)
	e.ok("/users/create", `{"confirm":true,"expected_number":10000,"name":"alice","display_name":"Älice Example"}`)

	a := e.account("alice")
	if a.Kind != KindManaged || !a.Editable || a.Adoptable || a.Reason != "" || a.UID != 10000 || a.DisplayName != "Älice Example" || len(a.Groups) != 0 {
		t.Errorf("%+v", a)
	}
	u, r := e.system().user("alice"), e.registry()
	if u.shell != NologinShell || u.mark == "" || len(r.Users) != 1 || r.Users[0] != (registryUser{"alice", 10000, u.mark}) {
		t.Errorf("%+v %+v", u, r)
	}
	if fi, _ := os.Stat(filepath.Join(e.cfg, RegistryFile)); fi.Mode() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if got := e.audits(); !slices.Equal(got, []string{"user.create alice refused confirmation_required", "user.create alice success"}) {
		t.Errorf("%q", got)
	}
	if data, _ := os.ReadFile(filepath.Join(e.cfg, RegistryFile)); strings.Contains(string(data), "null") {
		t.Errorf("%s", data)
	}
	// Its group is not listed on its own.
	if slices.ContainsFunc(e.list().Groups, func(g Group) bool { return g.Name == "alice" }) {
		t.Error("private group listed")
	}
	// No preview is valid for another number.
	e.refused("/users/create", `{"confirm":true,"expected_number":10000,"name":"bob"}`, CodePreviewOutdated)
}

func TestCreateRefused(t *testing.T) {
	e := newEnv(t)
	e.svc.names.(*localNames).names = []string{"ldapuser"}
	e.svc.names.(*localNames).numbers = []uint32{20000}
	for body, code := range map[string]string{
		`"name":"Alice"`:                         CodeInvalidName,
		`"name":"-r"`:                            CodeInvalidName,
		`"name":"a\nb"`:                          CodeInvalidName,
		`"name":"sudo"`:                          CodeReservedName,
		`"name":"hamstor-x"`:                     CodeReservedName,
		`"name":"postgres"`:                      CodeReservedName,
		`"name":"admin1"`:                        CodeNameTaken,
		`"name":"media"`:                         CodeNameTaken, // a group
		`"name":"ldapuser"`:                      CodeNameTaken,
		`"name":"x","display_name":"a,b"`:        CodeInvalidDisplay,
		`"name":"x","display_name":"a:0:0:b"`:    CodeInvalidDisplay,
		`"name":"x","display_name":"a\nroot::0"`: CodeInvalidDisplay,
		`"name":"x","number":999`:                CodeInvalidNumber,
		`"name":"x","number":0`:                  CodeInvalidNumber,
		`"name":"x","number":60000`:              CodeInvalidNumber,
		`"name":"x","number":65534`:              CodeInvalidNumber,
		`"name":"x","number":1000`:               CodeNumberTaken,
		`"name":"x","number":1500`:               CodeNumberTaken, // a GID
		`"name":"x","number":20000`:              CodeNumberTaken, // not local
		`"name":"x","number":-1`:                 "bad_request",
		`"name":"x","shell":"/bin/bash"`:         "bad_request",
	} {
		e.refused("/users/create", `{"confirm":true,`+body+`}`, code)
	}
	if e.system().user("x") != nil || len(e.registry().Users) != 0 {
		t.Error("something was created")
	}
	for _, a := range e.audits() {
		if strings.Contains(a, "Alice") || strings.Contains(a, "-r") {
			t.Errorf("an invalid name got into the log: %s", a)
		}
	}
}

// A number is not given out again by itself: not those on the list, and not
// those that own files, e.g. after the list was lost with a purge.
func TestNumbers(t *testing.T) {
	e := newEnv(t)
	e.create("users", "alice", 0)
	e.ok("/users/delete", `{"confirm":true,"confirm_name":"alice","name":"alice"}`)
	if r := e.registry(); len(r.Users) != 0 || !slices.Equal(r.Used, []usedNumber{{10000, "alice"}}) {
		t.Fatalf("%+v", r)
	}
	e.zfs["tank\tuserused@10001"] = "512"
	e.zfs["tank/a b\tgroupobjused@10002"] = "3"
	e.svc.names.(*localNames).numbers = []uint32{10003}
	e.append("group", "somegroup:x:10004:")
	if p := e.preview("/users/create", `{"name":"bob"}`); p.Number != 10005 {
		t.Errorf("number %d", p.Number)
	}
	if p := e.preview("/groups/create", `{"name":"team"}`); p.Number != 10005 {
		t.Errorf("number %d", p.Number)
	}

	// By hand only with a confirmation.
	p := e.preview("/users/create", `{"name":"bob","number":10000}`)
	if !slices.Equal(p.Warnings, []Warning{{WarnNumberUsed, "alice"}}) {
		t.Errorf("%+v", p.Warnings)
	}
	p = e.preview("/users/create", `{"name":"bob","number":10002}`)
	if !slices.Equal(p.Warnings, []Warning{{WarnNumberFiles, "tank/a b"}}) {
		t.Errorf("%+v", p.Warnings)
	}
	e.refused("/users/create", `{"confirm":true,"name":"bob","number":10000}`, CodeNumberWarning)
	e.ok("/users/create", `{"confirm":true,"number_confirmed":true,"name":"bob","number":10000}`)

	// After a purge the list is empty, but the files are still there.
	if err := os.Remove(filepath.Join(e.cfg, RegistryFile)); err != nil {
		t.Fatal(err)
	}
	e.write("passwd", basePasswd)
	e.write("group", baseGroup)
	e.zfs["tank\tuserobjused@10000"] = "7"
	if p := e.preview("/users/create", `{"name":"carol"}`); p.Number != 10004 {
		t.Errorf("number %d after a purge", p.Number)
	}
	// More used numbers in a row than one question to zfs covers.
	for n := 10000; n < 10050; n++ {
		e.zfs["tank\tuserobjused@"+number(uint32(n))] = "1"
	}
	if p := e.preview("/users/create", `{"name":"carol"}`); p.Number != 10050 {
		t.Errorf("number %d", p.Number)
	}
}

func TestNumberNotChecked(t *testing.T) {
	e := newEnv(t)
	e.datasets = append(e.datasets, "tank/locked")
	e.zfs["tank/locked"] = "-" // encrypted, without its key
	p := e.preview("/groups/create", `{"name":"team"}`)
	if p.Number != 10000 || !slices.Equal(p.Warnings, []Warning{{WarnNumberUnknown, "tank/locked"}}) {
		t.Errorf("%+v", p)
	}
	e.refused("/groups/create", `{"confirm":true,"name":"team"}`, CodeNumberWarning)

	e.zfsErr = errors.New("hangs")
	e.refused("/groups/create", `{"confirm":true,"name":"team"}`, CodeNumberCheck)
	e.refused("/groups/create", `{"confirm":true,"name":"team","number":12000}`, CodeNumberCheck)
	e.zfsOn = false // not installed: nothing to ask
	e.create("groups", "team", 0)
}

func TestUpdateUser(t *testing.T) {
	e := newEnv(t)
	e.create("users", "alice", 0)
	mark := e.system().user("alice").mark
	e.ok("/users/update", `{"confirm":true,"name":"alice","display_name":"Alice B."}`)
	if u := e.system().user("alice"); u.display != "Alice B." || u.mark != mark || !e.account("alice").Editable {
		t.Errorf("%+v", u)
	}
	e.refused("/users/update", `{"confirm":true,"name":"alice","display_name":"Alice B."}`, CodeNoChanges)
	e.refused("/users/update", `{"confirm":true,"name":"alice"}`, CodeInvalidDisplay)
	e.refused("/users/update", `{"confirm":true,"name":"admin1","display_name":"x"}`, CodeNotManaged)
	e.refused("/users/update", `{"confirm":true,"name":"root","display_name":"x"}`, CodeUserNotFound)
	e.refused("/users/update", `{"confirm":true,"name":"nobody","display_name":"x"}`, CodeUserNotFound)
	if !strings.Contains(e.appLog.String(), `old_display_name=none new_display_name="Alice B."`) {
		t.Errorf("%s", e.appLog)
	}
	e.ok("/users/update", `{"confirm":true,"name":"alice","display_name":""}`)
}

func TestDeleteUser(t *testing.T) {
	e := newEnv(t)
	e.create("users", "alice", 0)
	e.create("groups", "team", 0)
	e.ok("/groups/members", `{"confirm":true,"name":"team","add":["alice"]}`)
	e.zfs["tank\tuserobjused@10000"], e.zfs["tank\tuserused@10000"] = "301", "5000"
	e.write("mountinfo", "29 1 8:1 / / rw - ext4 /dev/x rw\n")
	e.findOut = "xx"
	p := e.preview("/users/delete", `{"name":"alice"}`)
	if p.Confirm != zfs.ConfirmTyped || p.Files == nil || p.Files.Files != 303 || !p.Files.Complete ||
		!slices.Equal(p.Files.Datasets, []DatasetFiles{{"tank", 301}}) || !slices.Equal(p.Commands, []string{"/usr/sbin/userdel alice"}) {
		t.Errorf("%+v %+v", p, p.Files)
	}
	e.refused("/users/delete", `{"confirm":true,"name":"alice"}`, zfs.CodeConfirmationRequired)
	e.refused("/users/delete", `{"confirm":true,"name":"alice","confirm_name":"alic"}`, zfs.CodeConfirmationMismatch)
	for _, name := range []string{"admin1", "missing", "root"} {
		rec := e.do(http.MethodPost, "/users/delete", `{"confirm":true,"name":"`+name+`","confirm_name":"`+name+`"}`)
		if rec.Code != http.StatusConflict && rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}

	// Somebody uses its group.
	e.replace("group", "alice:x:10000:", "alice:x:10000:admin1")
	if got := e.refused("/users/delete", `{"confirm":true,"name":"alice","confirm_name":"alice"}`, CodePrivateGroupUsed); got.Message != "admin1" {
		t.Errorf("%+v", got)
	}
	e.replace("group", "alice:x:10000:admin1", "alice:x:10000:")

	e.fail[UserdelPath] = &sysexec.CommandError{ExitCode: 8, Stderr: "userdel: user alice is currently used by process 9051"}
	rec := e.do(http.MethodPost, "/users/delete", `{"confirm":true,"name":"alice","confirm_name":"alice"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), CodeUserBusy) || !e.account("alice").Editable {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	delete(e.fail, UserdelPath)
	e.ok("/users/delete", `{"confirm":true,"name":"alice","confirm_name":"alice"}`)
	if s := e.system(); s.user("alice") != nil || s.group("alice") != nil || len(s.group("team").members) != 0 {
		t.Errorf("%+v", s)
	}
}

func TestGroups(t *testing.T) {
	e := newEnv(t)
	e.create("users", "alice", 0)
	e.create("users", "bob", 0)
	e.create("groups", "team", 0)
	if g := e.group("team"); g.GID != 10002 || g.Kind != KindManaged || !g.Editable {
		t.Errorf("%+v", g)
	}
	e.ok("/groups/members", `{"confirm":true,"name":"team","add":["alice","bob"]}`)
	if g, a := e.group("team"), e.account("alice"); !slices.Equal(g.Members, []string{"alice", "bob"}) || !slices.Equal(a.Groups, []string{"team"}) || !a.Editable {
		t.Errorf("%+v %+v", g, a)
	}
	e.ok("/groups/members", `{"confirm":true,"name":"team","remove":["bob"]}`)
	for body, code := range map[string]string{
		`"name":"team"`:                         CodeNoChanges,
		`"name":"team","add":["alice"]`:         CodePreviewOutdated,
		`"name":"team","remove":["bob"]`:        CodePreviewOutdated,
		`"name":"team","add":["bob","bob"]`:     CodePreviewOutdated,
		`"name":"team","add":["admin1"]`:        CodeNotManaged,
		`"name":"team","add":["root"]`:          CodeUserNotFound,
		`"name":"team","add":["-M"]`:            CodeInvalidName,
		`"name":"hamstor-admin","add":["bob"]`:  CodeGroupNotFound,
		`"name":"sudo","add":["bob"]`:           CodeGroupNotFound,
		`"name":"media","add":["bob"]`:          CodeNotManaged,
		`"name":"alice","add":["bob"]`:          CodeGroupNotFound, // the own group of an account
		`"name":"team","add":["bob","missing"]`: CodeUserNotFound,
	} {
		e.refused("/groups/members", `{"confirm":true,`+body+`}`, code)
	}
	p := e.preview("/groups/delete", `{"name":"team"}`)
	if !slices.Equal(p.Members, []string{"alice"}) || p.Files == nil {
		t.Errorf("%+v", p)
	}
	// The primary group of an account.
	e.append("passwd", "carol:x:1001:10002::/home/carol:/bin/bash")
	if got := e.refused("/groups/delete", `{"confirm":true,"name":"team","confirm_name":"team"}`, CodeGroupIsPrimary); got.Message != "carol" {
		t.Errorf("%+v", got)
	}
	e.edit("passwd", "carol", func([]string) []string { return nil })
	e.ok("/groups/delete", `{"confirm":true,"name":"team","confirm_name":"team"}`)
	if r := e.registry(); len(r.Groups) != 0 || r.Used[len(r.Used)-1] != (usedNumber{10002, "team"}) {
		t.Errorf("%+v", r)
	}
	e.refused("/groups/delete", `{"confirm":true,"name":"media","confirm_name":"media"}`, CodeNotManaged)
	got := strings.Join(e.audits(), "\n")
	for _, want := range []string{"group.create team success", "group.member.add team success", "group.member.remove team success", "group.delete team success"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}

// The second of three changes fails: the answer and the log say what was done.
func TestMembersPartly(t *testing.T) {
	e := newEnv(t)
	e.create("users", "alice", 0)
	e.create("users", "bob", 0)
	e.create("groups", "team", 0)
	e.ok("/groups/members", `{"confirm":true,"name":"team","add":["alice"]}`)
	done := false
	e.svc.runner = runnerFunc(func(path string, args []string) error {
		if done {
			return &sysexec.CommandError{Command: path, ExitCode: 1, Stderr: "gpasswd: cannot lock /etc/group; try again later.", Err: errors.New("x")}
		}
		done = true
		_, err := e.Run(t.Context(), path, args...)
		return err
	})
	rec := e.do(http.MethodPost, "/groups/members", `{"confirm":true,"name":"team","remove":["alice"],"add":["bob"]}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), CodeLocked) || !strings.Contains(rec.Body.String(), `"applied":["alice"]`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if a := e.audits(); a[len(a)-2] != "group.member.remove team success" || !strings.HasPrefix(a[len(a)-1], "group.member.add team error") {
		t.Errorf("%q", a)
	}
}

// Who hamstor does not touch, although it created them or they look like it.
func TestRecognition(t *testing.T) {
	mark := func(e *env) string { return e.system().user("alice").mark }
	for name, c := range map[string]struct {
		change    func(*env)
		kind      string
		reason    string
		adoptable bool
	}{
		"as created":        {func(*env) {}, KindManaged, "", false},
		"in the admin list": {func(e *env) { e.replace("group", "989:admin1", "989:admin1,alice") }, KindManaged, ReasonAdmin, false},
		"admin by GID":      {func(e *env) { e.append("group", "other:x:989:alice") }, KindManaged, ReasonAdmin, false},
		"in sudo":           {func(e *env) { e.replace("group", "sudo:x:27:admin1", "sudo:x:27:alice") }, KindManaged, ReasonSystemGroup, false},
		"in another group":  {func(e *env) { e.replace("group", "media:x:1500:admin1", "media:x:1500:alice") }, KindManaged, ReasonSystemGroup, false},
		"shell changed": {func(e *env) {
			e.edit("passwd", "alice", func(f []string) []string { f[6] = "/bin/bash"; return f })
		}, KindManaged, ReasonShell, false},
		"primary group changed": {func(e *env) {
			e.edit("passwd", "alice", func(f []string) []string { f[3] = "27"; return f })
		}, KindManaged, ReasonPrimaryGroup, false},
		"primary group is the admin group": {func(e *env) {
			e.edit("passwd", "alice", func(f []string) []string { f[3] = "989"; return f })
		}, KindManaged, ReasonAdmin, false},
		"shared UID": {func(e *env) { e.append("passwd", "eve:x:10000:1000::/home/eve:/bin/bash") }, KindManaged, ReasonNumber, false},
		"signed in":  {func(e *env) { e.user = "alice" }, KindManaged, ReasonOwnAccount, false},
		"mark lost": {func(e *env) {
			e.edit("passwd", "alice", func(f []string) []string { f[4] = "Alice"; return f })
		}, KindUnconfirmed, "", true},
		"mark of another": {func(e *env) { e.replace("passwd", mark(e), "ffffffffffffffff") }, KindUnconfirmed, "", true},
		"list lost":       {func(e *env) { _ = os.Remove(filepath.Join(e.cfg, RegistryFile)) }, KindUnconfirmed, "", true},
		"list lost, now an admin": {func(e *env) {
			_ = os.Remove(filepath.Join(e.cfg, RegistryFile))
			e.replace("group", "989:admin1", "989:admin1,alice")
		}, KindUnconfirmed, ReasonAdmin, false},
		// Deleted on the command line and made again by hand: the number is
		// another one, and there is no mark.
		"made again": {func(e *env) {
			e.edit("passwd", "alice", func([]string) []string { return nil })
			e.edit("group", "alice", func([]string) []string { return nil })
			e.append("passwd", "alice:x:1001:1001:Alice:/home/alice:/usr/sbin/nologin")
			e.append("group", "alice:x:1001:")
		}, KindOther, "", false},
		"list damaged": {func(e *env) {
			_ = os.WriteFile(filepath.Join(e.cfg, RegistryFile), []byte("{broken"), 0o600)
		}, KindUnconfirmed, ReasonRegistry, false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.create("users", "alice", 0)
			c.change(e)
			a := e.account("alice")
			if a.Kind != c.kind || a.Reason != c.reason || a.Adoptable != c.adoptable || a.Editable != (c.kind == KindManaged && c.reason == "") {
				t.Errorf("%+v", a)
			}
			if a.Editable {
				return
			}
			want := CodeNotManaged
			if c.reason == ReasonRegistry {
				want = CodeRegistryRead
			}
			e.refused("/users/delete", `{"confirm":true,"name":"alice","confirm_name":"alice"}`, want)
			e.refused("/users/update", `{"confirm":true,"name":"alice","display_name":"x"}`, want)
			if !a.Adoptable && want == CodeNotManaged {
				e.refused("/users/adopt", `{"confirm":true,"name":"alice"}`, CodeNotAdoptable)
			}
		})
	}
}

func TestOthersAreNotListedAsOurs(t *testing.T) {
	l := newEnv(t).list()
	if len(l.Users) != 1 || l.Users[0].Name != "admin1" || l.Users[0].Kind != KindOther || l.Users[0].Reason != ReasonAdmin || l.Users[0].Editable || l.Users[0].Adoptable {
		t.Errorf("%+v", l.Users)
	}
	if len(l.Groups) != 1 || l.Groups[0].Name != "media" || l.Groups[0].Kind != KindOther || l.Groups[0].Editable || !l.Groups[0].Adoptable {
		t.Errorf("%+v", l.Groups)
	}
}

func TestDamagedRegistryStays(t *testing.T) {
	e := newEnv(t)
	path := filepath.Join(e.cfg, RegistryFile)
	for _, text := range []string{"{broken", `{"version":2}`, `{"version":1,"more":1}`} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if l := e.list(); l.Error != CodeRegistryRead || len(l.Users) == 0 {
			t.Errorf("%+v", l)
		}
		e.refused("/users/create", `{"confirm":true,"name":"alice"}`, CodeRegistryRead)
		if data, _ := os.ReadFile(path); string(data) != text {
			t.Errorf("the file was replaced by %s", data)
		}
	}
}

// After a purge: groups first, because an account in a group that is not from
// hamstor cannot be taken over.
func TestAdopt(t *testing.T) {
	e := newEnv(t)
	e.create("users", "alice", 0)
	e.create("users", "bob", 0)
	e.create("groups", "team", 0)
	e.ok("/groups/members", `{"confirm":true,"name":"team","add":["alice"]}`)
	if err := os.Remove(filepath.Join(e.cfg, RegistryFile)); err != nil {
		t.Fatal(err)
	}
	if got := e.refused("/users/adopt", `{"confirm":true,"name":"alice"}`, CodeNotAdoptable); got.Reason != ReasonSystemGroup || got.Message != "team" {
		t.Errorf("%+v", got)
	}
	e.ok("/groups/adopt", `{"confirm":true,"name":"team"}`)
	before := len(e.changes())
	e.ok("/users/adopt", `{"confirm":true,"name":"alice"}`)
	if len(e.changes()) != before || !e.account("alice").Editable || !e.group("team").Editable {
		t.Errorf("%v %+v", e.changes()[before:], e.account("alice"))
	}
	// Without its mark it gets a new one.
	e.edit("passwd", "bob", func(f []string) []string { f[4] = "Bob"; return f })
	if e.account("bob").Kind != KindOther { // neither mark nor entry
		t.Errorf("%+v", e.account("bob"))
	}
	e.refused("/users/adopt", `{"confirm":true,"name":"bob"}`, CodeNotAdoptable)
	e.edit("passwd", "alice", func(f []string) []string { f[4] = "Alice"; return f })
	e.ok("/users/adopt", `{"confirm":true,"name":"alice"}`)
	if a := e.account("alice"); !a.Editable || a.DisplayName != "Alice" {
		t.Errorf("%+v", a)
	}
	for _, name := range []string{"admin1", "root", "missing"} {
		rec := e.do(http.MethodPost, "/users/adopt", `{"confirm":true,"name":"`+name+`"}`)
		if rec.Code < 400 {
			t.Errorf("%s: %s", name, rec.Body)
		}
	}
	// Primary groups and login groups never.
	e.append("group", "staff2:x:1600:")
	e.append("passwd", "dave:x:1002:1600::/home/dave:/bin/bash")
	if got := e.refused("/groups/adopt", `{"confirm":true,"name":"staff2"}`, CodeNotAdoptable); got.Reason != ReasonPrimaryUse {
		t.Errorf("%+v", got)
	}
}

// auth.admin_group can name any group: it is never one of hamstor then.
func TestConfiguredAdminGroup(t *testing.T) {
	e := newEnv(t)
	e.create("users", "alice", 0)
	e.create("groups", "team", 0)
	e.ok("/groups/members", `{"confirm":true,"name":"team","add":["alice"]}`)
	e.svc.AdminGroup = "team"
	if g := e.group("team"); g.Editable || g.Reason != ReasonAdmin {
		t.Errorf("%+v", g)
	}
	if a := e.account("alice"); a.Editable || a.Reason != ReasonAdmin {
		t.Errorf("%+v", a)
	}
	e.refused("/groups/members", `{"confirm":true,"name":"team","remove":["alice"]}`, CodeNotManaged)
	e.refused("/users/create", `{"confirm":true,"name":"hamstor-admin"}`, CodeReservedName)
}

// A failed or useless command leaves no entry behind; what counts is the
// account, not the exit code.
func TestCommandResults(t *testing.T) {
	e := newEnv(t)
	for exit, want := range map[int]string{1: CodeLocked, 4: CodeNumberTaken, 9: CodeNameTaken, 19: CodeCommandFailed} {
		e.fail[UseraddPath] = &sysexec.CommandError{ExitCode: exit, Stderr: "useradd: cannot lock /etc/passwd; try again later."}
		rec := e.do(http.MethodPost, "/users/create", `{"confirm":true,"name":"alice"}`)
		if !strings.Contains(rec.Body.String(), `"`+want+`"`) {
			t.Errorf("exit code %d: %s", exit, rec.Body)
		}
	}
	delete(e.fail, UseraddPath)
	e.idle[UseraddPath] = true
	if rec := e.do(http.MethodPost, "/users/create", `{"confirm":true,"name":"alice"}`); rec.Code != http.StatusInternalServerError {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if r := e.registry(); len(r.Users) != 0 || len(r.Used) != 0 {
		t.Errorf("%+v", r)
	}
	// It did its job and failed afterwards.
	e.svc.runner = runnerFunc(func(path string, args []string) error {
		delete(e.idle, UseraddPath)
		_, _ = e.Run(t.Context(), path, args...)
		if path == zfs.ZfsPath {
			return nil
		}
		return &sysexec.CommandError{Command: path, ExitCode: 12, Err: errors.New("x")}
	})
	e.zfsOn = false
	e.create("users", "alice", 0)
}

func TestOneChangeAtATime(t *testing.T) {
	e := newEnv(t)
	e.svc.lock.Lock()
	e.refused("/users/create", `{"confirm":true,"name":"alice"}`, zfs.CodeActionInProgress)
	e.svc.lock.Unlock()
	e.create("users", "alice", 0)
}

func TestRequests(t *testing.T) {
	e := newEnv(t)
	if rec := e.do(http.MethodPost, "/users/password", `{}`); rec.Code != http.StatusNotFound {
		t.Errorf("%d", rec.Code)
	}
	if rec := e.do(http.MethodPost, "/users/create", ""); rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("%d", rec.Code)
	}
}

func TestMarked(t *testing.T) {
	e := newEnv(t)
	e.create("users", "alice", 0)
	for name, want := range map[string]bool{"alice": true, "admin1": false, "missing": false} {
		if got, err := marked(e.etc, name); got != want || err != nil {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	e.write("passwd", "") // unreadable or damaged: an error, so that nobody gets in
	if _, err := marked(e.etc, "alice"); err == nil {
		t.Error("no error")
	}
	if _, err := marked(t.TempDir(), "alice"); err == nil {
		t.Error("no error")
	}
}
