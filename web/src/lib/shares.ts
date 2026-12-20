// SPDX-License-Identifier: AGPL-3.0-only

// SMB shares: GET /api/shares, POST /api/shares/{setup,create,update,delete}
// (with dry_run for the preview). The checks here only help in the UI; the
// server checks everything again (internal/shares). Tested in
// web/test/shares.test.js.

import { apiFetch } from './api';
import { t, type MessageKey } from './i18n.svelte';

/** A user or group with access; without write it can only read. */
export interface Access {
  type: 'user' | 'group';
  name: string;
  write: boolean;
}

/** The directory of a share; the server only reads it. */
export interface ShareRoot {
  owner: string;
  group: string;
  /** Octal. */
  mode: string;
  acl: boolean;
  /** Whose access in the share is more than the directory allows. */
  blocked: Access[];
  /** For display only. */
  commands: string[];
}

export interface Share {
  name: string;
  dataset: string;
  path: string;
  comment: string;
  read_only: boolean;
  access: Access[];
  mounted: boolean;
  root: ShareRoot | null;
  missing: Access[];
  connections: number;
}

export interface Problem {
  code: string;
  detail?: string;
}

export interface Target {
  dataset: string;
  path: string;
  /** Why it cannot be shared. */
  reason?: string;
}

/** Access to network shares; empty or missing if it is not known. */
export type SmbState = 'none' | 'enabled' | 'disabled';

/** Why hamstor does not use the password database of Samba. */
export interface SmbBlocked {
  code: string;
  message?: string;
  problems?: Problem[];
}

export interface Principal {
  type: 'user' | 'group';
  name: string;
  display_name?: string;
  smb?: SmbState;
}

export interface ShareList {
  installed: boolean;
  setup: 'ok' | 'needed' | 'manual' | 'modified';
  reason?: string;
  include_line: string;
  service: { running: boolean; enabled: boolean } | null;
  shares: Share[];
  /** Shares that are in smb.conf itself. */
  others: { name: string; path: string; guest: boolean }[];
  problems: Problem[];
  targets: Target[];
  principals: Principal[];
  error?: string;
}

export interface SharePreview {
  name: string;
  /** What is written for the share, or the whole file for the setup. */
  config: string;
  line?: string;
  backup?: string;
  commands: string[];
  connections: number;
}

export interface ShareRequest {
  name?: string;
  dataset?: string;
  comment?: string;
  read_only?: boolean;
  access?: Access[];
}

export type ShareAction = 'setup' | 'create' | 'update' | 'delete';

export const fetchShares = (signal?: AbortSignal) => apiFetch<ShareList>('/api/shares', { signal });

export const previewShare = (action: ShareAction, req: ShareRequest) =>
  apiFetch<SharePreview>(`/api/shares/${action}`, { method: 'POST', body: { ...req, dry_run: true } });

export const runShare = (action: ShareAction, req: ShareRequest, typed?: string) =>
  apiFetch<{ name: string; warning?: string }>(`/api/shares/${action}`, { method: 'POST', body: { ...req, confirm: true, confirm_name: typed } });

export type ShareNameProblem = 'empty' | 'chars' | 'start' | 'long' | 'exists';

/** Why a new share cannot get this name, or null. The server knows the reserved names. */
export function shareNameProblem(name: string, list: ShareList | null): ShareNameProblem | null {
  if (name === '') return 'empty';
  if (!/^[a-z0-9_-]+$/.test(name)) return 'chars';
  if (name.startsWith('-')) return 'start';
  if (name.length > 32) return 'long';
  return [...(list?.shares ?? []), ...(list?.others ?? [])].some((s) => s.name.toLowerCase() === name) ? 'exists' : null;
}

/** Whether a text can be a comment; the characters mean something in smb.conf. */
export function validComment(s: string): boolean {
  return [...s].length <= 64 && s.trim() === s && !/[%\\"`$;#=[\]\p{C}\p{Zl}\p{Zp}]/u.test(s);
}

/** A name for the share of a dataset: the last part, if it can be used. */
export function suggestName(dataset: string, list: ShareList | null): string {
  const name = (dataset.split('/').pop() ?? '').toLowerCase().replace(/[^a-z0-9_-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 32);
  return shareNameProblem(name, list) ? '' : name;
}

export type Right = 'none' | 'read' | 'write';

const keyOf = (a: { type: string; name: string }) => `${a.type}:${a.name}`;

/** The right of every user and group that can be chosen. */
export function rightsOf(principals: Principal[], access: Access[]): Record<string, Right> {
  const out: Record<string, Right> = {};
  for (const p of principals) {
    const a = access.find((x) => keyOf(x) === keyOf(p));
    out[keyOf(p)] = !a ? 'none' : a.write ? 'write' : 'read';
  }
  return out;
}

export function accessOf(principals: Principal[], rights: Record<string, Right>): Access[] {
  return principals
    .filter((p) => (rights[keyOf(p)] ?? 'none') !== 'none')
    .map((p) => ({ type: p.type, name: p.name, write: rights[keyOf(p)] === 'write' }));
}

export const accessText = (a: Access) => (a.type === 'group' ? t('share.groupName', { name: a.name }) : a.name);

/** A code with a text (share.<kind>.<code>), or the code itself. */
function coded(kind: 'problem' | 'manual' | 'target', code: string, params?: Record<string, string>): string {
  const key = `share.${kind}.${code}`;
  const text = t(key as MessageKey, params);
  return text === key ? code : text;
}

export const problemText = (p: Problem) => coded('problem', p.code, { detail: p.detail ?? '' });
export const manualText = (reason: string) => coded('manual', reason);
export const targetText = (reason: string) => coded('target', reason);

export const minPassword = 12;
const maxPassword = 128;
const maxPasswordBytes = 250;

/** Why a password for shares is refused, or null. */
export function passwordProblem(p: string): 'short' | 'long' | 'chars' | null {
  if (/[\p{Cc}\p{Cs}]/u.test(p)) return 'chars';
  if ([...p].length < minPassword) return 'short';
  return [...p].length > maxPassword || new TextEncoder().encode(p).length > maxPasswordBytes ? 'long' : null;
}
