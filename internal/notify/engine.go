// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strings"
	"time"
)

// maxReadable bounds the list of drives seen with readable data.
const maxReadable = 256

// state is the content of the state file. All methods need the service's
// lock; they do no I/O.
type state struct {
	Version    int                   `json:"version"`
	Conditions map[string]*condition `json:"conditions"`
	Readable   map[string]knownDrive `json:"readable_drives"`
	// Pending notifications wait for BatchWindow since PendingSince.
	Pending      []item    `json:"pending,omitempty"`
	PendingSince time.Time `json:"pending_since,omitzero"`
	Outbox       []outMail `json:"outbox,omitempty"`
	// Sent holds the times of the mails of the last hour, Suppressed the
	// number of notifications dropped since then.
	Sent       []time.Time `json:"sent,omitempty"`
	Suppressed int         `json:"suppressed,omitempty"`
}

func newState() state {
	return state{Version: stateVersion, Conditions: map[string]*condition{}, Readable: map[string]knownDrive{}}
}

// afterLoad prepares a state read from disk: problems that were not
// confirmed yet start over, and times in the future (clock set back) must
// not block anything.
func (st *state) afterLoad(now time.Time) {
	if st.Conditions == nil {
		st.Conditions = map[string]*condition{}
	}
	if st.Readable == nil {
		st.Readable = map[string]knownDrive{}
	}
	clamp := func(t *time.Time) {
		if t.After(now) {
			*t = now
		}
	}
	for id, c := range st.Conditions {
		if c == nil || !c.Raised {
			delete(st.Conditions, id)
			continue
		}
		c.WorseSince, c.GoneSince = time.Time{}, time.Time{}
		clamp(&c.Notified)
	}
	clamp(&st.PendingSince)
	for i := range st.Sent {
		clamp(&st.Sent[i])
	}
	for i := range st.Outbox {
		clamp(&st.Outbox[i].NextAttempt)
	}
}

// mailable reports whether the settings want mails about the condition.
func mailable(s Settings, c *condition) bool {
	if !s.Enabled {
		return false
	}
	switch c.Type {
	case TypePoolState, TypePoolErrors:
		return s.Groups.Pools
	case TypeDriveHealth, TypeDriveTemp:
		return s.Groups.Drives && (s.IncludeUSB || !c.USB)
	case TypeDriveUnreadable:
		return s.Groups.SmartUnreadable && (s.IncludeUSB || !c.USB)
	case TypeSnapshotMissing, TypeSnapshotRetention, TypeSnapshotOrphaned:
		return s.Groups.Snapshots
	case TypeMemoryErrors:
		return s.Groups.Memory
	}
	return false
}

// apply updates the conditions of the given types from one complete check
// and returns the resulting events (Type is a Kind* value).
func (st *state) apply(types []string, list []observation, s Settings, now time.Time) []Event {
	var events []Event
	event := func(kind string, c *condition) {
		a := c.Alert
		events = append(events, Event{Time: now, Type: kind, Alert: &a})
	}
	seen := map[string]bool{}
	for _, o := range list {
		id := o.id()
		seen[id] = true
		c := st.Conditions[id]
		if c != nil {
			c.GoneSince = time.Time{}
			c.Object = o.Object // kernel names can change
		}
		switch o.result {
		case isActive:
			if c == nil {
				n := o.condition
				n.Since = now
				st.Conditions[id] = &n
				continue
			}
			if !c.Raised {
				c.take(o)
				if now.Sub(c.Since) >= debounceOf(c.Type) {
					c.Raised = true
					event(KindRaised, c)
				}
				continue
			}
			if !worse(c, o) {
				c.take(o)
				c.WorseSince = time.Time{}
				continue
			}
			if c.WorseSince.IsZero() {
				c.WorseSince = now
			}
			if now.Sub(c.WorseSince) >= debounceOf(c.Type) {
				c.take(o)
				c.WorseSince = time.Time{}
				event(KindWorsened, c)
				// Not mailed yet: queueDue sends it as a new alert.
				if !c.Notified.IsZero() && mailable(s, c) {
					st.queue(KindWorsened, c, now)
				}
			}
		case isClear:
			if c != nil {
				st.remove(id, KindCleared, s, now, event)
			}
		}
	}
	for _, id := range sortedKeys(st.Conditions) {
		c := st.Conditions[id]
		if seen[id] || !slices.Contains(types, c.Type) {
			continue
		}
		if !c.Raised {
			delete(st.Conditions, id)
			continue
		}
		if c.GoneSince.IsZero() {
			c.GoneSince = now
		}
		if now.Sub(c.GoneSince) >= Debounce {
			st.remove(id, KindGone, s, now, event)
		}
	}
	return events
}

