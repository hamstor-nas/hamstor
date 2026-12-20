// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"math/big"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSMTP is an in-process mail server for the tests. Its fields are set
// before the first connection, or with set.
type fakeSMTP struct {
	t    *testing.T
	ln   net.Listener
	cert tls.Certificate
	pool *x509.CertPool

	mu       sync.Mutex
	starttls bool   // offer STARTTLS
	smtps    bool   // TLS from the start
	auth     string // offered mechanisms, only after TLS
	user, pw string
	authFail string // answer to a wrong login
	fail     int    // refuse the next n mails with 451
	reject   map[string]bool
	silent   bool // accept the connection, say nothing
	maxTLS   uint16

	mails    []gotMail
	attempts int // connections
	commands []string
}

type gotMail struct {
	from    string
	to      []string
	subject string
	body    string
	header  mail.Header
	tls     bool
	auth    string // mechanism used
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{t: t, ln: ln, reject: map[string]bool{}}
	f.cert, f.pool = testCert(t)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

// testCert returns a self-signed certificate for localhost.
func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"}, DNSNames: []string{"localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func (f *fakeSMTP) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakeSMTP) received() []gotMail {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gotMail(nil), f.mails...)
}

func (f *fakeSMTP) connections() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts
}

func (f *fakeSMTP) sawCommand(prefix string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.commands {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func (f *fakeSMTP) serve(c net.Conn) {
	defer func() { c.Close() }()
	f.mu.Lock()
	f.attempts++
	silent, smtps := f.silent, f.smtps
	conf := &tls.Config{Certificates: []tls.Certificate{f.cert}, MaxVersion: f.maxTLS}
	f.mu.Unlock()
	if silent {
		_, _ = io.Copy(io.Discard, c)
		return
	}
	secure := false
	if smtps {
		c, secure = tls.Server(c, conf), true
	}
	r := bufio.NewReader(c)
	say := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
	read := func() (string, bool) {
		l, err := r.ReadString('\n')
		return strings.TrimRight(l, "\r\n"), err == nil
	}
	unb64 := func(s string) string { b, _ := base64.StdEncoding.DecodeString(s); return string(b) }
	say("220 fake ESMTP")
	var m gotMail
	for {
		line, ok := read()
		if !ok {
			return
		}
		cmd := strings.ToUpper(line)
		f.mu.Lock()
		f.commands = append(f.commands, cmd)
		offerTLS, authMechs, user, pw, authFail := f.starttls && !secure, f.auth, f.user, f.pw, f.authFail
		f.mu.Unlock()
		if !secure {
			authMechs = ""
		}
		login := func(mech string, good bool) {
			if good {
				m.auth = mech
				say("235 ok")
			} else {
				say("535 " + authFail)
			}
		}
		switch {
		case strings.HasPrefix(cmd, "EHLO"):
			say("250-fake")
			if offerTLS {
				say("250-STARTTLS")
			}
			if authMechs != "" {
				say("250-AUTH " + authMechs)
			}
			say("250 8BITMIME")
		case cmd == "STARTTLS" && offerTLS:
			say("220 go")
			c, secure = tls.Server(c, conf), true
			r = bufio.NewReader(c)
		case strings.HasPrefix(cmd, "AUTH PLAIN ") && authMechs != "":
			login("PLAIN", unb64(line[11:]) == "\x00"+user+"\x00"+pw)
		case cmd == "AUTH LOGIN" && authMechs != "":
			say("334 VXNlcm5hbWU6")
			u, _ := read()
			say("334 UGFzc3dvcmQ6")
			p, _ := read()
			login("LOGIN", unb64(u) == user && unb64(p) == pw)
		case strings.HasPrefix(cmd, "MAIL FROM:"):
			m.from, _, _ = strings.Cut(line[len("MAIL FROM:<"):], ">")
			say("250 ok")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			to := strings.Trim(line[len("RCPT TO:"):], "<>")
			f.mu.Lock()
			bad := f.reject[to]
			f.mu.Unlock()
			if bad {
				say("550 no such user")
				break
			}
			m.to = append(m.to, to)
			say("250 ok")
		case cmd == "DATA":
			say("354 go")
			var data strings.Builder
			for {
				l, ok := read()
				if !ok {
					return
				}
				if l == "." {
					break
				}
				data.WriteString(strings.TrimPrefix(l, ".") + "\r\n")
			}
			f.mu.Lock()
			if f.fail > 0 {
				f.fail--
				f.mu.Unlock()
				say("451 try later")
				break
			}
			m.tls = secure
			f.parse(&m, data.String())
			f.mails = append(f.mails, m)
			f.mu.Unlock()
			say("250 queued")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("502 unknown")
		}
	}
}

func (f *fakeSMTP) parse(m *gotMail, data string) {
	msg, err := mail.ReadMessage(strings.NewReader(data))
	if err != nil {
		f.t.Errorf("unreadable mail: %v", err)
		return
	}
	body, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if err != nil {
		f.t.Errorf("unreadable body: %v", err)
	}
	m.header = msg.Header
	m.body = strings.ReplaceAll(string(body), "\r\n", "\n")
	m.subject, _ = new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
}
