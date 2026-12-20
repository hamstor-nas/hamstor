// SPDX-License-Identifier: AGPL-3.0-only

package accounts

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/samba"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

const smbPassword = "correct-horse-ä€"

func newSMBEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.blocked = nil
	e.create("users", "alice", 0)
	return e
}

func (e *env) setSMB(name string) {
	e.t.Helper()
	e.ok("/users/smb-password", `{"confirm":true,"name":"`+name+`","password":"`+smbPassword+`"}`)
}

// The password goes to smbpasswd through stdin and nowhere else: not into a
// command line, the logs or an answer, also if something fails.
func TestSMBPasswordStaysSecret(t *testing.T) {
	e := newSMBEnv(t)
	var answers strings.Builder
	p := e.do(http.MethodPost, "/users/smb-password", `{"dry_run":true,"name":"alice"}`)
	if p.Code != http.StatusOK || !strings.Contains(p.Body.String(), `/usr/bin/smbpasswd -s -a alice`) {
		t.Errorf("%d %s", p.Code, p.Body)
	}
	send := func(name, pw string) int {
		rec := e.do(http.MethodPost, "/users/smb-password", `{"confirm":true,"name":"`+name+`","password":"`+pw+`"}`)
		answers.WriteString(rec.Body.String())
		return rec.Code
	}
	if code := send("alice", smbPassword); code != http.StatusOK || e.passwords["alice"] != smbPassword+"\n"+smbPassword+"\n" {
		t.Fatalf("%d, or the password did not arrive", code)
	}
	if a := e.account("alice"); a.SMB != SMBEnabled {
		t.Errorf("%+v", a)
	}
	// A password with the dry run, too.
	answers.WriteString(e.do(http.MethodPost, "/users/smb-password", `{"dry_run":true,"name":"alice","password":"`+smbPassword+`"}`).Body.String())
	send("admin1", smbPassword)
	send("missing", smbPassword)
	e.fail[samba.SmbpasswdPath] = &sysexec.CommandError{ExitCode: 1, Stderr: "Failed to add entry for user alice."}
	if send("alice", smbPassword) != http.StatusInternalServerError {
		t.Error("a failed command is no error")
	}
	// For another action it is refused, and not repeated.
	answers.WriteString(e.do(http.MethodPost, "/users/delete", `{"confirm":true,"name":"alice","password":"`+smbPassword+`"}`).Body.String())
	for where, text := range map[string]string{"commands": strings.Join(e.calls, "\n"), "logs": e.appLog.String(), "answers": answers.String()} {
		for _, part := range []string{smbPassword, "correct-horse", "\\u00e4"} {
			if strings.Contains(text, part) {
				t.Errorf("the password is in the %s", where)
			}
		}
	}
	if !strings.Contains(e.appLog.String(), "action=user.smb_password target=alice uid=10000 result=success") {
		t.Errorf("%s", e.appLog)
	}
}

func TestSMBPasswordRules(t *testing.T) {
	e := newSMBEnv(t)
	for pw, code := range map[string]string{
		"":                              samba.PasswordTooShort,
		"short-ä€äöü":                   samba.PasswordTooShort, // 11 characters, but more bytes
		strings.Repeat("a", 129):        samba.PasswordTooLong,
		strings.Repeat("€", 100):        samba.PasswordTooLong, // bytes
		`correct-horse\nother-password`: samba.PasswordInvalid,
		`correct-horse\u0000`:           samba.PasswordInvalid,
		`correct-horse\r`:               samba.PasswordInvalid,
	} {
		e.refused("/users/smb-password", `{"confirm":true,"name":"alice","password":"`+pw+`"}`, code)
	}
	e.refused("/users/smb-password", `{"name":"alice","password":"`+smbPassword+`"}`, "confirmation_required")
	// Only accounts of hamstor.
	e.refused("/users/smb-password", `{"confirm":true,"name":"admin1","password":"`+smbPassword+`"}`, CodeNotManaged)
	e.refused("/users/smb-password", `{"confirm":true,"name":"root","password":"`+smbPassword+`"}`, CodeUserNotFound)
	e.replace("group", "989:admin1", "989:admin1,alice")
	e.refused("/users/smb-password", `{"confirm":true,"name":"alice","password":"`+smbPassword+`"}`, CodeNotManaged)
}

