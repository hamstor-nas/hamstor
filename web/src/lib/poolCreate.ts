// SPDX-License-Identifier: AGPL-3.0-only

// Pool creation: GET /api/pools/create/candidates and POST /api/pools (with
// dry_run for the preview). The checks here only help while filling in the
// form; the server checks everything again. Tested in
// web/test/poolCreate.test.js.

import { apiFetch } from './api';
import type { DriveType } from './drives';

export type LayoutName = 'stripe' | 'mirror' | 'raidz1' | 'raidz2' | 'raidz3';
export type TrimReason = 'usb' | 'hdd' | 'unknown';

export interface CreateDisk {
  /** Opaque ID; empty for disks without a stable name. */
  id: string;
  /** Kernel name, e.g. sdb. */
  device: string;
  model: string;
  size: number;
  type: DriveType;
  usb: boolean;
  logical_sector: number;
  available: boolean;
  reason?: string;
  detail?: string;
  /** Only old data is in the way and the drive can be wiped. */
  wipeable: boolean;
  autotrim: boolean;
  autotrim_reason?: TrimReason;
}

export interface Compatibility {
  name: string;
  /** Features the set leaves out and an option may need. */
  missing: string[];
}

export interface CreateCandidates {
  disks: CreateDisk[];
  layouts: { name: LayoutName; min_disks: number }[];
  compatibility: Compatibility[];
}

export interface CreateOptions {
  ashift: number;
  compression: 'lz4' | 'zstd' | 'off';
  /** Empty: the server decides by the disks. */
  autotrim: '' | 'on' | 'off';
  /** Empty: /<pool>. */
  mountpoint: string;
  /** Empty: not set. */
  compatibility: string;
}

export interface CreateRequest {
  name: string;
  layout: LayoutName;
  devices: string[];
  options: CreateOptions;
  usb_confirmed: boolean;
}

export interface CreatePreview {
  pool: string;
  layout: LayoutName;
  confirm: 'typed';
  /** The exact command line that would run; display only. */
  command: string;
  devices: CreateDisk[];
  options: CreateOptions;
  autotrim_reason?: TrimReason;
  warnings: ('no_redundancy' | 'sizes_differ' | 'sizes_refused' | 'sector_sizes_differ')[];
}

export type NameProblem = 'empty' | 'start' | 'chars' | 'long' | 'reserved' | 'exists';

/** Why a pool cannot get this name, or null (ValidNewPoolName in internal/zfs). */
export function nameProblem(name: string, existing: string[]): NameProblem | null {
  if (name === '') return 'empty';
  if (!/^[A-Za-z]/.test(name)) return 'start';
  if (!/^[A-Za-z0-9_.:-]+$/.test(name)) return 'chars';
  if (name.length > 64) return 'long';
  if (/^(mirror|raidz|draid|spare|c[0-9])/.test(name) || ['log', 'cache', 'special', 'dedup'].includes(name)) {
    return 'reserved';
  }
  return existing.includes(name) ? 'exists' : null;
}

const mountForbidden = [
  '/boot', '/etc', '/usr', '/var', '/proc', '/sys', '/dev', '/run', '/root',
  '/bin', '/sbin', '/lib', '/lib32', '/lib64', '/libx32', '/tmp',
];
const mountForbiddenItself = ['/', '/home', '/mnt', '/media', '/opt'];

/** Why a pool cannot be mounted there, or null (ValidMountpoint in internal/zfs). */
export function mountpointProblem(path: string): 'format' | 'place' | null {
  if (path === '/') return 'place';
  if (path.length > 255 || !/^(\/[A-Za-z0-9_.:@+-]+)+$/.test(path)) return 'format';
  if (path.split('/').some((c) => c === '.' || c === '..')) return 'format';
  if (mountForbiddenItself.includes(path)) return 'place';
  return mountForbidden.some((f) => path === f || path.startsWith(`${f}/`)) ? 'place' : null;
}

/** Why autotrim is off by default for these disks, or null if it is on. */
export function trimReason(disks: CreateDisk[]): TrimReason | null {
  const reasons = disks.map((d) => d.autotrim_reason);
  for (const r of ['usb', 'hdd', 'unknown'] as const) if (reasons.includes(r)) return r;
  return disks.length === 0 ? 'unknown' : null;
}

/** The feature a compatibility set lacks for the chosen compression, or null. */
export function missingFeature(c: Compatibility, compression: CreateOptions['compression']): string | null {
  const needed = ['large_dnode', ...(compression === 'off' ? [] : [`${compression}_compress`])];
  return needed.find((f) => c.missing.includes(f)) ?? null;
}

/** zpool builds no mirror or RAID-Z of these disks; the server refuses it too. */
export function sizesRefused(p: CreatePreview): boolean {
  return p.warnings.includes('sizes_refused');
}

/** Available disks first, otherwise in the order of the system. */
export function sortDisks(disks: CreateDisk[]): CreateDisk[] {
  return [...disks].sort((a, b) => Number(b.available) - Number(a.available));
}

export function fetchCreateCandidates(): Promise<CreateCandidates> {
  return apiFetch<CreateCandidates>('/api/pools/create/candidates');
}

export function previewCreate(r: CreateRequest): Promise<CreatePreview> {
  return apiFetch<CreatePreview>('/api/pools', { method: 'POST', body: { ...r, dry_run: true } });
}

/** Creates the pool of a preview, with the options shown there. */
export function runCreate(p: CreatePreview, usbConfirmed: boolean, confirmName: string): Promise<{ warning?: string }> {
  const r: CreateRequest = {
    name: p.pool,
    layout: p.layout,
    devices: p.devices.map((d) => d.id),
    options: p.options,
    usb_confirmed: usbConfirmed,
  };
  return apiFetch('/api/pools', { method: 'POST', body: { ...r, confirm: true, confirm_name: confirmName } });
}
