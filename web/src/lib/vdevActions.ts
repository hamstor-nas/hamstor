// SPDX-License-Identifier: AGPL-3.0-only

// Device actions: /api/pools/{name}/vdevs/{guid}/... The server checks
// everything again; the rules here only decide which menu items are enabled.

import { apiFetch } from './api';
import type { MessageKey } from './i18n.svelte';
import type { ActionInfo } from './poolActions';
import type { Pool, Vdev, VdevGroup } from './pools';

export type VdevAction = 'offline' | 'online' | 'replace';

export const vdevActions: VdevAction[] = ['offline', 'online', 'replace'];

export interface VdevActionInfo extends Omit<ActionInfo, 'action'> {
  action: VdevAction;
  guid: string;
  temporary: boolean;
}

export interface OldDevice {
  name: string;
  type: string;
  state: string;
  /** Kernel name, "file" or "unknown". */
  device: string;
  model: string;
  serial: string;
  size: number;
}

export interface Candidate {
  /** Opaque ID; empty for disks without a stable name. */
  id: string;
  device: string;
  model: string;
  serial: string;
  size: number;
  eligible: boolean;
  reason?: string;
  detail?: string;
  /** With reason too_small: how many bytes are missing. */
  missing_bytes?: number;
}

export interface CandidateList {
  pool: string;
  guid: string;
  allowed: boolean;
  reason?: string;
  message?: string;
  old: OldDevice;
  candidates: Candidate[];
}

export interface VdevOptions {
  temporary?: boolean;
  newDevice?: string;
}

/** A vdev with a menu: a disk or file, not a group or a hot spare. */
export function hasVdevMenu(v: Vdev, cls: VdevGroup['class']): boolean {
  return !!v.guid && !v.children?.length && (v.type === 'disk' || v.type === 'file') && cls !== 'spare';
}

/** Why an action does not fit the device state, or null. */
export function vdevBlocked(p: Pool, v: Vdev, a: VdevAction): MessageKey | null {
  if (p.read_only) return 'action.error.pool_read_only';
  if (a === 'offline' && v.state === 'OFFLINE') return 'action.error.vdev_already_offline';
  if (a === 'online' && v.state === 'ONLINE') return 'action.error.vdev_already_online';
  return null;
}

const base = (pool: string, guid: string): string => `/api/pools/${encodeURIComponent(pool)}/vdevs/${guid}`;

export function fetchCandidates(pool: string, guid: string): Promise<CandidateList> {
  return apiFetch<CandidateList>(`${base(pool, guid)}/candidates`);
}

export function previewVdev(pool: string, guid: string, a: VdevAction, o: VdevOptions): Promise<VdevActionInfo> {
  const q = new URLSearchParams();
  if (o.temporary) q.set('temporary', 'true');
  if (o.newDevice) q.set('new_device', o.newDevice);
  return apiFetch<VdevActionInfo>(`${base(pool, guid)}/actions/${a}?${q}`);
}

export function runVdev(
  pool: string,
  guid: string,
  a: VdevAction,
  o: VdevOptions,
  confirmName?: string,
): Promise<{ warning?: string }> {
  const body: Record<string, unknown> = { confirm: true };
  if (o.temporary) body.temporary = true;
  if (o.newDevice) body.new_device = o.newDevice;
  if (confirmName !== undefined) body.confirm_name = confirmName;
  return apiFetch(`${base(pool, guid)}/actions/${a}`, { method: 'POST', body });
}
