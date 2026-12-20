// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/hamstor-nas/hamstor/internal/secrets"
)

// Timeouts of one delivery attempt.
const (
	connectTimeout = 10 * time.Second
	sendTimeout    = 60 * time.Second
)

// Codes of SendError (translated by the UI).
const (
	SendConnectFailed      = "connect_failed"
	SendTimeout            = "timeout"
	SendTLSFailed          = "tls_failed"
	SendNoSTARTTLS         = "starttls_unsupported"
	SendAuthUnsupported    = "auth_unsupported"
	SendAuthFailed         = "auth_failed"
	SendSenderRejected     = "sender_rejected"
	SendRecipientsRejected = "recipients_rejected"
	SendRejected           = "message_rejected"
	SendFailed             = "send_failed"
	SendSecretUnavailable  = "password_unavailable"
)

// SendError is a failed delivery attempt. Message is the cleaned text of
// the mail server or the network error; it never contains the password.
type SendError struct {
	Code    string
	Message string
}

func (e *SendError) Error() string {
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// sender delivers one message. There is deliberately no way to skip the
// certificate check; rootCAs is nil (system CAs) except in tests.
type sender struct {
	rootCAs        *x509.CertPool
	connectTimeout time.Duration
	sendTimeout    time.Duration
}

// send delivers msg to all recipients and returns how many of them the
// server refused (only if it accepted at least one).
func (sn sender) send(ctx context.Context, s Settings, password secrets.Secret, helo string, msg []byte) (int, error) {
	rejected, code, err := sn.deliver(ctx, s, password, helo, msg)
	if err == nil {
		return rejected, nil
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		code = SendTimeout
	}
	return 0, &SendError{Code: code, Message: cleanMessage(err.Error(), s.User, password)}
}

func (sn sender) deliver(ctx context.Context, s Settings, password secrets.Secret, helo string, msg []byte) (int, string, error) {
	tlsConf := &tls.Config{ServerName: strings.TrimSuffix(s.Host, "."), MinVersion: tls.VersionTLS12, RootCAs: sn.rootCAs}
	dialer := net.Dialer{Timeout: sn.connectTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(s.Host, strconv.Itoa(s.Port)))
	if err != nil {
		return 0, SendConnectFailed, err
	}
	defer conn.Close()
	// The deadline covers everything after connecting; a shutdown ends a
	// running delivery at once.
	_ = conn.SetDeadline(time.Now().Add(sn.sendTimeout))
	defer context.AfterFunc(ctx, func() { conn.Close() })()

	if s.Security == SecuritySMTPS {
		tc := tls.Client(conn, tlsConf)
		if err := tc.Handshake(); err != nil {
			return 0, SendTLSFailed, err
		}
		conn = tc
	}
	c, err := smtp.NewClient(conn, tlsConf.ServerName)
	if err != nil {
		return 0, SendFailed, err
	}
	if err := c.Hello(helo); err != nil {
		return 0, SendFailed, err
	}
	if s.Security == SecuritySTARTTLS {
		// Never fall back to plaintext.
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return 0, SendNoSTARTTLS, errors.New("the server does not offer STARTTLS")
		}
		if err := c.StartTLS(tlsConf); err != nil {
			return 0, SendTLSFailed, err
		}
	}
	if s.User != "" {
		if _, ok := c.TLSConnectionState(); !ok {
			return 0, SendTLSFailed, errors.New("no login without TLS")
		}
		_, offered := c.Extension("AUTH")
		auth := chooseAuth(offered, s.User, password, tlsConf.ServerName)
		if auth == nil {
			return 0, SendAuthUnsupported, errors.New("the server offers neither PLAIN nor LOGIN")
		}
		if err := c.Auth(auth); err != nil {
			return 0, SendAuthFailed, err
		}
	}
	if err := c.Mail(s.From); err != nil {
		return 0, SendSenderRejected, err
	}
	rejected := 0
	var rcptErr error
	for _, r := range s.Recipients {
		if err := c.Rcpt(r); err != nil {
			var te *textproto.Error
			if !errors.As(err, &te) {
				return 0, SendFailed, err
			}
			rejected++
			rcptErr = err
		}
	}
	if rejected == len(s.Recipients) {
		return 0, SendRecipientsRejected, rcptErr
	}
	w, err := c.Data()
	if err != nil {
		return 0, SendRejected, err
	}
	if _, err := w.Write(msg); err != nil {
		return 0, SendFailed, err
	}
	if err := w.Close(); err != nil {
		return 0, SendRejected, err
	}
	// The server has accepted the mail; a failing QUIT changes nothing.
	_ = c.Quit()
	return rejected, "", nil
}

// chooseAuth prefers PLAIN over LOGIN; nil if the server offers neither.
func chooseAuth(offered, user string, password secrets.Secret, host string) smtp.Auth {
	mechs := strings.Fields(strings.ToUpper(offered))
	switch {
	case slices.Contains(mechs, "PLAIN"):
		return smtp.PlainAuth("", user, password.Reveal(), host)
	case slices.Contains(mechs, "LOGIN"):
		return &loginAuth{user: user, password: password}
	}
	return nil
}

// loginAuth is the LOGIN mechanism, which net/smtp lacks and some servers
// offer instead of PLAIN. It answers the server's two prompts in order.
type loginAuth struct {
	user     string
	password secrets.Secret
	step     int
}

func (a *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS {
		return "", nil, errors.New("no login without TLS")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	switch a.step {
	case 1:
		return []byte(a.user), nil
	case 2:
		return []byte(a.password.Reveal()), nil
	}
	return nil, fmt.Errorf("unexpected prompt of the server")
}

const maxMessageLen = 300

// cleanMessage makes a server or network error safe to show and log: one
// line, limited length, and without the password, should a server echo it.
func cleanMessage(msg, user string, password secrets.Secret) string {
	if pw := password.Reveal(); pw != "" {
		for _, v := range []string{"\x00" + user + "\x00" + pw, pw} {
			for _, enc := range []string{v, base64.StdEncoding.EncodeToString([]byte(v)), base64.RawStdEncoding.EncodeToString([]byte(v))} {
				msg = strings.ReplaceAll(msg, enc, secrets.Redacted)
			}
		}
	}
	msg = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(msg, "�"))
	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) > maxMessageLen {
		msg = strings.ToValidUTF8(msg[:maxMessageLen], "") + "…"
	}
	return msg
}
