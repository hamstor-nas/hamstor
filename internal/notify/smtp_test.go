// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/secrets"
)

func hasPassword(s string) bool {
	return strings.Contains(s, testPassword) || strings.Contains(s, base64.StdEncoding.EncodeToString([]byte(testPassword)))
}

func testSettings(f *fakeSMTP, security, user string) Settings {
	s := DefaultSettings()
	s.Enabled, s.Host, s.Port, s.Security, s.User = true, "localhost", f.port(), security, user
	s.From, s.Recipients = "hamstor@example.org", []string{"a@example.org", "b@example.org"}
	return s
}

func trySend(f *fakeSMTP, s Settings, pw string) (int, error) {
	sn := sender{rootCAs: f.pool, connectTimeout: 2 * time.Second, sendTimeout: 2 * time.Second}
	return sn.send(context.Background(), s, secrets.NewSecret(pw), "nas",
		message(s, "id1", "Prüfung", "Zeile 1\n.\n..Zeile ü\n", time.Now()))
}

func TestSendModes(t *testing.T) {
	for _, c := range []struct {
		name, security, user, offered, wantAuth string
		starttls, smtps, wantTLS                bool
	}{
		{name: "none", security: SecurityNone},
		{name: "starttls", security: SecuritySTARTTLS, starttls: true, wantTLS: true},
		{name: "starttls plain", security: SecuritySTARTTLS, starttls: true, user: "u", offered: "LOGIN PLAIN", wantAuth: "PLAIN", wantTLS: true},
		{name: "starttls login", security: SecuritySTARTTLS, starttls: true, user: "u", offered: "LOGIN", wantAuth: "LOGIN", wantTLS: true},
		{name: "smtps plain", security: SecuritySMTPS, smtps: true, user: "u", offered: "PLAIN", wantAuth: "PLAIN", wantTLS: true},
		{name: "smtps login", security: SecuritySMTPS, smtps: true, user: "u", offered: "LOGIN", wantAuth: "LOGIN", wantTLS: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeSMTP(t)
			f.set(func() {
				f.starttls, f.smtps, f.auth, f.user, f.pw = c.starttls, c.smtps, c.offered, "u", testPassword
			})
			if _, err := trySend(f, testSettings(f, c.security, c.user), testPassword); err != nil {
				t.Fatal(err)
			}
			got := f.received()
			if len(got) != 1 {
				t.Fatalf("%d mails", len(got))
			}
			m := got[0]
			if m.tls != c.wantTLS || m.auth != c.wantAuth || m.from != "hamstor@example.org" || len(m.to) != 2 {
				t.Errorf("tls %v auth %q from %q to %v", m.tls, m.auth, m.from, m.to)
			}
			if m.subject != "Prüfung" || m.body != "Zeile 1\n.\n..Zeile ü\n" {
				t.Errorf("subject %q body %q", m.subject, m.body)
			}
			if m.header.Get("Auto-Submitted") != "auto-generated" || m.header.Get("Message-ID") != "<id1@example.org>" {
				t.Errorf("header %v", m.header)
			}
		})
	}
}

func TestSendErrors(t *testing.T) {
	code := func(err error) string {
		var se *SendError
		if errors.As(err, &se) {
			if hasPassword(se.Error()) {
				t.Error("error contains the password")
			}
			return se.Code
		}
		return ""
	}
	for _, c := range []struct {
		name  string
		setup func(*fakeSMTP)
		set   func(*Settings)
		want  string
	}{
		{"untrusted certificate, STARTTLS", func(f *fakeSMTP) { f.starttls = true; _, f.pool = testCert(t) }, nil, SendTLSFailed},
		{"untrusted certificate, SMTPS", func(f *fakeSMTP) { f.smtps = true; _, f.pool = testCert(t) },
			func(s *Settings) { s.Security = SecuritySMTPS }, SendTLSFailed},
		{"system CAs do not know it", func(f *fakeSMTP) { f.starttls = true; f.pool = nil }, nil, SendTLSFailed},
		{"wrong name", func(f *fakeSMTP) { f.starttls = true }, func(s *Settings) { s.Host = "127.0.0.1" }, SendTLSFailed},
		{"TLS 1.1 only", func(f *fakeSMTP) { f.starttls = true; f.maxTLS = tls.VersionTLS11 }, nil, SendTLSFailed},
		{"no STARTTLS offered", func(f *fakeSMTP) {}, nil, SendNoSTARTTLS},
		{"no login offered", func(f *fakeSMTP) { f.starttls = true }, func(s *Settings) { s.User = "u" }, SendAuthUnsupported},
		{"wrong password, server echoes it", func(f *fakeSMTP) {
			f.starttls, f.auth, f.user, f.pw = true, "PLAIN", "u", "other"
			f.authFail = "bad " + testPassword + " " + base64.StdEncoding.EncodeToString([]byte("\x00u\x00"+testPassword))
		}, func(s *Settings) { s.User = "u" }, SendAuthFailed},
		{"all recipients refused", func(f *fakeSMTP) {
			f.starttls = true
			f.reject["a@example.org"], f.reject["b@example.org"] = true, true
		},
			nil, SendRecipientsRejected},
		{"mail refused", func(f *fakeSMTP) { f.starttls = true; f.fail = 1 }, nil, SendRejected},
		{"no answer", func(f *fakeSMTP) { f.silent = true }, nil, SendTimeout},
		{"nobody listens", func(f *fakeSMTP) { f.ln.Close() }, nil, SendConnectFailed},
	} {
		f := newFakeSMTP(t)
		f.set(func() { c.setup(f) })
		s := testSettings(f, SecuritySTARTTLS, "")
		if c.set != nil {
			c.set(&s)
		}
		_, err := trySend(f, s, testPassword)
		if got := code(err); got != c.want {
			t.Errorf("%s: %v, want %s", c.name, err, c.want)
		}
		if n := len(f.received()); n != 0 {
			t.Errorf("%s: %d mails delivered", c.name, n)
		}
	}
}

// Without STARTTLS nothing goes out: neither login nor mail.
func TestNoPlaintextFallback(t *testing.T) {
	f := newFakeSMTP(t)
	if _, err := trySend(f, testSettings(f, SecuritySTARTTLS, "u"), testPassword); err == nil {
		t.Fatal("sent without TLS")
	}
	if f.sawCommand("AUTH") || f.sawCommand("MAIL") {
		t.Errorf("commands after missing STARTTLS: %v", f.commands)
	}
}

func TestOneRecipientRefused(t *testing.T) {
	f := newFakeSMTP(t)
	f.set(func() { f.reject["a@example.org"] = true })
	rejected, err := trySend(f, testSettings(f, SecurityNone, ""), "")
	if err != nil || rejected != 1 {
		t.Fatalf("rejected %d, %v", rejected, err)
	}
	if got := f.received(); len(got) != 1 || len(got[0].to) != 1 || got[0].to[0] != "b@example.org" {
		t.Errorf("mails %+v", got)
	}
}

// A shutdown ends a running delivery at once.
func TestSendCanceled(t *testing.T) {
	f := newFakeSMTP(t)
	f.set(func() { f.silent = true })
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	sn := sender{connectTimeout: 10 * time.Second, sendTimeout: 10 * time.Second}
	if _, err := sn.send(ctx, testSettings(f, SecurityNone, ""), secrets.Secret{}, "nas", nil); err == nil {
		t.Error("no error")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("took %v", d)
	}
}
