// SPDX-License-Identifier: AGPL-3.0-only

// Wiping a drive: POST /api/drives/{id}/wipe (with dry_run for the preview)
// and the texts for it. The server checks everything again. Tested in
// web/test/wipe.test.js.

import { ApiError, apiFetch } from './api';
import { candidateReason } from './candidates';
import { t, type MessageKey } from './i18n.svelte';

/** Something a wipe removes; type is the name from lsblk and wipefs. */
export interface Signature {
  /** Kernel name of the disk or partition. */
  device: string;
  type: string;
  /** Name in a ZFS pool label, if known. */
  pool?: string;
}

/** Part of a drive in the drive list. */
export interface WipeInfo {
  /** Opaque ID; empty without a stable name. */
  id: string;
  allowed: boolean;
  reason?: string;
  detail?: string;
  found: Signature[];
  /**
   * No partition table, partition, signature or holder, and in no pool (from
   * lsblk). The current state only: old data was not necessarily overwritten.
   */
  empty: boolean;
}

export interface WipePreview {
  id: string;
  /** Kernel name; has to be typed. */
  device: string;
  model: string;
  size: number;
  usb: boolean;
  found: Signature[];
  /** The exact command lines; display only. */
  commands: string[];
}

/**
 * Whether the wipe can be sent: the typed kernel name and, for a USB drive,
 * the checkbox. The same for an empty drive: "empty" comes from signatures
 * and cannot prove that no data is on it.
 */
export function wipeReady(preview: WipePreview | null, typedName: string, usbConfirmed: boolean): boolean {
  return !!preview && typedName === preview.device && (!preview.usb || usbConfirmed);
}

/**
 * Whether the dialog says that the drive looks empty: the list says so
 * (wipe.empty) and the preview, which also asks wipefs, found nothing either.
 */
export function looksEmpty(listEmpty: boolean, preview: WipePreview | null): boolean {
  return listEmpty && !!preview && preview.found.length === 0;
}

const ownReasons = ['swap', 'in_use', 'efi_partition', 'efi_unknown', 'state_unknown', 'too_small_to_wipe'];

/** Why a drive cannot be wiped. */
export function wipeReason(code: string, detail?: string): string {
  if (!ownReasons.includes(code)) return candidateReason(code, detail);
  const text = t(`wipe.reason.${code}` as MessageKey);
  return detail ? `${text} (${detail})` : text;
}

/** What a signature is, e.g. "ZFS pool label (tank)". */
export function signatureText(s: Signature): string {
  const name = s.type;
  if (name === 'zfs_member') return s.pool ? t('wipe.found.zfsPool', { pool: s.pool }) : t('wipe.found.zfs');
  if (name === 'gpt' || name === 'dos') return t('wipe.found.table', { name: name === 'gpt' ? 'GPT' : 'MBR' });
  if (name === 'PMBR') return t('wipe.found.table', { name });
  if (name === 'partition') return t('wipe.found.partition');
  if (name === 'crypto_LUKS') return t('wipe.found.luks');
  if (name.startsWith('LVM')) return t('wipe.found.lvm');
  if (name === 'linux_raid_member') return t('wipe.found.raid', { name: 'md' });
  if (name.endsWith('_raid_member')) return t('wipe.found.raid', { name: name.replace('_raid_member', '') });
  if (name === 'swap') return t('wipe.found.swap');
  if (name === 'unknown') return t('wipe.found.unknown');
  return t('wipe.found.filesystem', { name });
}

/** Error codes with a text of their own. */
const knownErrors = [
  'drive_not_found',
  'drive_not_wipeable',
  'drive_list_failed',
  'action_in_progress',
  'confirmation_required',
  'confirmation_mismatch',
  'usb_not_confirmed',
  'wipe_failed',
  'wipe_incomplete',
  'wipe_timeout',
];

export function wipeFailure(err: unknown): { text: string; detail?: string } {
  if (!(err instanceof ApiError)) return { text: t('action.error.network') };
  if (err.code === 'csrf_token_invalid' || err.code === 'cross_origin_request') return { text: t(`action.error.${err.code}`) };
  if (!knownErrors.includes(err.code)) return { text: t('action.error.generic') };
  const text = t(`wipe.error.${err.code}` as MessageKey);
  if (err.code === 'drive_not_wipeable') return { text: `${text} ${err.device ?? ''}: ${wipeReason(err.reason ?? '', err.detail)}` };
  return { text, detail: err.detail };
}

const path = (id: string) => `/api/drives/${encodeURIComponent(id)}/wipe`;

export function previewWipe(id: string): Promise<WipePreview> {
  return apiFetch<WipePreview>(path(id), { method: 'POST', body: { dry_run: true } });
}

export function runWipe(id: string, usbConfirmed: boolean, confirmName: string): Promise<{ device: string }> {
  return apiFetch(path(id), {
    method: 'POST',
    body: { confirm: true, confirm_name: confirmName, usb_confirmed: usbConfirmed },
  });
}
