// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
)

// The scheduler for automatic snapshots. All slots are at full hours, so once
// per hour, and once at the start, it looks at every policy that is on: a
// class whose current slot has no snapshot yet is due. That one rule covers
// the regular snapshots, a restart, a jump of the clock and another try after
// a failure. All classes that are due share one snapshot. Then expired
// snapshots are deleted.
//
// The policies of a pool run one after the other under the lock of the pool,
// on a state read just then. zfs never gets -r, -R, -f or -d.

const (
	// clockCheck is the longest sleep: the clock can be changed meanwhile.
	clockCheck = time.Minute
	// busyRetry is how often a pool that is busy or not there is tried
	// again, busyLimit how long until that counts as skipped.
	busyRetry = 15 * time.Second
	busyLimit = 10 * time.Minute
	// minFreePercent: below it, no snapshot is made.
	minFreePercent = 5
	// maxDeletes and maxFailures bound one go of retention, because the
	// pool is locked meanwhile.
	maxDeletes  = 50
	maxFailures = 5
)

// Audit actions of the scheduler.
const (
	AuditAutoCreate  = "zfs.snapshot.auto.create"
	AuditAutoDestroy = "zfs.snapshot.auto.destroy"
	// auditActor is recorded next to the user "system".
	auditActor = "scheduler"
)

// Codes for a snapshot that was not made, besides those of the actions.
const (
	CodePoolNotOnline = "pool_not_online"
	CodeLowSpace      = "low_space"
)

// autoSnapshotName is the name of an automatic snapshot: the highest class
// and the local time of the server.
func autoSnapshotName(dataset, class string, at time.Time) string {
	return dataset + "@" + autoPrefix + class + "-" + at.Format("20060102-150405")
}

// Run makes and deletes snapshots until ctx ends.
func (p *Policies) Run(ctx context.Context) {
	for ctx.Err() == nil {
		t := time.NewTimer(p.tick(ctx))
		select {
		case <-ctx.Done():
		case <-t.C:
		case <-p.wake:
		}
		t.Stop()
	}
}

// tick does what is to do now and returns how long to sleep.
func (p *Policies) tick(ctx context.Context) time.Duration {
	p.mu.Lock()
	if hour := startOfHour(p.now()); !hour.Equal(p.hour) {
		p.hour = hour
		for _, pol := range p.list {
			if pol.Enabled {
				p.pending[pol.ID] = true
			}
		}
	}
	p.more = false
	pools := map[string][]Policy{}
	var names []string
	for _, pol := range p.list {
		if !p.pending[pol.ID] {
			continue
		}
		pool, _, _ := strings.Cut(pol.Dataset, "/")
		if pools[pool] == nil {
			names = append(names, pool)
		}
		pools[pool] = append(pools[pool], pol)
	}
	p.mu.Unlock()

	for _, pool := range names {
		if ctx.Err() != nil {
			break
		}
		p.servePool(ctx, pool, pools[pool])
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	switch now := p.now(); {
	case p.more:
		return time.Second
	case len(p.pending) > 0:
		return busyRetry
	default:
		return max(min(nextSlot(ClassHourly, now).Sub(now), clockCheck), time.Millisecond)
	}
}

// update changes the state of a policy, unless it was removed or switched off
// meanwhile, and saves it.
func (p *Policies) update(pol Policy, f func(st *policyState)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.findLocked(pol.Dataset)
	if now == nil || now.ID != pol.ID || !now.Enabled {
		return
	}
	f(p.states[pol.ID])
	p.saveStatesLocked()
}

// finished: nothing left to do before the next full hour, unless the policy
// was changed meanwhile.
func (p *Policies) finished(pol Policy) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if now := p.findLocked(pol.Dataset); now == nil || *now == pol {
		delete(p.pending, pol.ID)
	}
	if st := p.states[pol.ID]; st != nil {
		st.waiting = time.Time{}
	}
}

// dueClasses returns the classes whose current slot has no snapshot yet. Only
// snapshots in the time of the slot count: one from a clock that was ahead
// does not.
func (p *Policies) dueClasses(pol Policy, snaps []Snapshot, now time.Time) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.states[pol.ID]
	if st == nil {
		return nil
	}
	var due []string
	for _, c := range pol.classes() {
		slot := currentSlot(c, now)
		if st.handled[c].Equal(slot) {
			continue
		}
		end := nextSlot(c, slot)
		if slices.ContainsFunc(snaps, func(s Snapshot) bool {
			return s.managedBy(pol) && slices.Contains(s.Classes, c) && !s.Creation.Before(slot) && s.Creation.Before(end)
		}) {
			st.done(c, slot)
			continue
		}
		due = append(due, c)
	}
	return due
}

