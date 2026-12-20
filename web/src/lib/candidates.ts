// SPDX-License-Identifier: AGPL-3.0-only

// Texts for the reasons why a disk cannot be used (new pool, replacement).

import { t, type MessageKey } from './i18n.svelte';

const reasons = [
  'system_disk',
  'in_pool',
  'mounted',
  'zfs_label',
  'luks',
  'has_partitions',
  'has_signature',
  'has_partition_table',
  'in_use',
  'read_only',
  'no_medium',
  'no_by_id',
  'too_small',
];

export function candidateReason(code: string, detail?: string): string {
  const text = reasons.includes(code)
    ? t(`candidate.${code}` as MessageKey)
    : t('action.error.device_not_eligible');
  return detail ? `${text} (${detail})` : text;
}
