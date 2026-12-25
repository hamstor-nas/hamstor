// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const settingsPath, testPath = "/api/notifications/settings", "/api/notifications/test"

// withLogin sets up the fake server for STARTTLS and a login.
func withLogin(e *env) func(map[string]any) {
	e.smtp.set(func() { e.smtp.starttls, e.smtp.auth, e.smtp.user, e.smtp.pw = true, "PLAIN", "mailer", testPassword })
	return func(m map[string]any) {
		m["security"], m["user"], m["password"] = "starttls", "mailer", testPassword
	}
}

func fields(t *testing.T, rec *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	var b ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return b.Fields
}

func TestSettingsDefaults(t *testing.T) {
	e := newEnv(t)
	var got SettingsResponse
	if err := json.Unmarshal(e.do("GET", settingsPath, "").Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Enabled || got.IncludeUSB || got.PasswordSet || got.ReminderHours != 24 || got.DriveCheckIntervalSeconds != 600 ||
		got.Security != SecuritySTARTTLS || got.Port != 587 || got.Groups != (Groups{true, true, true, true, true}) {
		t.Errorf("%+v", got)
	}
	if _, err := os.Stat(filepath.Join(e.dir, SettingsFile)); err == nil {
		t.Error("settings written without a change")
	}
}

func TestPasswordIsWriteOnly(t *testing.T) {
	e := newEnv(t)
	login := withLogin(e)
	rec := e.enable(login)
	if rec.Code != http.StatusOK || hasPassword(rec.Body.String()) || !strings.Contains(rec.Body.String(), `"password_set":true`) {
		t.Fatalf("status %d, or the answer contains the password", rec.Code)
	}
	if rec := e.do("POST", testPath, ""); rec.Code != http.StatusOK {
		t.Fatalf("test mail: %d %s", rec.Code, rec.Body)
	}
	// Other changes keep it, also across a restart.
	if rec := e.do("PUT", settingsPath, `{"language":"de"}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	e.restart()
	e.clock = e.clock.Add(TestInterval)
	if rec := e.do("POST", testPath, ""); rec.Code != http.StatusOK {
		t.Fatalf("test mail after restart: %d %s", rec.Code, rec.Body)
	}
	if m := e.mails(2)[1]; m.auth != "PLAIN" || !m.tls || m.subject != "[hamstor nas] Testmail" {
		t.Errorf("auth %q tls %v subject %q", m.auth, m.tls, m.subject)
	}
	// A wrong password, echoed by the server.
	e.smtp.set(func() {
		e.smtp.pw = "other"
		e.smtp.authFail = "wrong: " + testPassword + " " + base64.StdEncoding.EncodeToString([]byte(testPassword))
	})
	e.clock = e.clock.Add(TestInterval)
	rec = e.do("POST", testPath, "")
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"reason":"auth_failed"`) || hasPassword(rec.Body.String()) {
		t.Errorf("status %d, or the answer contains the password", rec.Code)
	}
	// Empty removes it.
	if rec := e.do("PUT", settingsPath, `{"user":"","password":""}`); !strings.Contains(rec.Body.String(), `"password_set":false`) {
		t.Errorf("not removed: %s", rec.Body)
	}
	e.noLeak()
	for _, want := range []string{"action=notifications.settings.update", "login_data=set", "login_data=unchanged", "login_data=removed",
		"action=notifications.test", "result=success", "result=error"} {
		if !strings.Contains(e.log.String(), want) {
			t.Errorf("audit log lacks %q", want)
		}
	}
}

// The stored password is only used with the server name, port and encryption
// it was entered for.
func TestPasswordBoundToServer(t *testing.T) {
	for _, c := range []struct{ name, change string }{
		{"host", `"host":"mail.example.net"`},
		{"host removed", `"enabled":false,"host":""`},
		{"port", `"port":2525`},
		{"security", `"security":"smtps"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.enable(withLogin(e))
			before, _ := os.ReadFile(filepath.Join(e.dir, SettingsFile))
			rec := e.do("PUT", settingsPath, "{"+c.change+"}")
			if rec.Code != http.StatusBadRequest || fields(t, rec)["password"] != ProblemPasswordForServer {
				t.Errorf("stored password: %d %s", rec.Code, rec.Body)
			}
			if after, _ := os.ReadFile(filepath.Join(e.dir, SettingsFile)); string(after) != string(before) {
				t.Error("refused change was written")
			}
			if c.name == "host removed" {
				return
			}
			if rec := e.do("PUT", settingsPath, "{"+c.change+`,"password":"new"}`); rec.Code != http.StatusOK {
				t.Errorf("password entered again: %d %s", rec.Code, rec.Body)
			}
		})
	}
	// Anything else keeps it, also the same name in other case.
	e := newEnv(t)
	e.enable(withLogin(e))
	if rec := e.do("PUT", settingsPath, `{"host":"LocalHost","from":"other@example.org","reminder_hours":12}`); rec.Code != http.StatusOK {
		t.Errorf("unrelated change: %s", rec.Body)
	}
}

func TestSettingsValidation(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct{ body, field, problem string }{
		{`{"enabled":true,"from":"a@example.org","recipients":["b@example.org"]}`, "host", ProblemRequired},
		{`{"enabled":true,"host":"h","recipients":["b@example.org"]}`, "from", ProblemRequired},
		{`{"enabled":true,"host":"h","from":"a@example.org"}`, "recipients", ProblemRequired},
		{`{"host":"a b"}`, "host", ProblemInvalid},
		{`{"host":"h:25"}`, "host", ProblemInvalid},
		{`{"port":0}`, "port", ProblemRange},
		{`{"security":"plain"}`, "security", ProblemInvalid},
		{`{"security":"none","user":"u","password":"p"}`, "security", ProblemCredentialsNeedTLS},
		{`{"security":"none","user":"u"}`, "security", ProblemCredentialsNeedTLS},
		{`{"password":"p"}`, "user", ProblemUserRequired},
		{`{"user":"u","password":"a\u0000b"}`, "password", ProblemInvalid},
		{`{"enabled":true,"host":"h","from":"a@example.org","recipients":["b@example.org"],"user":"u"}`, "password", ProblemRequired},
		{`{"from":"a@example.org\r\nBcc: x@example.org"}`, "from", ProblemInvalid},
		{`{"from":"Name <a@example.org>"}`, "from", ProblemInvalid},
		{`{"recipients":["ä@example.org"]}`, "recipients", ProblemInvalid},
		{`{"recipients":["a@example.org","A@example.org"]}`, "recipients", ProblemInvalid},
		{`{"language":"fr"}`, "language", ProblemInvalid},
		{`{"reminder_hours":0}`, "reminder_hours", ProblemRange},
		{`{"drive_check_interval_seconds":59}`, "drive_check_interval_seconds", ProblemRange},
	} {
		rec := e.do("PUT", settingsPath, c.body)
		if rec.Code != http.StatusBadRequest || fields(t, rec)[c.field] != c.problem {
			t.Errorf("%s: %d %s", c.body, rec.Code, rec.Body)
		}
	}
	for _, body := range []string{`{"passwrd":"` + testPassword + `"}`, `{"password":5}`, `[`} {
		if rec := e.do("PUT", settingsPath, body); rec.Code != http.StatusBadRequest || hasPassword(rec.Body.String()) {
			t.Errorf("status %d for a malformed body", rec.Code)
		}
	}
	if _, err := os.Stat(filepath.Join(e.dir, SettingsFile)); err == nil {
		t.Error("refused settings were written")
	}
	if !strings.Contains(e.log.String(), `result=refused reason="invalid_settings: host: required"`) {
		t.Error("refusal not in the audit log")
	}
	e.noLeak()
}

func TestTestMailLimits(t *testing.T) {
	e := newEnv(t)
	rec := e.do("POST", testPath, "")
	if rec.Code != http.StatusConflict || fields(t, rec)["host"] != ProblemRequired {
		t.Errorf("without settings: %d %s", rec.Code, rec.Body)
	}
	e.enable(func(m map[string]any) { m["enabled"] = false }) // works while switched off
	if rec := e.do("POST", testPath, ""); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	e.clock = e.clock.Add(TestInterval - time.Second)
	rec = e.do("POST", testPath, "")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "1" {
		t.Errorf("second test: %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	e.clock = e.clock.Add(time.Second)
	if rec := e.do("POST", testPath, ""); rec.Code != http.StatusOK {
		t.Errorf("after the wait: %d", rec.Code)
	}
	e.mails(2)
}

// Switching mail off drops what is queued; the alert stays visible.
func TestDisableDropsQueue(t *testing.T) {
	e := newEnv(t)
	e.enable()
	e.setPool("DEGRADED")
	e.after(0)
	e.after(Debounce)
	if rec := e.do("PUT", settingsPath, `{"enabled":false}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	e.after(time.Hour)
	e.mails(0)
	if e.alerts() == "" {
		t.Error("alert gone")
	}
	e.enable()
	e.after(5 * time.Second)
	e.after(BatchWindow)
	e.mails(1)
}
