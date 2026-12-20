// SPDX-License-Identifier: AGPL-3.0-only

// Datasets: GET /api/datasets[/{name}] and the live event "datasets", POST
// /api/datasets/{create,set,destroy} (with dry_run for the preview). The
// checks here only help while filling in the form; the server checks
// everything again (internal/zfs/datasetplan.go). Tested in
// web/test/datasets.test.js.

import { apiFetch } from './api';
import { mountpointProblem } from './poolCreate';
import type { PoolStatus } from './pools';

export interface Dataset {
  name: string;
  type: 'filesystem' | 'volume';
  pool: string;
  /** Sizes in bytes; null: not reported. */
  used: number | null;
  available: number | null;
  referenced: number | null;
  used_by_snapshots: number | null;
  volsize?: number;
  /** null: could not be read. */
  snapshots: number | null;
  /** Changes with anything shown about the snapshots. */
  snapshot_rev: string;
  /** A path, "none", "legacy", or empty for a volume. */
  mountpoint: string;
  mounted: boolean;
  compression: string;
  /** Bytes or "none"; empty for a volume. */
  quota: string;
  read_only: boolean;
  encrypted: boolean;
  key_loaded: boolean;
  /** Changes with any of the properties. */
  rev: string;
}

export interface DatasetStatus {
  available: boolean;
  reason?: string;
  error?: string;
  stale_since?: string;
  datasets: Dataset[];
}

export interface Property {
  name: string;
  value: string;
  source: 'none' | 'local' | 'inherited' | 'default' | 'received' | 'temporary' | 'unknown';
  from?: string;
}

export interface DatasetDetail extends Dataset {
  properties: Property[];
}

export type DatasetAction = 'create' | 'set' | 'destroy';

export const datasetWarnings = [
  'mountpoint_change',
  'mountpoint_none',
  'canmount_off',
  'canmount_noauto',
  'canmount_on',
  'readonly_on',
  'quota_below_used',
] as const;

export interface DatasetPreview {
  dataset: string;
  confirm: 'simple' | 'typed';
  /** The exact command lines; display only. */
  commands: string[];
  warnings: (typeof datasetWarnings)[number][];
  /** Number of datasets below that inherit a change. */
  inheriting: number;
}

/** Properties that can be set, in the order of the form. */
export const editableProps = [
  'mountpoint',
  'canmount',
  'compression',
  'quota',
  'reservation',
  'refquota',
  'refreservation',
  'recordsize',
  'atime',
  'readonly',
  'acltype',
  'xattr',
  'dnodesize',
] as const;
export type EditableProp = (typeof editableProps)[number];

/** All properties of the detail view. */
export const shownProps = [...editableProps, 'sync', 'copies', 'encryption', 'keystatus'] as const;
export type ShownProp = (typeof shownProps)[number];

/** The fixed values of a property; the others are sizes or a path. */
export const propValues: Partial<Record<EditableProp, string[]>> = {
  canmount: ['on', 'off', 'noauto'],
  compression: ['lz4', 'zstd', 'off'],
  recordsize: ['4K', '8K', '16K', '32K', '64K', '128K', '256K', '512K', '1M'],
  atime: ['on', 'off'],
  readonly: ['on', 'off'],
  acltype: ['posix', 'off'],
  xattr: ['sa', 'dir', 'off'],
  dnodesize: ['auto', 'legacy'],
};

const sizeProps: string[] = ['quota', 'reservation', 'refquota', 'refreservation'];

export function isSizeProp(p: string): boolean {
  return sizeProps.includes(p);
}

/** zfs inherit does not work for quotas, reservations and canmount. */
export function inheritable(p: EditableProp): boolean {
  return !isSizeProp(p) && p !== 'canmount';
}

/**
 * Whether compression=on means lz4 in this pool: only if the feature is known
 * to be enabled or active right now.
 */
export function onMeansLz4(status: PoolStatus | null, dataset: string): boolean {
  if (!status?.available || status.error || status.stale_since) return false;
  const state = status.pools.find((p) => p.name === dataset.split('/')[0])?.lz4_compress;
  return state === 'enabled' || state === 'active';
}

/** A size such as 500M or 2G in bytes, or null. The unit is required. */
export function parseSize(s: string): number | null {
  const m = /^([1-9][0-9]{0,18})([KMGTP])$/.exec(s);
  if (!m) return null;
  const bytes = BigInt(m[1]) << BigInt(10 * ('KMGTP'.indexOf(m[2]) + 1));
  return bytes <= 0x7fffffffffffffffn ? Number(bytes) : null;
}

/** The exact form of a size for an input field: 10737418240 is "10G". */
export function sizeInput(value: string): string {
  if (!/^[0-9]+$/.test(value) || value === '0') return 'none';
  let n = BigInt(value);
  let unit = -1;
  while (n % 1024n === 0n && unit < 4) {
    n /= 1024n;
    unit++;
  }
  return unit < 0 ? value : `${n}${'KMGTP'[unit]}`;
}

