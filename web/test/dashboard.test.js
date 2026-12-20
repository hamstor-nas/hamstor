// SPDX-License-Identifier: AGPL-3.0-only

// Tests of the dashboard logic; run with "npm test" (or "make test"). Vite
// bundles the TypeScript sources, node runs the result.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { overallStatus, poolErrorCounts, sortAlerts, sortDrives, sortPools } from '../src/lib/dashboard';

const alert = (severity, object = 'tank', type = 'pool_state', since = '2026-01-01T10:00:00Z') => ({
  severity, object, type, since, reasons: [],
});
const pool = (name, health, extra = {}) => ({ name, health, ...extra });
const pools = (...list) => ({ available: true, pools: list });
const drivesOK = { available: true, drives: [] };
const overall = (input) => {
  const r = overallStatus({ alerts: [], alertsFailed: false, pools: pools(), drives: drivesOK, connectionLost: false, ...input });
  return [r.level, r.cause, ...r.gaps].filter(Boolean).join('/');
};

// Everything that makes the status incomplete.
const gaps = {
  connection: { connectionLost: true },
  alerts: { alerts: null, alertsFailed: true },
  zfs: { pools: { available: false, reason: 'zpool_not_found', pools: [] } },
  poolState: { pools: { available: true, error: 'command_failed', pools: [] } },
  smart: { drives: { available: false, reason: 'smartctl_not_found', drives: [] } },
  driveList: { drives: { available: true, error: 'list_failed', drives: [] } },
};

test('overall status: fine', () => {
  assert.equal(overall({}), 'good');
  assert.equal(overall({ pools: pools(pool('a', 'ONLINE')) }), 'good');
});

test('overall status: warning and critical', () => {
  assert.equal(overall({ alerts: [alert('warning')] }), 'warning/alerts');
  assert.equal(overall({ alerts: [alert('warning'), alert('critical')] }), 'critical/alerts');
  // A pool state counts at once, before the alert is raised.
  assert.equal(overall({ pools: pools(pool('a', 'ONLINE'), pool('b', 'DEGRADED')) }), 'warning/pools');
  assert.equal(overall({ pools: pools(pool('a', 'FAULTED'), pool('b', 'DEGRADED')) }), 'critical/pools');
  // The worse of the two wins, alerts first when equal.
  assert.equal(overall({ alerts: [alert('warning')], pools: pools(pool('a', 'SUSPENDED')) }), 'critical/pools');
  assert.equal(overall({ alerts: [alert('critical')], pools: pools(pool('a', 'DEGRADED')) }), 'critical/alerts');
  assert.equal(overall({ alerts: [alert('warning')], pools: pools(pool('a', 'DEGRADED')) }), 'warning/alerts');
});

test('overall status: incomplete when a source is missing', () => {
  for (const [gap, input] of Object.entries(gaps)) assert.equal(overall(input), `incomplete/${gap}`);
  assert.equal(overall({ pools: { available: false, reason: 'module_not_loaded', pools: [] } }), 'incomplete/zfs');
  assert.equal(
    overall({ pools: { available: true, error: 'command_failed', stale_since: 'x', pools: [pool('a', 'ONLINE')] } }),
    'incomplete/poolState',
  );
  assert.equal(overall({ pools: pools(pool('a', 'NEW_STATE')) }), 'incomplete/poolState');
  // Several at once are all named.
  assert.equal(overall({ ...gaps.alerts, ...gaps.zfs, ...gaps.smart }), 'incomplete/alerts/zfs/smart');
});

test('overall status: incomplete when S.M.A.R.T. data cannot be read from any drive', () => {
  const list = (...drives) => ({ drives: { available: true, drives } });
  const none = ['unsupported', 'no_data', 'error'].map((s, i) => drive(`sd${i}`, s, 'unknown'));
  const asleep = (id) => drive(id, 'standby', 'unknown');
  const pending = (id) => drive(id, 'pending', 'unknown');
  for (const d of none) assert.equal(overall(list(d)), 'incomplete/noSmartData', d.smart.state);
  assert.equal(overall(list(...none)), 'incomplete/noSmartData');
  // All asleep, e.g. at night; one asleep and the rest without data.
  assert.equal(overall(list(asleep('sda'), asleep('sdb'))), 'good');
  assert.equal(overall(list(asleep('sda'), ...none)), 'good');
  // Not read yet after the start.
  assert.equal(overall(list(pending('sda'), pending('sdb'))), 'good');
  assert.equal(overall(list(pending('sda'), ...none)), 'good');
  // One readable drive is enough.
  for (const health of ['ok', 'warning', 'critical']) {
    assert.equal(overall(list(drive('sdz', 'ok', health), ...none)), 'good', health);
  }
  assert.equal(overall(list()), 'good', 'no drives');
  // A known problem and the other gaps stay visible.
  assert.equal(overall({ ...list(none[0]), alerts: [alert('warning')] }), 'warning/alerts');
  assert.equal(overall({ ...list(none[0]), ...gaps.zfs }), 'incomplete/zfs/noSmartData');
});

