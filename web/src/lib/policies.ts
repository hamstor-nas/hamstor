// SPDX-License-Identifier: AGPL-3.0-only

// Policies for automatic snapshots: GET /api/snapshot-policies (also the live
// event "snapshot_policies"), PUT and DELETE .../{dataset}. The checks here
// only help in the UI; the server checks everything again
// (internal/zfs/policies.go). Tested in web/test/policies.test.js.

import { apiFetch } from './api';
import type { AlertReason } from './notifications';
import type { Snapshot } from './snapshots';

/** From the highest to the lowest, as the server names them. */
export const classes = ['monthly', 'weekly', 'daily', 'hourly'] as const;
export type SnapshotClass = (typeof classes)[number];
export type Keep = Record<SnapshotClass, number>;

export const maxKeep = 999;
/** What the form starts with for a dataset without a policy. */
export const defaultKeep: Keep = { hourly: 24, daily: 7, weekly: 4, monthly: 12 };

export interface PolicyRun {
  time: string;
  result: 'created' | 'skipped' | 'failed';
  classes: SnapshotClass[];
  snapshot?: string;
  code?: string;
  /** A message of zfs, the state of the pool or its free space in percent. */
  detail?: string;
}

export interface Blocked {
  snapshot: string;
  code: string;
  message?: string;
}

export interface Policy {
  id: string;
  dataset: string;
  enabled: boolean;
  keep: Keep;
  /** The next slot of each class that is on. */
  next: Partial<Record<SnapshotClass, string>>;
  last_run: PolicyRun | null;
  /** The last run brought no snapshot; it is tried again every hour. */
  missing: boolean;
  blocked: Blocked[];
  /** The dataset is gone. */
  orphaned: boolean;
}

export interface PolicyList {
  policies: Policy[];
}

export interface PolicyPreview {
  delete: string[];
  blocked: Blocked[];
}

/** The first class with an impossible number; an empty field has null. */
export function keepProblem(keep: Record<SnapshotClass, number | null>): SnapshotClass | null {
  return classes.find((c) => !Number.isInteger(keep[c]) || keep[c]! < 0 || keep[c]! > maxKeep) ?? null;
}

/** Whether a policy can be saved like this: switched on, it needs a class. */
export function noClass(enabled: boolean, keep: Record<SnapshotClass, number | null>): boolean {
  return enabled && classes.every((c) => keep[c] === 0);
}

export type PolicyLevel = 'off' | 'good' | 'warning';

/** The state of a policy for an icon. */
export function policyLevel(p: Policy): PolicyLevel {
  if (p.orphaned) return 'warning';
  if (!p.enabled) return 'off';
  return p.missing || p.blocked.length > 0 ? 'warning' : 'good';
}

/** Why there is no snapshot, with the codes of the alerts (observe.go). */
export function runReason(run: PolicyRun): AlertReason {
  const d = run.detail ?? '';
  switch (run.code) {
    case 'low_space':
      return { code: 'snapshot_low_space', params: { free: d } };
    case 'pool_not_online':
      return { code: 'snapshot_pool_not_online', params: { state: d } };
    case 'pool_read_only':
      return { code: 'snapshot_pool_read_only' };
    case 'pool_not_found':
      return { code: 'snapshot_pool_missing' };
    case 'action_in_progress':
      return { code: 'snapshot_pool_busy' };
    case 'zfs_unavailable':
      return { code: 'snapshot_zfs_unavailable' };
    case 'zfs_command_failed':
      return { code: 'snapshot_read_failed' };
  }
  return { code: 'snapshot_failed', params: { message: d || (run.code ?? '') } };
}

export function blockedReason(b: Blocked): AlertReason {
  if (b.code === 'snapshot_has_holds') return { code: 'snapshot_held', params: { snapshot: b.snapshot } };
  if (b.code === 'snapshot_has_clones') return { code: 'snapshot_cloned', params: { snapshot: b.snapshot } };
  return { code: 'snapshot_not_deleted', params: { snapshot: b.snapshot, message: b.message || b.code } };
}

/** Whether a policy deletes an automatic snapshot at some point. */
export function isManaged(s: Snapshot, policies: Policy[]): boolean {
  return s.automatic && s.classes.length > 0 && policies.some((p) => p.enabled && p.id === s.policy && p.dataset === s.dataset);
}

/**
 * Whether an automatic snapshot has no active policy any more: it stays until
 * someone destroys it. Not said as long as the policies are not known (null).
 */
export function isUnmanaged(s: Snapshot, policies: Policy[] | null): boolean {
  return s.automatic && policies !== null && !isManaged(s, policies);
}

const path = (dataset: string) => `/api/snapshot-policies/${dataset.split('/').map(encodeURIComponent).join('/')}`;

export function previewPolicy(dataset: string, enabled: boolean, keep: Keep): Promise<PolicyPreview> {
  return apiFetch(path(dataset), { method: 'PUT', body: { enabled, keep, dry_run: true } });
}

/** Saves a policy; confirm: snapshots may be deleted. */
export function savePolicy(dataset: string, enabled: boolean, keep: Keep, confirm: boolean): Promise<Policy> {
  return apiFetch(path(dataset), { method: 'PUT', body: { enabled, keep, confirm } });
}

export function removePolicy(dataset: string): Promise<void> {
  return apiFetch(path(dataset), { method: 'DELETE' });
}
