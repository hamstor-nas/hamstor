// SPDX-License-Identifier: AGPL-3.0-only

// Types of the drive API (GET /api/drives, GET /api/drives/{id} and the
// "drives" server-sent event).

import type { Level } from './pools';
import type { WipeInfo } from './wipe';

export interface DriveStatus {
  available: boolean;
  reason?: 'smartctl_not_found' | string;
  error?: 'list_failed' | string;
  drives: Drive[];
}

export type DriveType = 'hdd' | 'ssd' | 'nvme' | 'unknown';
export type SmartState = 'ok' | 'standby' | 'unsupported' | 'no_data' | 'error' | 'pending';
export type DriveHealthState = 'ok' | 'warning' | 'critical' | 'unknown';

export interface Drive {
  id: string;
  path: string;
  model: string;
  serial: string;
  size: number;
  type: DriveType;
  transport: string;
  usb: boolean;
  temperature: number | null;
  power_on_hours: number | null;
  smart: { state: SmartState; passed: boolean | null; exit_status: number; checked_at: string | null };
  health: { state: DriveHealthState; reasons: Reason[] };
  pools: PoolUse[];
  wipe: WipeInfo;
  detail?: Detail;
}

export interface Reason {
  code: string;
  severity: 'warning' | 'critical';
  value?: number;
  limit?: number;
  attribute?: string;
}

export interface PoolUse {
  pool: string;
  class: string;
  vdev: string;
  device: string;
  state: string;
}

export interface Detail {
  protocol: string;
  model_family?: string;
  firmware?: string;
  rotation_rate: number | null;
  attributes: Attribute[];
  nvme?: NVMeHealth;
  error_log_count: number | null;
  self_tests: SelfTest[];
  messages: string[];
}

export interface Attribute {
  id: number;
  name: string;
  value: number | null;
  worst: number | null;
  thresh: number | null;
  raw: string;
  when_failed: string;
  prefailure: boolean;
}

export interface NVMeHealth {
  critical_warning: number | null;
  available_spare: number | null;
  available_spare_threshold: number | null;
  percentage_used: number | null;
  media_errors: number | null;
  num_err_log_entries: number | null;
  unsafe_shutdowns: number | null;
  power_cycles: number | null;
  data_units_read: number | null;
  data_units_written: number | null;
  warning_temp: number | null;
  critical_temp: number | null;
}

export interface SelfTest {
  type: string;
  status: string;
  passed: boolean | null;
  hours: number | null;
}

export const healthStates: DriveHealthState[] = ['ok', 'warning', 'critical', 'unknown'];
export const driveTypes: DriveType[] = ['hdd', 'ssd', 'nvme', 'unknown'];

export function driveLevel(state: DriveHealthState): Level {
  return state === 'ok' ? 'good' : state;
}

/** Drives whose data should be readable but is not: nobody watches their health. */
export function notMonitored(d: Drive): boolean {
  return d.smart.state === 'no_data' || d.smart.state === 'error';
}

/**
 * It is certain that the drive gives no S.M.A.R.T. data. Not so for one that
 * is asleep or was not read yet.
 */
export function withoutSmartData(d: Drive): boolean {
  return d.smart.state === 'unsupported' || notMonitored(d);
}

/** Level shown for a drive: its health, or what is known about S.M.A.R.T. */
export function driveStatusLevel(d: Drive): Level {
  if (d.smart.state === 'ok') return driveLevel(d.health.state);
  return notMonitored(d) ? 'warning' : 'unknown';
}

/** Sort rank: worst first when descending. */
export function driveHealthRank(state: DriveHealthState): number {
  return { ok: 0, unknown: 1, warning: 2, critical: 3 }[state];
}
