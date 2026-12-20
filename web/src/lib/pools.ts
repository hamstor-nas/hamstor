// SPDX-License-Identifier: AGPL-3.0-only

// Types of the pool API (GET /api/pools, GET /api/pools/{name} and the
// "pools" server-sent event) and helpers to classify their values.

export interface PoolStatus {
  available: boolean;
  reason?: 'zpool_not_found' | 'module_not_loaded' | string;
  error?: 'command_failed' | string;
  /** With error: pools are the last good result, read at this time. */
  stale_since?: string;
  /** 'unknown' if the root pool detection (findmnt) failed. */
  root_pool_status?: 'detected' | 'unknown';
  pools: Pool[];
}

export interface Pool {
  name: string;
  health: string;
  size: number;
  allocated: number;
  free: number;
  fragmentation: number | null;
  capacity: number;
  /** Imported read-only: no write actions. */
  read_only: boolean;
  /** State of the pool feature; see onMeansLz4 in datasets.ts. */
  lz4_compress: 'enabled' | 'active' | 'disabled' | 'unknown';
  is_root_pool: boolean;
  scan: Scan;
  /** "status" and "action" from zpool status: English free text from ZFS,
   *  only present when ZFS reports a problem. Show as plain text. */
  status?: string;
  action?: string;
  data_errors: number | null;
  vdev_groups?: VdevGroup[];
}

export interface Scan {
  function: 'none' | 'scrub' | 'resilver' | 'error_scrub' | 'unknown';
  /** zpool's value when function is 'unknown'. */
  function_raw?: string;
  state: 'none' | 'scanning' | 'finished' | 'canceled' | 'unknown';
  /** zpool's value when state is 'unknown'. */
  state_raw?: string;
  start_time: string | null;
  end_time: string | null;
  examined: number;
  issued: number;
  total: number;
  repaired: number;
  errors: number;
  paused: boolean;
  percent: number | null;
  rate: number | null;
  eta_seconds: number | null;
}

export interface VdevGroup {
  class: 'data' | 'log' | 'special' | 'dedup' | 'cache' | 'spare';
  vdevs: Vdev[];
}

export interface Vdev {
  name: string;
  /** 64-bit GUID as a string; addresses the device in the device actions. */
  guid?: string;
  type: string;
  state: string;
  path?: string;
  /** null: not reported by zpool (unknown, not 0). */
  read_errors: number | null;
  write_errors: number | null;
  checksum_errors: number | null;
  /** Bytes processed on this vdev by a running scrub or resilver. */
  scan_processed?: number;
  children?: Vdev[];
}

/** Status level for colors and icons; never shown by color alone. */
export type Level = 'good' | 'warning' | 'critical' | 'unknown';

const healthLevels: Record<string, Level> = {
  ONLINE: 'good',
  AVAIL: 'good',
  DEGRADED: 'warning',
  OFFLINE: 'warning',
  INUSE: 'warning',
  FAULTED: 'critical',
  UNAVAIL: 'critical',
  REMOVED: 'critical',
  SUSPENDED: 'critical',
};

/** Health states with a tooltip text (key health.tip.<STATE>). */
export const knownHealth = [
  'ONLINE',
  'DEGRADED',
  'FAULTED',
  'OFFLINE',
  'UNAVAIL',
  'REMOVED',
  'SUSPENDED',
  'AVAIL',
  'INUSE',
  'UNKNOWN',
] as const;
export type KnownHealth = (typeof knownHealth)[number];

export function asKnownHealth(health: string): KnownHealth {
  return (knownHealth as readonly string[]).includes(health) ? (health as KnownHealth) : 'UNKNOWN';
}

/** zpool reports no usage for read-only pools (allocated 0, free = size,
 *  capacity and fragmentation 0), so used, free, capacity and
 *  fragmentation are shown as "–" for them. */
export function usageKnown(p: Pool): boolean {
  return !p.read_only;
}

export function healthLevel(health: string): Level {
  return healthLevels[health] ?? 'unknown';
}

/** Order for sorting by health: worst first when descending. */
export function healthRank(health: string): number {
  return { good: 0, unknown: 1, warning: 2, critical: 3 }[healthLevel(health)];
}

/** Capacity thresholds from docs/REQUIREMENTS.md: 80 % warning, 90 % critical. */
export const capacityWarning = 80;
export const capacityCritical = 90;

export function capacityLevel(percent: number): Level {
  if (percent >= capacityCritical) return 'critical';
  if (percent >= capacityWarning) return 'warning';
  return 'good';
}

/** Total of the known read, write and checksum errors of a vdev. */
export function vdevErrors(v: Vdev): number {
  return (v.read_errors ?? 0) + (v.write_errors ?? 0) + (v.checksum_errors ?? 0);
}
