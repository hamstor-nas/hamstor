// SPDX-License-Identifier: AGPL-3.0-only

// Pool import: POST /api/zfs/import/scan, GET (preview) and POST (import)
// on /api/zfs/import/{guid}. The server scans again before importing and
// checks everything; nothing here decides what runs.

import { apiFetch } from './api';

export interface ImportDevice {
  name: string;
  /** Health value, or "" for group headers (logs, cache, spares). */
  state: string;
  depth: number;
  note?: string;
}

export interface ImportablePool {
  name: string;
  guid: string;
  state: string;
  status?: string;
  action?: string;
  importable: boolean;
  other_system: boolean;
  needs_force: boolean;
  missing_devices: boolean;
  name_conflict: boolean;
  search_paths: string[];
  devices: ImportDevice[];
}

export interface ScanPath {
  path: string;
  error?: 'not_found' | 'not_a_directory' | 'scan_failed';
  message?: string;
}

export interface ImportScan {
  scanned_at: string;
  paths: ScanPath[];
  pools: ImportablePool[];
}

export interface ImportInfo {
  guid: string;
  pool: string;
  read_only: boolean;
  force: boolean;
  confirm: 'simple' | 'typed';
  /** The exact command line that would run; display only. */
  command: string;
  allowed: boolean;
  reason?: string;
}

export interface ImportResult {
  guid: string;
  pool: string;
  command: string;
  result: 'success';
}

export interface ImportOptions {
  readOnly: boolean;
  force: boolean;
}

export function scanImportable(): Promise<ImportScan> {
  return apiFetch<ImportScan>('/api/zfs/import/scan', { method: 'POST' });
}

function path(guid: string): string {
  return `/api/zfs/import/${encodeURIComponent(guid)}`;
}

export function fetchImportPreview(guid: string, o: ImportOptions): Promise<ImportInfo> {
  const q = new URLSearchParams({ read_only: String(o.readOnly), force: String(o.force) });
  return apiFetch<ImportInfo>(`${path(guid)}?${q}`);
}

/** Imports a pool; confirmName is the typed pool name (needed with force). */
export function runImport(guid: string, o: ImportOptions, confirmName?: string): Promise<ImportResult> {
  const body: Record<string, unknown> = { confirm: true, read_only: o.readOnly, force: o.force };
  if (confirmName !== undefined) body.confirm_name = confirmName;
  return apiFetch<ImportResult>(path(guid), { method: 'POST', body });
}
