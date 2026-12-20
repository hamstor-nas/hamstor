// SPDX-License-Identifier: AGPL-3.0-only

// Snapshots: GET /api/snapshots[?dataset=], POST
// /api/snapshots/{create,destroy,rollback} (with dry_run for the preview).
// The checks here only help in the UI; the server checks everything again
// (internal/zfs/snapshotactions.go). Tested in web/test/snapshots.test.js.

import { apiFetch } from './api';
import { changeableName, type Dataset, type DatasetStatus } from './datasets';
import { isUnmanaged, type Policy, type SnapshotClass } from './policies';
import type { PoolStatus } from './pools';

export interface Snapshot {
  /** In full: dataset@name. */
  name: string;
  dataset: string;
  pool: string;
  creation: string;
  /** The order within a pool; the creation time depends on the clock. */
  createtxg: number;
  used: number | null;
  referenced: number | null;
  holds: number;
  clones: string[];
  /** The only one of its dataset to roll back to. */
  newest: boolean;
  /** hamstor made it for a policy (name and its own property say so). */
  automatic: boolean;
  classes: SnapshotClass[];
  /** The ID of that policy; it may be gone. */
  policy?: string;
}

export type SnapshotAction = 'create' | 'destroy' | 'rollback';

export interface SnapshotRequest {
  dataset?: string;
  /** Without it, a dry run suggests one. */
  name?: string;
  snapshot?: string;
}

export interface SnapshotPreview {
  snapshot: string;
  confirm: 'simple' | 'typed';
  /** The exact command lines; display only. */
  commands: string[];
  /** When an existing snapshot was made. */
  creation?: string;
}

/** The part after the "@". */
export function shortName(snapshot: string): string {
  return snapshot.slice(snapshot.indexOf('@') + 1);
}

export type SnapshotNameProblem = 'empty' | 'chars' | 'start' | 'long' | 'exists' | 'reserved';

/** Why a new snapshot cannot get this name, or null. */
export function snapshotNameProblem(dataset: string, name: string, existing: string[]): SnapshotNameProblem | null {
  if (name === '') return 'empty';
  if (name.startsWith('-')) return 'start';
  if (!/^[A-Za-z0-9_.:-]+$/.test(name)) return 'chars';
  if (name.startsWith('hamstor-auto-')) return 'reserved';
  if (dataset.length + 1 + name.length > 255) return 'long';
  return existing.includes(`${dataset}@${name}`) ? 'exists' : null;
}

export type RowLock = 'volume' | 'name' | 'pool_read_only';

/** Why there are no actions at all for the snapshots of a dataset, or null. */
export function datasetLock(dataset: Dataset | undefined, pools: PoolStatus | null): RowLock | null {
  if (!dataset) return null;
  if (dataset.type === 'volume') return 'volume';
  if (!changeableName(dataset.name)) return 'name';
  return pools?.pools.find((p) => p.name === dataset.pool)?.read_only ? 'pool_read_only' : null;
}

/** The same for one snapshot: its own name can have a space, too. */
export function snapshotLock(s: Snapshot, dataset: Dataset | undefined, pools: PoolStatus | null): RowLock | null {
  const problem = snapshotNameProblem(s.dataset, shortName(s.name), []);
  return datasetLock(dataset, pools) ?? (problem && problem !== 'reserved' ? 'name' : null);
}

/** What keeps a snapshot from being destroyed, or null. */
export function destroyBlock(s: Snapshot): 'holds' | 'clones' | null {
  return s.holds > 0 ? 'holds' : s.clones.length > 0 ? 'clones' : null;
}

export type SnapshotKind = 'all' | 'manual' | 'automatic' | 'unmanaged';

/**
 * The snapshots of a pool, dataset and kind ("all": of every one) whose full name
 * contains the search text, newest first. Within one pool, the transaction
 * gives the order; the transactions of two pools cannot be compared. The
 * policies are needed for the kind "unmanaged": automatic without an active one.
 */
export function snapshotRows(
  list: Snapshot[],
  pool: string,
  dataset: string,
  search: string,
  kind: SnapshotKind = 'all',
  policies: Policy[] | null = null,
): Snapshot[] {
  const q = search.trim().toLowerCase();
  const rows = list.filter(
    (s) =>
      (pool === 'all' || s.pool === pool) &&
      (dataset === 'all' || s.dataset === dataset) &&
      (kind === 'all' || (kind === 'unmanaged' ? isUnmanaged(s, policies) : s.automatic === (kind === 'automatic'))) &&
      s.name.toLowerCase().includes(q),
  );
  const byTxg = (a: Snapshot, b: Snapshot) => b.createtxg - a.createtxg;
  if (new Set(rows.map((s) => s.pool)).size <= 1) return rows.sort(byTxg);
  return rows.sort((a, b) => Date.parse(b.creation) - Date.parse(a.creation) || byTxg(a, b));
}

/** Changes when the snapshots (of one dataset) have to be loaded again. */
export function snapshotKey(status: DatasetStatus | null, dataset?: string): string {
  if (!status) return '';
  const revs = status.datasets.filter((d) => !dataset || d.name === dataset).map((d) => [d.name, d.snapshots, d.snapshot_rev]);
  return JSON.stringify([status.available, status.error ?? '', revs]);
}

export async function fetchSnapshots(dataset?: string): Promise<Snapshot[]> {
  const query = dataset ? `?dataset=${encodeURIComponent(dataset)}` : '';
  return (await apiFetch<{ snapshots: Snapshot[] }>(`/api/snapshots${query}`)).snapshots;
}

export function previewSnapshot(action: SnapshotAction, r: SnapshotRequest): Promise<SnapshotPreview> {
  return apiFetch<SnapshotPreview>(`/api/snapshots/${action}`, { method: 'POST', body: { ...r, dry_run: true } });
}

/** Runs an action; confirmName is the typed full name (not for create). */
export function runSnapshot(action: SnapshotAction, r: SnapshotRequest, confirmName?: string): Promise<{ snapshot: string; warning?: string }> {
  return apiFetch(`/api/snapshots/${action}`, { method: 'POST', body: { ...r, confirm: true, confirm_name: confirmName } });
}
