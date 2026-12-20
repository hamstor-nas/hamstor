// SPDX-License-Identifier: AGPL-3.0-only

// The question before a policy for automatic snapshots is removed. Removing
// it never deletes a snapshot. Tested in web/test/policyRemoval.test.js.

import type { ConfirmAction } from '../components/ConfirmDialog.svelte';
import { formatNumber } from './format';
import { t } from './i18n.svelte';
import { removePolicy, type Policy } from './policies';
import { fetchSnapshots } from './snapshots';

/** What happens to the snapshots of the policy; count is null if not known. */
export function removalText(count: number | null): string {
  if (count === null) return t('policy.remove.textUnknown');
  return count === 0 ? t('policy.remove.textNone') : t('policy.remove.text', { count: formatNumber(count) });
}

/** Counts the snapshots of a policy now. Nothing is removed before run. */
export async function removal(policy: Policy, after?: () => void): Promise<ConfirmAction> {
  let count: number | null = null;
  try {
    // A dataset that is gone may have been renamed: look everywhere then.
    const list = await fetchSnapshots(policy.orphaned ? undefined : policy.dataset);
    count = list.filter((s) => s.automatic && s.policy === policy.id).length;
  } catch {
    // The snapshots stay in any case; the question does without the number.
  }
  return {
    title: t('policy.remove.title', { name: policy.dataset }),
    texts: [removalText(count)],
    submit: t('policy.remove.button'),
    run: async () => {
      await removePolicy(policy.dataset);
      after?.();
    },
  };
}