/** The value of a property as the form has it. */
export function formValue(p: Property): string {
  if (isSizeProp(p.name) || p.name === 'recordsize') return sizeInput(p.value);
  return p.name === 'xattr' && p.value === 'on' ? 'sa' : p.value;
}

/** Whether the form may send this value ("inherit" or a new one). */
export function validValue(p: EditableProp, value: string): boolean {
  if (value === 'inherit') return inheritable(p);
  if (isSizeProp(p)) return value === 'none' || parseSize(value) !== null;
  if (p === 'mountpoint') return value === 'none' || mountpointProblem(value) === null;
  return propValues[p]?.includes(value) ?? false;
}

export type DatasetNameProblem = 'empty' | 'chars' | 'long' | 'exists';

/** Why a new dataset cannot get this name below parent, or null. */
export function datasetNameProblem(parent: string, name: string, existing: string[]): DatasetNameProblem | null {
  if (name === '') return 'empty';
  if (!/^[A-Za-z0-9_.:-]+$/.test(name) || name === '.' || name === '..') return 'chars';
  if (parent.length + 1 + name.length > 255) return 'long';
  return existing.includes(`${parent}/${name}`) ? 'exists' : null;
}

/** Whether hamstor changes a dataset with this name (no spaces in it). */
export function changeableName(name: string): boolean {
  return /^[A-Za-z][A-Za-z0-9_.:-]*(\/[A-Za-z0-9_.:-]+)*$/.test(name);
}

/** Where a new dataset is mounted by default, or null if it is not. */
export function defaultMountpoint(parentMountpoint: string, name: string): string | null {
  if (!parentMountpoint.startsWith('/')) return null;
  return parentMountpoint === '/' ? `/${name}` : `${parentMountpoint}/${name}`;
}

/**
 * What the form starts with: the property's own value, or "inherit". A
 * property that cannot be inherited has its value. Without properties (a new
 * dataset): nothing is set.
 */
export function initialForm(properties: Property[] | null): Record<EditableProp, string> {
  const form = {} as Record<EditableProp, string>;
  for (const p of editableProps) {
    const prop = properties?.find((x) => x.name === p);
    const own = prop && ['local', 'received', 'temporary'].includes(prop.source);
    if (inheritable(p)) form[p] = own ? formValue(prop) : 'inherit';
    else form[p] = prop ? formValue(prop) : p === 'canmount' ? 'on' : 'none';
  }
  return form;
}

/** The properties that differ from the start: only these are sent. */
export function changedProps(initial: Record<EditableProp, string>, form: Record<EditableProp, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const p of editableProps) {
    const value = form[p].trim();
    if (value !== initial[p]) out[p] = value;
  }
  return out;
}

export function depth(name: string): number {
  return name.split('/').length - 1;
}

export interface TreeRow {
  dataset: Dataset;
  /** Only shown because something below it matches the search. */
  context: boolean;
}

/**
 * The rows of the tree: the datasets of a pool ("all": of every pool) whose
 * name or mountpoint contains the search text, plus those above them. The
 * server sends them in the order of the tree.
 */
export function treeRows(datasets: Dataset[], pool: string, search: string): TreeRow[] {
  const q = search.trim().toLowerCase();
  const inPool = datasets.filter((d) => pool === 'all' || d.pool === pool);
  if (q === '') return inPool.map((dataset) => ({ dataset, context: false }));
  const hits = inPool.filter((d) => d.name.toLowerCase().includes(q) || d.mountpoint.toLowerCase().includes(q));
  const names = new Set(hits.map((d) => d.name));
  return inPool
    .filter((d) => names.has(d.name) || hits.some((h) => h.name.startsWith(`${d.name}/`)))
    .map((dataset) => ({ dataset, context: !names.has(dataset.name) }));
}

const path = (name: string) => name.split('/').map(encodeURIComponent).join('/');

export function fetchDataset(name: string): Promise<DatasetDetail> {
  return apiFetch<DatasetDetail>(`/api/datasets/${path(name)}`);
}

export interface DatasetRequest {
  parent?: string;
  name?: string;
  dataset?: string;
  properties?: Record<string, string>;
}

export function previewDataset(action: DatasetAction, r: DatasetRequest): Promise<DatasetPreview> {
  return apiFetch<DatasetPreview>(`/api/datasets/${action}`, { method: 'POST', body: { ...r, dry_run: true } });
}

/** Runs an action; confirmName is the typed full name for destroy. */
export function runDataset(
  action: DatasetAction,
  r: DatasetRequest,
  confirmName?: string,
): Promise<{ dataset: string; warning?: string }> {
  const confirm = confirmName === undefined ? { confirm: true } : { confirm: true, confirm_name: confirmName };
  return apiFetch(`/api/datasets/${action}`, { method: 'POST', body: { ...r, ...confirm } });
}
