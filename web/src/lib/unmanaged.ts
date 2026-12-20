// SPDX-License-Identifier: AGPL-3.0-only

// Automatic snapshots that the current policy of their dataset did not make,
// e.g. after it was removed and created again: POST /api/snapshots/adopt and
// POST /api/snapshots/destroy-unmanaged. The server checks everything again
// (internal/zfs/unmanaged.go). Tested in web/test/unmanaged.test.js.

import { apiFetch } from './api';
import { t, type MessageKey } from './i18n.svelte';
import { blockedReason, type Blocked, type Policy } from './policies';
import { reasonText } from './alertText';
import { shortName, snapshotNameProblem, type Snapshot } from './snapshots';

/** Those of a dataset that are not from its current policy, also if that is off. */
export function leftovers(list: Snapshot[], dataset: string, policy: Policy | null): Snapshot[] {
  return list.filter((s) => {
    const problem = snapshotNameProblem(s.dataset, shortName(s.name), []);
    return s.automatic && s.dataset === dataset && s.policy !== policy?.id && (problem === null || problem === 'reserved');
  });
}

export interface AdoptPreview {
  dataset: string;
  /** Goes back with the request: it must not have changed. */
  policy: unknown;
  adopt: string[];
  refused: Blocked[];
  commands: string[];
  /** What the policy deletes right after. */
  delete: string[];
  blocked: Blocked[];
}

export interface UnmanagedSnapshot {
  snapshot: string;
  creation: string;
  used: number | null;
  command: string;
  /** Why it cannot be destroyed now. */
  code?: string;
}

export interface UnmanagedResult {
  dataset: string;
  result: 'success' | 'partly';
  done: string[];
  skipped: Blocked[];
  failed: Blocked[];
}

const post = <T>(action: string, body: object) => apiFetch<T>(`/api/snapshots/${action}`, { method: 'POST', body });

export const previewAdopt = (dataset: string) => post<AdoptPreview>('adopt', { dataset, dry_run: true });

/** Takes over what the preview listed, and nothing else. */
export const adopt = (p: AdoptPreview) =>
  post<UnmanagedResult>('adopt', { dataset: p.dataset, snapshots: p.adopt, policy: p.policy, delete: p.delete, confirm: true });

export const previewDestroy = (dataset: string) => post<{ snapshots: UnmanagedSnapshot[] }>('destroy-unmanaged', { dataset, dry_run: true });

export const destroyUnmanaged = (dataset: string, snapshots: string[], typed: string) =>
  post<UnmanagedResult>('destroy-unmanaged', { dataset, snapshots, confirm: true, confirm_name: typed });

const ownReasons = [
  'policy_changed',
  'snapshot_not_found',
  'snapshot_not_unmanaged',
  'snapshot_classes_invalid',
  'snapshot_not_attempted',
];

/** Why a snapshot was or would be skipped, with its name. */
export function skipText(b: Blocked): string {
  if (!ownReasons.includes(b.code)) return reasonText(blockedReason({ ...b, snapshot: shortName(b.snapshot) }));
  return `${shortName(b.snapshot)}: ${t(`unmanaged.reason.${b.code}` as MessageKey)}`;
}