test('overall status: a known problem wins over every gap', () => {
  for (const severity of ['warning', 'critical']) {
    for (const [gap, input] of Object.entries(gaps)) {
      // With "alerts", these are the ones known from the live stream.
      assert.equal(overall({ ...input, alerts: [alert(severity)] }), `${severity}/alerts`, gap);
    }
  }
  for (const gap of ['connection', 'alerts', 'smart', 'driveList']) {
    assert.equal(overall({ ...gaps[gap], pools: pools(pool('a', 'DEGRADED')) }), 'warning/pools', gap);
    assert.equal(overall({ ...gaps[gap], pools: pools(pool('a', 'FAULTED')) }), 'critical/pools', gap);
  }
  const stale = { available: true, error: 'command_failed', stale_since: 'x', pools: [pool('a', 'DEGRADED')] };
  assert.equal(overall({ pools: stale }), 'warning/pools');
});

test('overall status: never fine while loading', () => {
  for (const input of [{ alerts: null }, { pools: null }, { drives: null }]) {
    assert.equal(overall(input), 'loading');
    assert.equal(overall({ ...input, connectionLost: true }), 'incomplete/connection');
  }
  assert.equal(overall({ drives: null, alerts: [alert('warning')] }), 'warning/alerts');
});

test('alerts: critical first, then the oldest', () => {
  const list = [
    alert('warning', 'w-new', 'pool_state', '2026-01-03T00:00:00Z'),
    alert('critical', 'c-new', 'pool_state', '2026-01-03T00:00:00Z'),
    alert('warning', 'w-old', 'pool_state', '2026-01-01T00:00:00+01:00'),
    alert('critical', 'c-old', 'pool_state', '2026-01-02T00:00:00Z'),
  ];
  assert.deepEqual(sortAlerts(list).map((a) => a.object), ['c-old', 'c-new', 'w-old', 'w-new']);
  assert.equal(list[0].object, 'w-new', 'the input is not changed');
});

test('pools: problems first, then by name', () => {
  const list = [pool('b', 'ONLINE'), pool('a', 'ONLINE'), pool('z', 'DEGRADED'), pool('y', 'FAULTED')];
  assert.deepEqual(sortPools(list).map((p) => p.name), ['y', 'z', 'a', 'b']);
});

const drive = (id, smart = 'ok', health = 'ok') => ({ id, smart: { state: smart }, health: { state: health, reasons: [] } });

test('drives: problems first, then by name', () => {
  const list = [
    drive('sdaa'), drive('sdb'), drive('sda', 'standby', 'unknown'), drive('sdc', 'unsupported', 'unknown'),
    drive('sdd', 'no_data', 'unknown'), drive('sde', 'ok', 'critical'), drive('sdf', 'ok', 'warning'), drive('sdg', 'error', 'unknown'),
  ];
  assert.deepEqual(sortDrives(list, []).map((d) => d.id), ['sde', 'sdd', 'sdf', 'sdg', 'sda', 'sdb', 'sdc', 'sdaa']);
});

test('drives: an active alert counts, also for a sleeping drive', () => {
  const list = [drive('sda'), drive('sdb', 'standby', 'unknown'), drive('sdc')];
  const alerts = [alert('critical', 'sdb', 'drive_health'), alert('critical', 'sdc', 'pool_state')]; // a pool named sdc
  assert.deepEqual(sortDrives(list, alerts).map((d) => d.id), ['sdb', 'sda', 'sdc']);
});

test('pool errors: devices, groups only when devices have none', () => {
  const vdev = (r, w, c, children) => ({ read_errors: r, write_errors: w, checksum_errors: c, children });
  const p = (...vdevs) => pool('a', 'ONLINE', { vdev_groups: [{ class: 'data', vdevs }] });
  assert.equal(poolErrorCounts(pool('a', 'ONLINE')), null);
  assert.equal(poolErrorCounts(p(vdev(0, 0, 0, [vdev(0, null, 0)]))), null);
  assert.deepEqual(poolErrorCounts(p(vdev(0, 0, 9, [vdev(1, 0, 2), vdev(0, 3, 0)]))), { read: 1, write: 3, checksum: 2 });
  assert.deepEqual(poolErrorCounts(p(vdev(0, 0, 4, [vdev(0, 0, 0)]))), { read: 0, write: 0, checksum: 4 });
});