// servePool runs the policies of one pool.
func (p *Policies) servePool(ctx context.Context, name string, policies []Policy) {
	a := p.a
	if !a.lock(name) {
		p.wait(policies, CodeActionInProgress)
		return
	}
	lock := &handover{unlock: func() { a.unlock(name) }}
	defer lock.release()

	// A stop of the service does not interrupt a command.
	base := context.WithoutCancel(ctx)
	read := func() (pool Pool, set *datasetSet, err error) {
		c, cancel := context.WithTimeout(base, 2*DefaultTimeout)
		defer cancel()
		if pool, err = a.currentPool(c, name); err != nil {
			return
		}
		if set, err = a.datasetsNow(c); err == nil {
			err = a.snapshotsKnown(set)
		}
		return
	}
	pool, set, err := read()
	if err != nil {
		code := asActionError(err).code
		if code == CodePoolNotFound || code == CodeUnavailable {
			p.wait(policies, code) // e.g. not imported yet after a start
			return
		}
		result, detail := RunFailed, ""
		if c, d := poolBlocks(pool); pool.Name != "" && c == CodePoolNotOnline {
			result, code, detail = RunSkipped, c, d // the likely cause
		}
		for _, pol := range policies {
			p.missed(pol, result, code, detail, p.dueClasses(pol, nil, p.now()))
			p.finished(pol)
		}
		return
	}
	blockedBy, detail := poolBlocks(pool)

	created := false
	var present []Policy
	for _, pol := range policies {
		if ctx.Err() != nil {
			return
		}
		d, err := filesystem(set, pol.Dataset, CodeDatasetNotFound)
		if d == nil {
			p.lost(pol, asActionError(err).code)
			p.finished(pol)
			continue
		}
		present = append(present, pol)
		now := p.now()
		due := p.dueClasses(pol, set.snapshots[pol.Dataset], now)
		p.update(pol, func(st *policyState) {
			st.Orphaned = false
			st.Missing = st.Missing && len(due) > 0
		})
		switch {
		case len(due) == 0 || !p.current(pol):
		case blockedBy != "":
			p.missed(pol, RunSkipped, blockedBy, detail, due)
		default:
			ok := p.create(base, lock, pol, set, due, now)
			created = created || ok
			if lock.stuck() {
				return // given up; the pool stays locked until it ends
			}
		}
	}

	if created {
		defer a.refresh()
		if pool, set, err = read(); err != nil {
			a.log.Warn("retention of automatic snapshots postponed", "pool", name, "error", err)
		}
		blockedBy, _ = poolBlocks(pool)
	}
	// Deleting is fine, and helps, if there is not enough free space.
	retain := err == nil && (blockedBy == "" || blockedBy == CodeLowSpace)
	left := maxDeletes
	for _, pol := range present {
		if ctx.Err() != nil {
			return
		}
		if retain && !p.retain(base, lock, pol, set.snapshots[pol.Dataset], &left) {
			if lock.stuck() {
				return
			}
			continue // the rest follows soon
		}
		p.finished(pol)
	}
}

// poolBlocks says why no snapshot may be made in a pool, or "". A DEGRADED
// pool is fully usable.
func poolBlocks(p Pool) (code, detail string) {
	switch {
	case p.ReadOnly:
		return CodePoolReadOnly, ""
	case p.Health != HealthOnline && p.Health != HealthDegraded:
		return CodePoolNotOnline, p.Health
	case p.Size == 0 || p.Free < p.Size/100*minFreePercent:
		return CodeLowSpace, strconv.FormatUint(p.Free/max(p.Size/100, 1), 10)
	}
	return "", ""
}

// wait leaves the policies for another try soon. If the pool stays busy or
// missing, what is due counts as skipped until the next full hour.
func (p *Policies) wait(policies []Policy, code string) {
	now := p.now()
	for _, pol := range policies {
		p.mu.Lock()
		st := p.states[pol.ID]
		over := false
		if st != nil {
			if st.waiting.IsZero() || st.waiting.After(now) {
				st.waiting = now
			}
			over = now.Sub(st.waiting) >= busyLimit
		}
		p.mu.Unlock()
		if over {
			p.missed(pol, RunSkipped, code, "", p.dueClasses(pol, nil, now))
			p.finished(pol)
		}
	}
}

