// SPDX-License-Identifier: AGPL-3.0-only

// Pool write actions: GET (preview) and POST (run) on
// /api/pools/{name}/actions/{action}. The server checks everything again;
// the rules here only decide which buttons are enabled.

import { apiFetch } from './api';
import { vdevErrors, type Pool, type Vdev } from './pools';

export type PoolAction = 'scrub-start' | 'scrub-pause' | 'scrub-stop' | 'clear' | 'export';

/** The maintenance actions shown as a row of buttons; export is separate. */
export const poolActions: PoolAction[] = ['scrub-start', 'scrub-pause', 'scrub-stop', 'clear'];

/** Answer of the preview endpoint. */
export interface ActionInfo {
  action: PoolAction;
  pool: string;
  confirm: 'simple' | 'typed';
  /** The exact command line that would run; display only. */
  command: string;
  allowed: boolean;
  reason?: string;
  /** Explains the reason, e.g. the protected mount targets. */
  message?: string;
  /** Network shares of the pool that stop working (export). */
  shares?: string[];
}

/** Answer of a successful run. */
export interface ActionResult {
  action: PoolAction;
  pool: string;
  command: string;
  result: 'success';
}

/** Error codes the UI translates; others show a generic message. */
export const knownActionErrors = [
  'scrub_running',
  'resilver_running',
  'no_scrub_running',
  'scrub_already_paused',
  'pool_suspended',
  'pool_read_only',
  'zfs_action_timeout',
  'zfs_action_failed',
  'action_in_progress',
  'pool_not_found',
  'zfs_unavailable',
  'zfs_command_failed',
  'confirmation_required',
  'confirmation_mismatch',
  'csrf_token_invalid',
  'cross_origin_request',
  'protected',
  'protection_unknown',
  'pool_busy',
  'pool_name_conflict',
  'force_required',
  'force_not_needed',
  'pool_not_importable',
  'import_pool_not_found',
  'scan_required',
  'invalid_guid',
  'vdev_not_found',
  'vdev_not_a_device',
  'vdev_is_spare',
  'vdev_already_offline',
  'vdev_already_online',
  'vdev_replacing',
  'no_valid_replicas',
  'device_required',
  'device_not_found',
  'device_not_eligible',
  'device_too_small',
  'device_in_use',
  'device_not_clean',
  'device_list_failed',
  'invalid_pool_name',
  'invalid_layout',
  'not_enough_disks',
  'duplicate_device',
  'invalid_option',
  'invalid_mountpoint',
  'mountpoint_not_empty',
  'mountpoint_in_use',
  'unknown_compatibility',
  'compatibility_feature',
  'usb_not_confirmed',
  'sizes_differ',
] as const;

function anyVdevErrors(vdevs: Vdev[]): boolean {
  return vdevs.some((v) => vdevErrors(v) > 0 || anyVdevErrors(v.children ?? []));
}

/** Whether an action fits the pool's current state (same rules as the
 *  server; an unknown scan state leaves the decision to zpool). */
export function actionEnabled(p: Pool, action: PoolAction): boolean {
  if (action === 'export') return true; // the preview tells (protected pools)
  if (p.read_only) return false;
  const s = p.scan;
  const scrubbing = s.state === 'scanning' && s.function === 'scrub';
  switch (action) {
    case 'scrub-start':
      if (s.state === 'scanning' && s.function === 'resilver') return false;
      return !(s.state === 'scanning' && (s.function === 'scrub' || s.function === 'error_scrub') && !s.paused);
    case 'scrub-pause':
      return s.state === 'unknown' || (scrubbing && !s.paused);
    case 'scrub-stop':
      return s.state === 'unknown' || scrubbing;
    case 'clear':
      // Something to clear: a pool that is not ONLINE (clear also brings
      // faulted devices back), known data errors or device error counters.
      return (
        p.health !== 'ONLINE' ||
        (p.data_errors ?? 0) > 0 ||
        anyVdevErrors((p.vdev_groups ?? []).flatMap((g) => g.vdevs))
      );
  }
}

function path(pool: string, action: PoolAction): string {
  return `/api/pools/${encodeURIComponent(pool)}/actions/${action}`;
}

export function fetchPreview(pool: string, action: PoolAction): Promise<ActionInfo> {
  return apiFetch<ActionInfo>(path(pool, action));
}

/** Runs an action; confirmName is the typed pool name for "typed" actions. */
export function runAction(pool: string, action: PoolAction, confirmName?: string): Promise<ActionResult> {
  const body = confirmName === undefined ? { confirm: true } : { confirm: true, confirm_name: confirmName };
  return apiFetch<ActionResult>(path(pool, action), { method: 'POST', body });
}
