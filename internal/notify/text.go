// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Mail texts, one JSON file per language; "en" is the reference.
//
//go:embed locales/*.json
var localeFiles embed.FS

var locales = map[string]map[string]string{"en": loadLocale("en"), "de": loadLocale("de")}

func loadLocale(lang string) map[string]string {
	data, err := localeFiles.ReadFile("locales/" + lang + ".json")
	if err != nil {
		panic(err) // embedded at build time, covered by tests
	}
	var m map[string]string
	if err := json.Unmarshal(data, &m); err != nil {
		panic(fmt.Errorf("locale %s: %w", lang, err))
	}
	return m
}

type translator map[string]string

// t returns the text for key with {name} replaced. Parameters come as
// name, value pairs. If "count" or "value" is 1 and there is a text for that
// (key.one), it is used, as in web/src/lib/i18n.svelte.ts.
func (tr translator) t(key string, params ...string) string {
	for i := 0; i+1 < len(params); i += 2 {
		if (params[i] == "count" || params[i] == "value") && params[i+1] == "1" && tr[key+".one"] != "" {
			key += ".one"
			break
		}
	}
	text, ok := tr[key]
	if !ok {
		return key
	}
	pairs := make([]string, 0, len(params))
	for i := 0; i+1 < len(params); i += 2 {
		pairs = append(pairs, "{"+params[i]+"}", params[i+1])
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

func (tr translator) time(t time.Time) string {
	return t.Local().Format(tr["time_format"])
}

func (tr translator) reason(r Reason) string {
	return tr.t("reason."+r.Code, r.params()...)
}

func (r Reason) params() []string {
	params := make([]string, 0, 2*len(r.Params))
	for _, k := range sortedKeys(r.Params) {
		params = append(params, k, r.Params[k])
	}
	return params
}

// headline is e.g. "Critical: Pool tank is FAULTED" or "Resolved: Pool tank is
// ONLINE again". It is also the subject: no serial numbers, device lines or
// messages of commands in these texts.
func (tr translator) headline(it item) string {
	c := it.Condition
	params := []string{"object", c.Object}
	if len(c.Reasons) == 1 {
		params = append(params, c.Reasons[0].params()...)
	} else {
		params = append(params, "count", strconv.Itoa(len(c.Reasons)))
	}
	if it.Kind == KindCleared || it.Kind == KindGone {
		return tr.t("kind."+it.Kind) + ": " + tr.t("headline."+it.Kind+"."+c.Type, params...)
	}
	// A single finding has a text of its own with its value, if there is one.
	key := "headline." + c.Type
	if len(c.Reasons) == 1 && tr["headline.reason."+c.Reasons[0].Code] != "" {
		key = "headline.reason." + c.Reasons[0].Code
	}
	return tr.t("severity."+c.Severity) + ": " + tr.t(key, params...)
}

// position says where a drive is used, e.g. "Position: pool tank, mirror-0".
func (tr translator) position(list []place) string {
	if len(list) == 0 {
		return tr.t("position.none")
	}
	var parts []string
	for _, p := range list {
		s := tr.t("position.pool", "pool", p.Pool)
		if p.Vdev != "" {
			s += ", " + p.Vdev
		}
		parts = append(parts, s)
	}
	return tr.t("position", "position", strings.Join(parts, "; "))
}

// device is the line for a device of a pool, e.g. "sda (device 1 of mirror-0,
// serial number ...A1B2): FAULTED".
func (tr translator) device(d device) string {
	s := d.Name
	if s == "" {
		s = tr.t("device.unknown")
	}
	if !d.Group {
		pos := tr.t("device.inPool", "number", strconv.Itoa(d.Number))
		if d.Vdev != "" {
			pos = tr.t("device.inVdev", "number", strconv.Itoa(d.Number), "vdev", d.Vdev)
		}
		if d.SerialEnd != "" {
			pos += ", " + tr.t("device.serial", "serial", d.SerialEnd)
		}
		s += " (" + pos + ")"
	}
	if d.Errors != nil {
		return s + ": " + tr.t("device.errors", "read", utoa(d.Errors[0]), "write", utoa(d.Errors[1]), "checksum", utoa(d.Errors[2]))
	}
	return s + ": " + d.State
}

func (tr translator) subject(m outMail, host string) string {
	prefix := "[hamstor " + host + "] "
	switch {
	case len(m.Items) == 0:
		return prefix + tr.t("subject.suppressed", "count", strconv.Itoa(m.Suppressed))
	case len(m.Items) == 1:
		s := tr.headline(m.Items[0])
		if m.Items[0].Kind == KindReminder {
			s = tr.t("kind.reminder") + ": " + s
		}
		return prefix + s
	}
	return prefix + tr.t("subject.many", "count", strconv.Itoa(len(m.Items)))
}

func (tr translator) body(m outMail, host string) string {
	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\n") }
	line(tr.t("intro", "host", host))
	for _, it := range m.Items {
		c := it.Condition
		line("")
		over := it.Kind == KindCleared || it.Kind == KindGone
		if over {
			line("* " + tr.headline(it))
		} else {
			line("* " + tr.t("kind."+it.Kind) + ": " + tr.headline(it))
		}
		switch {
		case it.Kind == KindCleared:
			line("  " + tr.t("cleared."+c.Type))
		case it.Kind == KindGone && (c.Type == TypePoolState || c.Type == TypePoolErrors):
			line("  " + tr.t("gone.pool"))
		case it.Kind == KindGone && slices.Contains(policyTypes, c.Type):
			line("  " + tr.t("gone.policy"))
		case it.Kind == KindGone && c.Type == TypeMemoryErrors:
			line("  " + tr.t("gone.memory"))
		case it.Kind == KindGone:
			line("  " + tr.t("gone.drive"))
		default:
			for _, r := range c.Reasons {
				line("  " + tr.reason(r))
			}
			if len(c.Devices) > 0 {
				line("  " + tr.t("devices"))
				for i, d := range c.Devices {
					if i == maxDevices {
						line("    …")
						break
					}
					line("    " + tr.device(d))
				}
			}
		}
		if c.Model != "" {
			line("  " + tr.t("model", "model", c.Model))
		}
		if slices.Contains(driveTypes, c.Type) {
			line("  " + tr.position(c.Places))
		}
		if c.SerialEnd != "" {
			line("  " + tr.t("serial", "serial", c.SerialEnd))
		}
		if c.USB && !over {
			line("  " + tr.t("usb"))
		}
		if over {
			line("  " + tr.t("lasted", "since", tr.time(c.Since), "time", tr.time(it.Time)))
		} else {
			line("  " + tr.t("since", "time", tr.time(c.Since)))
		}
	}
	if m.Suppressed > 0 {
		line("")
		line(tr.t("suppressed", "count", strconv.Itoa(m.Suppressed), "limit", strconv.Itoa(MaxMailsPerHour)))
	}
	line("")
	line(tr.t("footer"))
	return b.String()
}

// message builds the complete mail (RFC 5322, plain text in UTF-8). The
// addresses were validated (ASCII, no control characters).
func message(s Settings, id, subject, body string, now time.Time) []byte {
	var b bytes.Buffer
	domain := s.From[strings.LastIndexByte(s.From, '@')+1:]
	for _, h := range [][2]string{
		{"From", "hamstor <" + s.From + ">"},
		{"To", strings.Join(s.Recipients, ",\r\n ")},
		{"Subject", mime.QEncoding.Encode("utf-8", strings.Map(noControl, subject))},
		{"Date", now.Format(time.RFC1123Z)},
		{"Message-ID", "<" + id + "@" + domain + ">"},
		{"Auto-Submitted", "auto-generated"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "quoted-printable"},
	} {
		b.WriteString(h[0] + ": " + h[1] + "\r\n")
	}
	b.WriteString("\r\n")
	w := quotedprintable.NewWriter(&b)
	_, _ = w.Write([]byte(strings.ReplaceAll(body, "\n", "\r\n"))) // bytes.Buffer never fails
	_ = w.Close()
	return b.Bytes()
}

func noControl(r rune) rune {
	if r < 0x20 || r == 0x7f {
		return ' '
	}
	return r
}
