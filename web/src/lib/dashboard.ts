// SPDX-License-Identifier: AGPL-3.0-only

// Logic of the dashboard: the overall status and the order of the rows.
// Pure functions without UI, tested in web/test/dashboard.test.js.

import { driveStatusLevel, withoutSmartData, type Drive, type DriveStatus } from './drives';
import type { Alert } from './notifications';
import { healthLevel, healthRank, type Level, type Pool, type PoolStatus, type Vdev } from './pools';

/** What the overall status is based on; null: not loaded yet. */
export interface OverallInput {
  alerts: Alert[] | null;
  /** The active alerts could not be loaded. */
  alertsFailed: boolean;
  pools: PoolStatus | null;
  drives: DriveStatus | null;
  /** The live connection is lost: all values may be out of date. */
  connectionLost: boolean;
}

/** A source that is missing, so that something is not being monitored. */
export type Gap = 'connection' | 'alerts' | 'zfs' | 'poolState' | 'smart' | 'driveList' | 'noSmartData';

export interface Overall {
  level: 'good' | 'incomplete' | 'warning' | 'critical' | 'loading';
  /** What a warning or critical status comes from. */
  cause?: 'alerts' | 'pools';
  /** Why the status is incomplete, the most important first. */
  gaps: Gap[];
}

const rank: Record<Level, number> = { good: 0, unknown: 1, warning: 2, critical: 3 };

/**
 * The overall status. Problems come from the active alerts and the pool
 * states; a known problem always wins. "Good" needs every source to be
 * available (live connection, alerts, pools, drives), otherwise the status is
 * incomplete. So it is when there are drives and none of them gives S.M.A.R.T.
 * data. Display only: no alert is derived from this.
 */
export function overallStatus(input: OverallInput): Overall {
  const { alerts, pools, drives } = input;

  let alertLevel: Level = 'good';
  for (const a of alerts ?? []) {
    if (rank[a.severity] > rank[alertLevel]) alertLevel = a.severity;
  }
  let poolLevel: Level = 'good';
  for (const p of pools?.pools ?? []) {
    const l = healthLevel(p.health);
    if (rank[l] > rank[poolLevel]) poolLevel = l;
  }
  if (alertLevel === 'critical' || (alertLevel === 'warning' && poolLevel !== 'critical')) {
    return { level: alertLevel, cause: 'alerts', gaps: [] };
  }
  if (poolLevel === 'critical' || poolLevel === 'warning') return { level: poolLevel, cause: 'pools', gaps: [] };

  const gaps: Gap[] = [];
  if (input.connectionLost) gaps.push('connection');
  if (input.alertsFailed) gaps.push('alerts');
  if (pools && !pools.available) gaps.push('zfs');
  else if (pools?.error || poolLevel === 'unknown') gaps.push('poolState');
  if (drives && !drives.available) gaps.push('smart');
  else if (drives?.error) gaps.push('driveList');
  // A drive that is asleep or was not read yet is neutral: no gap.
  else if (drives && drives.drives.length > 0 && drives.drives.every(withoutSmartData)) gaps.push('noSmartData');
  if (gaps.length > 0) return { level: 'incomplete', gaps };

  if (alerts === null || pools === null || drives === null) return { level: 'loading', gaps };
  return { level: 'good', gaps };
}

/** Critical alerts first, then warnings; the oldest first within each. */
export function sortAlerts(alerts: Alert[]): Alert[] {
  return [...alerts].sort(
    (a, b) =>
      rank[b.severity] - rank[a.severity] ||
      Date.parse(a.since) - Date.parse(b.since) ||
      a.object.localeCompare(b.object) ||
      a.type.localeCompare(b.type),
  );
}

/** Pools with problems first, then by name. */
export function sortPools(pools: Pool[]): Pool[] {
  return [...pools].sort((a, b) => healthRank(b.health) - healthRank(a.health) || a.name.localeCompare(b.name));
}

/**
 * Drives with problems first, then by name (sda, sdb, ..., sdaa). A problem
 * is a bad state or an active alert, e.g. of a drive that sleeps now.
 */
export function sortDrives(drives: Drive[], alerts: Alert[]): Drive[] {
  const alerted = new Map<string, number>();
  for (const a of alerts) {
    if (a.type.startsWith('drive_')) alerted.set(a.object, Math.max(alerted.get(a.object) ?? 0, rank[a.severity]));
  }
  const problem = (d: Drive) => {
    const r = Math.max(rank[driveStatusLevel(d)], alerted.get(d.id) ?? 0);
    return r >= rank.warning ? r : 0; // asleep or without S.M.A.R.T. is no problem
  };
  return [...drives].sort(
    (a, b) =>
      problem(b) - problem(a) ||
      a.id.length - b.id.length ||
      a.id.localeCompare(b.id, 'en', { numeric: true }),
  );
}

export interface ErrorCounts {
  read: number;
  write: number;
  checksum: number;
}

/**
 * Read, write and checksum errors of a pool, or null if there are none: the
 * sum of its devices, or of the groups when only those have errors (as in
 * internal/notify).
 */
export function poolErrorCounts(pool: Pool): ErrorCounts | null {
  const devices = { read: 0, write: 0, checksum: 0 };
  const groups = { read: 0, write: 0, checksum: 0 };
  const walk = (vdevs: Vdev[]): void => {
    for (const v of vdevs) {
      const sum = v.children?.length ? groups : devices;
      sum.read += v.read_errors ?? 0;
      sum.write += v.write_errors ?? 0;
      sum.checksum += v.checksum_errors ?? 0;
      walk(v.children ?? []);
    }
  };
  for (const g of pool.vdev_groups ?? []) walk(g.vdevs);
  for (const c of [devices, groups]) {
    if (c.read + c.write + c.checksum > 0) return c;
  }
  return null;
}
