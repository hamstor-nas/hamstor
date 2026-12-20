// SPDX-License-Identifier: AGPL-3.0-only

// Warning texts of the preview of a new pool. Tested in
// web/test/poolCreateText.test.js.

import { formatBytes } from './format';
import { t } from './i18n.svelte';
import type { CreateDisk, CreatePreview } from './poolCreate';

/** Names the smallest and the largest disk and how much they differ. */
function sizesRefused(disks: Pick<CreateDisk, 'device' | 'size'>[]): string {
  const bySize = [...disks].sort((a, b) => a.size - b.size);
  const small = bySize[0];
  const large = bySize[bySize.length - 1];
  // One decimal; more if both sizes would read the same.
  let digits = 1;
  while (digits < 3 && formatBytes(small.size, digits) === formatBytes(large.size, digits)) digits++;
  return t('create.warning.sizes_refused', {
    small: small.device,
    smallSize: formatBytes(small.size, digits),
    large: large.device,
    largeSize: formatBytes(large.size, digits),
    difference: formatBytes(large.size - small.size, 1),
  });
}

export function warningText(
  warning: CreatePreview['warnings'][number],
  disks: Pick<CreateDisk, 'device' | 'size'>[],
): string {
  return warning === 'sizes_refused' ? sizesRefused(disks) : t(`create.warning.${warning}`);
}