func TestSMBLock(t *testing.T) {
	e := newSMBEnv(t)
	for _, action := range []string{"smb-disable", "smb-enable"} {
		e.refused("/users/"+action, `{"confirm":true,"name":"alice"}`, CodeSMBNoPassword)
	}
	e.setSMB("alice")
	e.refused("/users/smb-enable", `{"confirm":true,"name":"alice"}`, CodeNoChanges)
	e.sessions = map[string]string{"4711": "alice", "4712": "bob"}
	e.ok("/users/smb-disable", `{"confirm":true,"name":"alice"}`)
	if len(e.sessions) != 1 || e.sessions["4712"] != "bob" || e.account("alice").SMB != SMBDisabled {
		t.Errorf("%v %+v", e.sessions, e.account("alice"))
	}
	// A new password does not open the account again.
	e.setSMB("alice")
	if e.account("alice").SMB != SMBDisabled {
		t.Error("the new password has unlocked the account")
	}
	e.ok("/users/smb-enable", `{"confirm":true,"name":"alice"}`)
	// Access can be taken away from an account that is not changed otherwise.
	e.replace("group", "sudo:x:27:admin1", "sudo:x:27:alice")
	e.ok("/users/smb-disable", `{"confirm":true,"name":"alice"}`)
	e.refused("/users/smb-enable", `{"confirm":true,"name":"alice"}`, CodeNotManaged)

	e.idle[samba.SmbpasswdPath] = true
	e.replace("group", "sudo:x:27:alice", "sudo:x:27:admin1")
	if rec := e.do(http.MethodPost, "/users/smb-enable", `{"confirm":true,"name":"alice"}`); rec.Code != http.StatusInternalServerError {
		t.Errorf("success without an effect: %s", rec.Body)
	}
}

// The entry of Samba goes first. If that does not work, the account stays; if
// deleting the account fails afterwards, the answer says what is gone.
func TestDeleteWithSMB(t *testing.T) {
	const body = `{"confirm":true,"confirm_name":"alice","name":"alice"}`
	e := newSMBEnv(t)
	e.setSMB("alice")
	e.sessions = map[string]string{"4711": "alice"}
	if p := e.preview("/users/delete", `{"name":"alice"}`); !p.SMB || !slices.Equal(p.Commands, []string{"/usr/bin/pdbedit -x -u alice", "/usr/sbin/userdel alice"}) {
		t.Errorf("%+v", p)
	}
	e.idle[samba.PdbeditPath] = true
	e.smbErr = nil
	rec := e.do(http.MethodPost, "/users/delete", body)
	if rec.Code < 400 || e.system().user("alice") == nil || !strings.Contains(strings.Join(e.audits(), "\n"), "user.delete alice error") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	delete(e.idle, samba.PdbeditPath)

	e.fail[UserdelPath] = &sysexec.CommandError{ExitCode: 8, Stderr: "userdel: user alice is currently used by process 1"}
	rec = e.do(http.MethodPost, "/users/delete", body)
	if !strings.Contains(rec.Body.String(), `"applied":["smb_access"]`) || len(e.sessions) != 0 || e.account("alice").SMB != SMBNone {
		t.Errorf("%s", rec.Body)
	}
	delete(e.fail, UserdelPath)
	e.ok("/users/delete", body)
	for line := range strings.Lines(e.appLog.String()) {
		if strings.Contains(line, "user.smb_remove") && strings.Contains(line, "display_name") {
			t.Errorf("%s", line)
		}
	}
	got := strings.Join(e.audits(), "\n")
	for _, want := range []string{"user.smb_remove alice error", "user.smb_remove alice success", "user.delete alice error", "user.delete alice success"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}

// As long as hamstor has not set Samba up, its password database is neither
// read nor changed, whatever is asked.
func TestSMBBlocked(t *testing.T) {
	for name, b := range map[string]*samba.Blocked{
		"not installed": {Code: "samba_not_installed"},
		"not set up":    {Code: "samba_not_set_up"},
		"ldapsam":       {Code: "samba_config_conflict", Problems: []samba.Problem{{Code: "passdb_backend"}}},
		"invalid":       {Code: "samba_config_invalid", Message: "bad line"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSMBEnv(t)
			e.setSMB("alice")
			e.blocked, e.calls = b, nil
			l := e.list()
			if l.SMBBlocked == nil || l.SMBBlocked.Code != b.Code || l.SMBError != "" || l.Users[0].SMB != "" {
				t.Errorf("%+v", l)
			}
			for _, body := range []string{`{"dry_run":true,"name":"alice"}`, `{"confirm":true,"name":"alice"}`, `{"confirm":true,"name":"alice","password":"` + smbPassword + `"}`} {
				for _, action := range []string{"smb-password", "smb-disable", "smb-enable"} {
					if strings.Contains(body, "password") && action != "smb-password" {
						continue
					}
					got := e.refused("/users/"+action, body, b.Code)
					if got.Message != b.Message || !slices.Equal(got.Problems, b.Problems) {
						t.Errorf("%+v", got)
					}
				}
			}
			if p := e.preview("/users/create", `{"name":"bob"}`); p.SMBBlocked == nil || len(p.Commands) != 1 {
				t.Errorf("%+v", p)
			}
			e.create("users", "bob", 0)

			p := e.preview("/users/delete", `{"name":"alice"}`)
			if p.SMB || p.SMBBlocked == nil || p.SMBBlocked.Code != b.Code || !slices.Equal(p.Commands, []string{"/usr/sbin/userdel alice"}) {
				t.Errorf("%+v", p)
			}
			rec := e.ok("/users/delete", `{"confirm":true,"confirm_name":"alice","name":"alice"}`)
			if warned := strings.Contains(rec.Body.String(), WarnSMBUntouched); warned != (b.Code != samba.CodeNotInstalled) {
				t.Errorf("%s", rec.Body)
			}
			if _, ok := e.smb["alice"]; !ok || e.system().user("alice") != nil {
				t.Error("the entry of Samba is gone, or the user is not")
			}
			if !strings.Contains(e.appLog.String(), `smb_entry="not touched: `+b.Code+`"`) {
				t.Errorf("%s", e.appLog)
			}
			for _, c := range e.calls {
				for _, path := range []string{samba.PdbeditPath, samba.SmbpasswdPath, samba.SmbstatusPath, samba.SmbcontrolPath} {
					if strings.HasPrefix(c, path) {
						t.Errorf("ran %s", c)
					}
				}
			}
			// Set up again, the old entry does not become that of a new user.
			e.blocked = nil
			e.create("users", "alice", 0)
			if e.account("alice").SMB != SMBNone {
				t.Error("the old password is still valid")
			}
		})
	}
}