// missed records that there is no snapshot. A problem that lasts is logged
// and audited once, not at every try.
func (p *Policies) missed(pol Policy, result, code, detail string, due []string) {
	if len(due) == 0 {
		return
	}
	news := false
	p.update(pol, func(st *policyState) {
		news = !st.Missing || st.LastRun == nil || st.LastRun.Code != code
		st.Missing = true
		st.LastRun = &PolicyRun{Time: p.now().UTC(), Result: result, Classes: due, Code: code, Detail: detail}
	})
	if news {
		p.log.Warn("no automatic snapshot", "dataset", pol.Dataset, "result", result, "reason", code, "detail", detail)
		p.record(AuditAutoCreate, pol.Dataset, due, &actionError{status: http.StatusConflict, code: code, message: detail, refused: result == RunSkipped})
	}
}

// lost records that the dataset is gone; its policy stays.
func (p *Policies) lost(pol Policy, code string) {
	news := false
	p.update(pol, func(st *policyState) {
		news = !st.Orphaned
		st.Orphaned, st.Missing, st.Blocked = true, false, nil
	})
	if news {
		p.log.Warn("the dataset of a snapshot policy does not exist any more", "dataset", pol.Dataset, "reason", code)
	}
}

func (p *Policies) record(action, target string, classes []string, err error) {
	var ae *actionError
	p.a.audit.Record(audit.Entry{User: audit.SystemUser, Action: action, Target: target, Err: err, Refused: errors.As(err, &ae) && ae.refused,
		Details: []slog.Attr{slog.String("actor", auditActor), slog.String("classes", strings.Join(classes, ","))}})
}

// create makes one snapshot for all classes that are due.
func (p *Policies) create(base context.Context, lock *handover, pol Policy, set *datasetSet, due []string, now time.Time) bool {
	// The same time can come twice: when the clocks go back, or when the
	// clock was corrected.
	at := now
	name := autoSnapshotName(pol.Dataset, due[0], at)
	for i := 0; i < 100 && set.findSnapshot(name) != nil; i++ {
		at = at.Add(time.Second)
		name = autoSnapshotName(pol.Dataset, due[0], at)
	}
	args := []string{"snapshot", "-o", autoProp + "=" + pol.ID, "-o", autoClassesProp + "=" + strings.Join(due, ","), name}
	if err := p.run(base, lock, AuditAutoCreate, name, due, args); err != nil {
		p.update(pol, func(st *policyState) {
			st.Missing = true
			st.LastRun = &PolicyRun{Time: p.now().UTC(), Result: RunFailed, Classes: due, Code: err.code, Detail: err.message}
		})
		return false
	}
	p.update(pol, func(st *policyState) {
		for _, c := range due {
			st.done(c, currentSlot(c, now))
		}
		st.Missing = false
		st.LastRun = &PolicyRun{Time: p.now().UTC(), Result: RunCreated, Classes: due, Snapshot: name}
	})
	return true
}

// retain deletes the expired snapshots of a policy; snaps are those of its
// dataset as they are now. It reports whether it is done; left is how many may
// still be deleted in this go.
func (p *Policies) retain(base context.Context, lock *handover, pol Policy, snaps []Snapshot, left *int) bool {
	free, blocked := splitBlocked(expired(pol, snaps))
	done, failures, deleted := true, 0, false
	for _, s := range free {
		// The policy can change at any time, e.g. to keep more.
		if !p.current(pol) || failures >= maxFailures {
			break
		}
		if *left == 0 {
			done = false
			p.mu.Lock()
			p.more = true
			p.mu.Unlock()
			break
		}
		*left--
		err := p.run(base, lock, AuditAutoDestroy, s.Name, s.Classes, []string{"destroy", s.Name})
		if err == nil || err.code == CodeSnapshotNotFound {
			deleted = true
			continue
		}
		failures++
		blocked = append(blocked, BlockedSnapshot{Snapshot: s.Name, Code: err.code, Message: err.message})
		if lock.stuck() {
			done = false
			break
		}
	}
	p.update(pol, func(st *policyState) { st.Blocked = blocked })
	if deleted {
		p.a.refresh()
	}
	return done
}

// run runs one zfs command and records it.
func (p *Policies) run(base context.Context, lock *handover, action, snapshot string, classes, args []string) *actionError {
	if !ValidSnapshotName(snapshot) { // cannot happen: checked before
		return reject(http.StatusBadRequest, CodeInvalidSnapshotName)
	}
	lock.running()
	_, err := p.a.executeProgram(base, p.svc.zfsPath, action, slog.String("dataset", snapshot), args, snapshotTimeout, mapSnapshotError, lock.ended)
	p.record(action, snapshot, classes, err)
	if err == nil {
		return nil
	}
	return mapSnapshotError(err)
}
