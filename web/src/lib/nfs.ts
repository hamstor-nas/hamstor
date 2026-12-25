// SPDX-License-Identifier: AGPL-3.0-only

// NFS exports: GET /api/shares/nfs, POST /api/shares/nfs/{setup,create,update,delete}
// (with dry_run for the preview). The checks here only help in the UI; the
// server checks everything again (internal/shares/nfsconfig.go). Tested in
// web/test/nfs.test.js.

import { apiFetch } from './api';
import { t, type MessageKey } from './i18n.svelte';
import type { Problem, Target } from './shares';

/** A machine or network; without write it can only read. */
export interface Client {
  address: string;
  write: boolean;
}

export interface NfsRoot {
  owner: string;
  uid: number;
  group: string;
  gid: number;
  /** Octal. */
  mode: string;
  acl: boolean;
  hints: string[];
}

export interface Export {
  dataset: string;
  path: string;
  clients: Client[];
  mounted: boolean;
  root: NfsRoot | null;
  /** SMB shares of the same dataset. */
  smb: string[];
  /** Clients outside of private networks. */
  public: string[];
  /** Other exports above or below this one. */
  overlaps: string[];
}

/** An export in a file of the admin; only shown. */
export interface OtherExport {
  file: string;
  path: string;
  clients: string[];
}

export interface NfsId {
  type: 'user' | 'group';
  name: string;
  number: number;
  managed: boolean;
}

export interface NfsList {
  installed: boolean;
  setup: 'ok' | 'needed' | 'modified';
  service: { running: boolean; enabled: boolean } | null;
  helpers: string[];
  /** Why the setup left them alone (nfs_helpers_* codes). */
  helpers_used: Problem[];
  /** Connected now; null if that is not known. */
  clients: { address: string; minor: string }[] | null;
  exports: Export[];
  others: OtherExport[];
  problems: Problem[];
  targets: Target[];
  ids: NfsId[];
  error?: string;
}

export interface NfsPreview {
  dataset: string;
  confirm: 'simple' | 'typed';
  /** The line of the export, or the whole file for the setup. */
  exports: string;
  config?: string;
  files: string[];
  backups: string[];
  commands: string[];
  warnings: Problem[];
  /** Clients outside of private networks that may write; the request has to confirm them. */
  public_write: string[];
}

export interface NfsRequest {
  dataset?: string;
  clients?: Client[];
  /** Confirms the clients of NfsPreview.public_write; the server refuses without it. */
  confirm_public_write?: boolean;
}

export type NfsAction = 'setup' | 'create' | 'update' | 'delete';

export const fetchExports = (signal?: AbortSignal) => apiFetch<NfsList>('/api/shares/nfs', { signal });

export const previewExport = (action: NfsAction, req: NfsRequest) =>
  apiFetch<NfsPreview>(`/api/shares/nfs/${action}`, { method: 'POST', body: { ...req, dry_run: true } });

export const runExport = (action: NfsAction, req: NfsRequest, typed?: string) =>
  apiFetch<{ name: string; warning?: string }>(`/api/shares/nfs/${action}`, { method: 'POST', body: { ...req, confirm: true, confirm_name: typed } });

/** An address as a number with its length; null if it is none. */
interface Net {
  v6: boolean;
  addr: bigint;
  bits: number;
}

function parseV4(s: string): bigint | null {
  const parts = s.split('.');
  if (parts.length !== 4) return null;
  let n = 0n;
  for (const p of parts) {
    // No leading zeros: some programs read them as octal.
    if (!/^(0|[1-9][0-9]{0,2})$/.test(p) || Number(p) > 255) return null;
    n = n * 256n + BigInt(p);
  }
  return n;
}