func TestSMBStateUnknown(t *testing.T) {
	e := newSMBEnv(t)
	e.smbErr = errors.New("broken")
	if l := e.list(); l.SMBError != CodeSMBUnknown || l.Users[0].SMB != "" {
		t.Errorf("%+v", l)
	}
	e.refused("/users/delete", `{"confirm":true,"confirm_name":"alice","name":"alice"}`, CodeSMBUnknown)
	e.refused("/users/create", `{"confirm":true,"name":"bob"}`, CodeSMBUnknown)
}

// Somebody deleted the account on the command line. Its entry in Samba must not
// become the one of a new user with the same name.
func TestLeftoverSMBEntry(t *testing.T) {
	e := newSMBEnv(t)
	e.smb["bob"] = true
	e.create("users", "bob", 0)
	if _, ok := e.smb["bob"]; ok || e.account("bob").SMB != SMBNone {
		t.Error("the old password is still valid")
	}
}

func TestNamesInShares(t *testing.T) {
	e := newSMBEnv(t)
	e.create("groups", "team", 0)
	var err error
	e.svc.Shares = func(kind, name string) ([]string, error) {
		if name == "alice" && kind != "group" || name == "team" && kind != "user" || name == "ghost" && kind == "" {
			return []string{"media", "photos"}, err
		}
		return nil, err
	}
	for path, body := range map[string]string{
		"/users/delete":  `{"confirm":true,"name":"alice","confirm_name":"alice"}`,
		"/groups/delete": `{"confirm":true,"name":"team","confirm_name":"team"}`,
		"/users/create":  `{"confirm":true,"name":"ghost"}`,
		"/groups/create": `{"confirm":true,"name":"ghost"}`,
	} {
		if got := e.refused(path, body, CodeUsedByShare); got.Message != "media, photos" {
			t.Errorf("%+v", got)
		}
	}
	err = errors.New("broken")
	e.refused("/users/create", `{"confirm":true,"name":"bob"}`, CodeSharesUnknown)
}