// take copies what the check found and keeps the history.
func (c *condition) take(o observation) {
	// A drive that is missing after a restart is not known any more; its
	// vdev still has the same GUID.
	for i, d := range o.Devices {
		for _, old := range c.Devices {
			if d.Name == "" && !d.Group && d.GUID != "" && d.GUID == old.GUID {
				o.Devices[i].Name, o.Devices[i].SerialEnd = old.Name, old.SerialEnd
			}
		}
	}
	c.Severity, c.Reasons, c.Devices = o.Severity, o.Reasons, o.Devices
	c.Object, c.Model, c.Places, c.USB = o.Object, o.Model, o.Places, o.USB
	if o.SerialEnd != "" {
		c.SerialEnd = o.SerialEnd
	}
}

// worse reports whether o is worth a mail of its own: a higher severity or
// a new kind of finding, but not a counter that keeps rising. Uncorrectable
// memory errors are the exception: each new one may have damaged data.
func worse(c *condition, o observation) bool {
	if o.Severity == SeverityCritical && c.Severity != SeverityCritical {
		return true
	}
	if c.Type == TypeMemoryErrors {
		return memoryErrors(o.Reasons) > memoryErrors(c.Reasons)
	}
	switch c.Type {
	case TypeDriveHealth, TypePoolErrors, TypeSnapshotMissing, TypeSnapshotRetention:
	default:
		return false
	}
	for _, r := range o.Reasons {
		if !slices.ContainsFunc(c.Reasons, func(old Reason) bool { return old.id() == r.id() }) {
			return true
		}
	}
	return false
}

// reportedOnce: no reminders for what can stay as it is, e.g. a hold that
// keeps a snapshot on purpose.
func reportedOnce(typ string) bool {
	return typ == TypeSnapshotRetention || typ == TypeSnapshotOrphaned
}

func (st *state) remove(id, kind string, s Settings, now time.Time, event func(string, *condition)) {
	c := st.Conditions[id]
	delete(st.Conditions, id)
	if !c.Raised {
		return
	}
	event(kind, c)
	if !c.Notified.IsZero() && mailable(s, c) {
		st.queue(kind, c, now)
	}
}

func (st *state) queue(kind string, c *condition, now time.Time) {
	if len(st.Pending) == 0 {
		st.PendingSince = now
	}
	c.Notified, c.Undelivered = now, false
	st.Pending = append(st.Pending, item{Kind: kind, Time: now, Condition: *c})
}

// queueDue queues alerts that were not mailed yet and reminders. It reports
// whether anything was queued.
func (st *state) queueDue(s Settings, now time.Time) bool {
	n := len(st.Pending)
	for _, id := range sortedKeys(st.Conditions) {
		c := st.Conditions[id]
		switch {
		case !c.Raised || !mailable(s, c):
		case c.Notified.IsZero():
			st.queue(KindRaised, c, now)
		case now.Sub(c.Notified) >= s.reminder() && (!reportedOnce(c.Type) || c.Undelivered):
			st.queue(KindReminder, c, now)
		}
	}
	return len(st.Pending) > n
}