function parseV6(s: string): bigint | null {
  const halves = s.split('::');
  if (halves.length > 2) return null;
  const groups = (h: string): string[] | null => (h === '' ? [] : h.split(':'));
  const head = groups(halves[0]);
  const tail = halves.length === 2 ? groups(halves[1]) : [];
  if (!head || !tail) return null;
  const words: bigint[] = [];
  const all = [...head, ...tail];
  for (const [i, g] of all.entries()) {
    if (i === all.length - 1 && g.includes('.')) {
      const v4 = parseV4(g);
      if (v4 === null) return null;
      words.push(v4 >> 16n, v4 & 0xffffn);
    } else if (/^[0-9a-fA-F]{1,4}$/.test(g)) {
      words.push(BigInt(parseInt(g, 16)));
    } else {
      return null;
    }
  }
  const missing = 8 - words.length;
  if (halves.length === 2 ? missing < 1 : missing !== 0) return null;
  const tailWords = tail.reduce((n, g) => n + (g.includes('.') ? 2 : 1), 0);
  const full = [...words.slice(0, words.length - tailWords), ...Array<bigint>(missing).fill(0n), ...words.slice(words.length - tailWords)];
  return full.reduce((n, w) => (n << 16n) | w, 0n);
}

function parseNet(s: string): Net | null {
  const [a, len, extra] = s.split('/');
  if (extra !== undefined) return null;
  const v6 = a.includes(':');
  const addr = v6 ? parseV6(a) : parseV4(a);
  if (addr === null) return null;
  const max = v6 ? 128 : 32;
  if (len !== undefined && !/^(0|[1-9][0-9]{0,2})$/.test(len)) return null;
  const bits = len === undefined ? max : Number(len);
  return bits > max ? null : { v6, addr, bits };
}

const mask = (n: Net) => {
  const max = n.v6 ? 128 : 32;
  return ((1n << BigInt(max)) - 1n) ^ ((1n << BigInt(max - n.bits)) - 1n);
};

export type ClientProblem = 'nfs_client_invalid' | 'nfs_client_everybody' | 'nfs_client_mapped' | 'nfs_client_not_network';

/**
 * Why an address cannot be a client, or null. As the server: only addresses
 * and networks, no host names, wildcards or options.
 */
export function clientProblem(s: string): ClientProblem | null {
  if (s === '' || s.length > 64 || /[^0-9a-fA-F.:/]/.test(s)) return 'nfs_client_invalid';
  const n = parseNet(s);
  if (!n) return 'nfs_client_invalid';
  const max = n.v6 ? 128 : 32;
  if (n.v6 && n.addr >> 32n === 0xffffn) return 'nfs_client_mapped';
  if (n.bits === 0) return 'nfs_client_everybody';
  if (n.bits === max && (n.addr === 0n || (!n.v6 && n.addr === 0xffffffffn))) return 'nfs_client_invalid';
  const multicast = n.v6 ? n.addr >> 120n === 0xffn : n.addr >> 28n === 0xen;
  if (multicast) return 'nfs_client_invalid';
  return (n.addr & mask(n)) !== n.addr ? 'nfs_client_not_network' : null;
}

/** Two entries that cover the same machine, or null. */
export function overlapping(list: Client[]): [string, string] | null {
  const nets = list.map((c) => parseNet(c.address));
  for (let i = 0; i < nets.length; i++) {
    for (let j = i + 1; j < nets.length; j++) {
      const a = nets[i];
      const b = nets[j];
      if (!a || !b || a.v6 !== b.v6) continue;
      const m = mask(a.bits < b.bits ? a : b);
      if ((a.addr & m) === (b.addr & m)) return [list[i].address, list[j].address];
    }
  }
  return null;
}

/** A code with a text (nfs.<kind>.<code>), or the code itself. */
function coded(kind: 'client' | 'hint' | 'notice', code: string, params?: Record<string, string>): string {
  const key = `nfs.${kind}.${code}`;
  const text = t(key as MessageKey, params);
  return text === key ? code : text;
}

export const clientText = (code: string, detail?: string) => coded('client', code, { detail: detail ?? '' });
export const hintText = (code: string) => coded('hint', code);
/** Stops rpcbind and statd for good; shown when the setup leaves them alone. */
export const maskCommand = 'systemctl mask --now rpcbind.socket rpcbind.service rpc-statd.service';

/** A reason why the setup leaves rpcbind and statd alone. */
export const helpersKept = (p: Problem) => p.code.startsWith('nfs_helpers_') && p.code !== 'nfs_helpers_mask';

export const noticeText = (p: Problem) => coded('notice', p.code, { detail: p.detail ?? '' });

export const rightText = (c: Client) => (c.write ? t('share.right.write') : t('share.right.read'));
