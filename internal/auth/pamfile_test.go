// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- Fail closed while the PAM service file is missing ---

func TestPAMAvailable(t *testing.T) {
	dir := t.TempDir()
	p := &PAM{service: PAMService, configDir: dir}
	path := filepath.Join(dir, PAMService)

	err := p.Available()
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), path) ||
		!strings.Contains(err.Error(), "packaging/pam.d/hamstor") {
		t.Fatalf("missing file: err = %v", err)
	}
	if err := os.WriteFile(path, []byte("@include common-auth\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.Available(); err != nil {
		t.Errorf("file present: err = %v", err)
	}
}

func TestNewPAMChecksSystemFile(t *testing.T) {
	if p := NewPAM(); p.configDir != "/etc/pam.d" || p.service != "hamstor" {
		t.Errorf("NewPAM checks %s/%s", p.configDir, p.service)
	}
}

func TestLoginRefusedWithoutPAMServiceFile(t *testing.T) {
	e := newTestEnv(t)
	e.authn.setUnavailable(errors.New("PAM service file /etc/pam.d/hamstor is missing: " + ErrUnavailable.Error()))

	// More attempts than MaxFailedLogins (3), with the right password.
	for i := 0; i < 5; i++ {
		rec := e.login(creds("alice", goodPassword))
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"error":"pam_not_installed"`) {
			t.Fatalf("attempt %d: status %d body %s", i+1, rec.Code, rec.Body)
		}
		if len(rec.Result().Cookies()) != 0 {
			t.Fatalf("attempt %d set a cookie", i+1)
		}
	}
	if e.authn.calls != 0 {
		t.Errorf("PAM was called %d times while the file was missing", e.authn.calls)
	}
	if n := strings.Count(e.log.String(), "level=ERROR"); n != 1 {
		t.Errorf("%d ERROR lines, want exactly one:\n%s", n, e.log.String())
	}

	// Installing the file takes effect without a restart, and the refused
	// attempts did not count as failures (else the source would be locked).
	e.authn.setUnavailable(nil)
	if rec := e.login(creds("alice", goodPassword)); rec.Code != http.StatusOK {
		t.Fatalf("after installing: status %d body %s", rec.Code, rec.Body)
	}
	if !strings.Contains(e.log.String(), "logins are enabled again") {
		t.Errorf("no INFO after the file appeared:\n%s", e.log.String())
	}
}

func TestCheckAvailableLogsOnce(t *testing.T) {
	e := newTestEnv(t)
	if err := e.svc.CheckAvailable(); err != nil {
		t.Fatalf("available: %v", err)
	}
	if e.log.String() != "" {
		t.Errorf("unexpected log output:\n%s", e.log.String())
	}

	e.authn.setUnavailable(errors.New("missing"))
	for i := 0; i < 3; i++ {
		if err := e.svc.CheckAvailable(); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
	}
	if n := strings.Count(e.log.String(), "level=ERROR"); n != 1 || !strings.Contains(e.log.String(), "logins are disabled") {
		t.Errorf("want one ERROR saying logins are disabled:\n%s", e.log.String())
	}
}