// batch turns the pending notifications into a mail once BatchWindow has
// passed. Beyond MaxMailsPerHour they are dropped and only counted; the
// next mail then names the number, or a mail of its own if there is
// nothing else to say. It returns the events and whether st changed.
func (st *state) batch(now time.Time) ([]Event, bool) {
	old := len(st.Sent)
	st.Sent = slices.DeleteFunc(st.Sent, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	changed := len(st.Sent) != old
	due := len(st.Pending) > 0 && now.Sub(st.PendingSince) >= BatchWindow
	if len(st.Sent) >= MaxMailsPerHour {
		if !due {
			return nil, changed
		}
		var events []Event
		if st.Suppressed == 0 {
			events = []Event{{Time: now, Type: EventMailSuppressed}}
		}
		st.Suppressed += len(st.Pending)
		st.Pending = nil
		return events, true
	}
	if !due && (st.Suppressed == 0 || len(st.Pending) > 0) {
		return nil, changed
	}
	st.Outbox = append(st.Outbox, outMail{ID: newMailID(), Created: now, Items: st.Pending, Suppressed: st.Suppressed, NextAttempt: now})
	st.Sent = append(st.Sent, now)
	st.Pending, st.Suppressed = nil, 0
	return nil, true
}

// dueMail returns the index of the next mail to send, or -1.
func (st *state) dueMail(now time.Time) int {
	return slices.IndexFunc(st.Outbox, func(m outMail) bool { return !m.NextAttempt.After(now) })
}

// attempted records the result of an attempt to send the mail with the
// given ID. It returns the event for a sent mail or a final failure.
func (st *state) attempted(id string, rejected int, sendErr *SendError, now time.Time) *Event {
	i := slices.IndexFunc(st.Outbox, func(m outMail) bool { return m.ID == id })
	if i < 0 {
		return nil // dropped meanwhile (notifications switched off)
	}
	m := &st.Outbox[i]
	m.Attempts++
	count := len(m.Items)
	if sendErr != nil && m.Attempts <= len(retryDelays) {
		m.NextAttempt = now.Add(retryDelays[m.Attempts-1])
		return nil
	}
	ev := &Event{Time: now, Type: EventMailSent, Count: count, Rejected: rejected}
	if sendErr != nil {
		ev = &Event{Time: now, Type: EventMailFailed, Count: count, Error: sendErr.Code, Message: sendErr.Message}
		st.undelivered(m.Items)
	}
	st.Outbox = slices.Delete(st.Outbox, i, i+1)
	return ev
}

// undelivered marks the alerts of items that were given up. They are mailed
// again with the next reminder, or when the settings are saved.
func (st *state) undelivered(items []item) {
	for _, it := range items {
		if c := st.Conditions[it.Condition.id()]; c != nil {
			c.Undelivered = true
		}
	}
}

// settingsChanged drops everything queued when mails were switched off, and
// otherwise gives alerts whose mail failed a new chance.
func (st *state) settingsChanged(s Settings) {
	if !s.Enabled {
		st.undelivered(st.Pending)
		for _, m := range st.Outbox {
			st.undelivered(m.Items)
		}
		st.Pending, st.Outbox, st.Suppressed = nil, nil, 0
		return
	}
	for _, c := range st.Conditions {
		if c.Undelivered {
			c.Notified, c.Undelivered = time.Time{}, false
		}
	}
}

// nextCheck returns when conditions of the given types need a check before
// the regular interval: a debounce in progress.
func (st *state) nextCheck(types []string, now time.Time, interval time.Duration) time.Duration {
	next := interval
	for _, c := range st.Conditions {
		if !slices.Contains(types, c.Type) {
			continue
		}
		wait := func(since time.Time, debounce time.Duration) {
			if !since.IsZero() {
				next = min(next, confirmInterval, max(since.Add(debounce).Sub(now), time.Second))
			}
		}
		if !c.Raised {
			wait(c.Since, debounceOf(c.Type))
		}
		wait(c.WorseSince, debounceOf(c.Type))
		wait(c.GoneSince, Debounce)
	}
	return next
}

// limitReadable forgets drives that are not present when the list grows
// too long.
func (st *state) limitReadable(list []observation) {
	if len(st.Readable) <= maxReadable {
		return
	}
	present := map[string]bool{}
	for _, o := range list {
		present[o.Key] = true
	}
	for k := range st.Readable {
		if !present[k] {
			delete(st.Readable, k)
		}
	}
}

// alerts returns the active alerts: critical first, then by age.
func (st *state) alerts() []Alert {
	list := []Alert{}
	for _, c := range st.Conditions {
		if c.Raised {
			list = append(list, c.Alert)
		}
	}
	slices.SortFunc(list, func(a, b Alert) int {
		if a.Severity != b.Severity {
			if a.Severity == SeverityCritical {
				return -1
			}
			return 1
		}
		if c := a.Since.Compare(b.Since); c != 0 {
			return c
		}
		return strings.Compare(a.Type+a.Object, b.Type+b.Object)
	})
	return list
}

func newMailID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return hex.EncodeToString(b)
}
