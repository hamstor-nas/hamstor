// SPDX-License-Identifier: AGPL-3.0-only

// Users and groups: GET /api/accounts, POST /api/accounts/{users,groups}/...
// (with dry_run for the preview). The checks here only help in the UI; the
// server checks everything again (internal/accounts). Tested in
// web/test/accounts.test.js.

import { apiFetch } from './api';
import { formatNumber } from './format';
import { t, type MessageKey } from './i18n.svelte';
import type { SmbBlocked, SmbState } from './shares';

/** managed: created by hamstor; unconfirmed: can be taken over. */
export type AccountKind = 'managed' | 'unconfirmed' | 'other';

export interface Account {
  name: string;
  display_name: string;
  uid: number;
  kind: AccountKind;
  editable: boolean;
  adoptable: boolean;
  /** Why it cannot be changed. */
  reason?: string;
  groups: string[];
  foreign_groups?: string[];
  /** Access to network shares; missing if it is not known. */
  smb?: SmbState;
}

export interface Group {
  name: string;
  gid: number;
  kind: AccountKind;
  editable: boolean;
  adoptable: boolean;
  reason?: string;
  members: string[];
}

export interface AccountList {
  users: Account[];
  groups: Group[];
  /** Nothing can be changed. */
  error?: string;
  /** Why nobody can get a password for shares; null if Samba is set up. */
  smb_blocked: SmbBlocked | null;
  /** Samba does not tell who has access. */
  smb_error?: string;
}

export interface OwnedFiles {
  files: number;
  /** False if there can be more. */
  complete: boolean;
  datasets: { dataset: string; files: number }[];
  /** Datasets that do not tell. */
  unknown: string[];
}

export interface AccountWarning {
  code: 'number_used_before' | 'number_owns_files' | 'number_not_checked';
  detail?: string;
}

export interface AccountPreview {
  name: string;
  number: number;
  /** For display only. */
  commands: string[];
  warnings: AccountWarning[];
  files?: OwnedFiles;
  members?: string[];
  /** The user has access to shares, which ends first. */
  smb?: boolean;
  /** Why an entry in Samba is not looked for or removed. */
  smb_blocked?: SmbBlocked;
}

export interface AccountRequest {
  name: string;
  display_name?: string;
  number?: number;
  expected_number?: number;
  number_confirmed?: boolean;
  add?: string[];
  remove?: string[];
  /** Only for smb-password. */
  password?: string;
}

export type AccountObject = 'users' | 'groups';
export type AccountAction = 'create' | 'update' | 'delete' | 'adopt' | 'members' | 'smb-password' | 'smb-disable' | 'smb-enable';

export interface AccountResult {
  name: string;
  number: number;
  warning?: string;
}

export const fetchAccounts = (signal?: AbortSignal) => apiFetch<AccountList>('/api/accounts', { signal });

export const previewAccount = (object: AccountObject, action: AccountAction, req: AccountRequest) =>
  apiFetch<AccountPreview>(`/api/accounts/${object}/${action}`, { method: 'POST', body: { ...req, dry_run: true } });

export const runAccount = (object: AccountObject, action: AccountAction, req: AccountRequest, typed?: string) =>
  apiFetch<AccountResult>(`/api/accounts/${object}/${action}`, { method: 'POST', body: { ...req, confirm: true, confirm_name: typed } });

export type NameProblem = 'empty' | 'start' | 'chars' | 'long' | 'exists';

/** Why a new user or group cannot get this name, or null. */
export function accountNameProblem(name: string, list: AccountList | null): NameProblem | null {
  if (name === '') return 'empty';
  if (!/^[a-z0-9_-]+$/.test(name)) return 'chars';
  if (!/^[a-z_]/.test(name)) return 'start';
  if (name.length > 32) return 'long';
  return [...(list?.users ?? []), ...(list?.groups ?? [])].some((a) => a.name === name) ? 'exists' : null;
}

/** Whether a text can be a display name; ":" and "," have a meaning in the file. */
export function validDisplayName(s: string): boolean {
  return [...s].length <= 64 && s.trim() === s && !/[:,\p{C}\p{Zl}\p{Zp}]/u.test(s);
}

export const minNumber = 1000;
export const maxNumber = 59999;

/** The number typed for a new user or group, or null. */
export function parseNumber(text: string): number | null {
  const s = text.trim();
  if (!/^[0-9]{4,5}$/.test(s)) return null;
  const n = Number(s);
  return n >= minNumber && n <= maxNumber ? n : null;
}

/** Why an account or group cannot be changed, for display; or null. */
export function lockText(a: Account | Group): string | null {
  if (!a.reason || a.kind === 'other') return null;
  const names = 'foreign_groups' in a ? (a.foreign_groups ?? []).join(', ') : '';
  return reasonText(a.reason, names);
}

export function reasonText(reason: string, names = ''): string {
  return t(`account.reason.${reason}` as MessageKey, { names });
}

export const warningText = (w: AccountWarning) => t(`account.warning.${w.code}`, { names: w.detail ?? '' });

/** What belongs to an account or group that is to be deleted. */
export function filesText(f: OwnedFiles): string[] {
  const count = f.files === 1 ? 1 : formatNumber(f.files);
  const out = [];
  if (f.files === 0) out.push(t(f.complete ? 'account.files.none' : 'account.files.noneFound'));
  else out.push(t(f.complete ? 'account.files.count' : 'account.files.atLeast', { count }));
  if (f.datasets.length > 0) {
    out.push(t('account.files.datasets', { names: f.datasets.map((d) => `${d.dataset} (${formatNumber(d.files)})`).join(', ') }));
  }
  if (f.unknown.length > 0) out.push(t('account.files.unknown', { names: f.unknown.join(', ') }));
  out.push(t('account.files.notCounted'));
  return out;
}

/** Who a member dialog can offer: accounts of hamstor that can be changed. */
export const possibleMembers = (list: AccountList) => list.users.filter((u) => u.editable).map((u) => u.name);

/** What to change so that the members (of those offered) are the chosen ones. */
export function memberChanges(group: Group, offered: string[], chosen: string[]): { add: string[]; remove: string[] } {
  return {
    add: offered.filter((n) => chosen.includes(n) && !group.members.includes(n)),
    remove: offered.filter((n) => !chosen.includes(n) && group.members.includes(n)),
  };
}
