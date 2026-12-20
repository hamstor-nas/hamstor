<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import type { Dataset } from '../lib/datasets';
  import { t } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { policyLevel } from '../lib/policies';
  import ReadOnlyBadge from './ReadOnlyBadge.svelte';

  // What is special about a dataset: volume, read-only, encrypted, automatic
  // snapshots.
  let { dataset: d }: { dataset: Dataset } = $props();

  const policy = $derived(live.policies?.policies.find((p) => p.dataset === d.name && p.enabled));
  const problem = $derived(!!policy && policyLevel(policy) === 'warning');
</script>

{#if d.type === 'volume'}<span class="badge" title={t('dataset.volumeNote')}>{t('dataset.volume')}</span>{/if}
{#if d.read_only}<ReadOnlyBadge tip={t('dataset.readOnlyTip')} />{/if}
{#if d.encrypted}
  <span class="badge" class:locked={!d.key_loaded} title={d.key_loaded ? undefined : t('dataset.lockedTip')}>
    {d.key_loaded ? t('dataset.encrypted') : t('dataset.locked')}
  </span>
{/if}
{#if policy}
  <span class="badge" class:locked={problem} title={t(problem ? 'policy.badgeProblem' : 'policy.badgeTip')}>{t('policy.badge')}</span>
{/if}

<style>
  .badge {
    display: inline-block;
    padding: 0.05rem 0.5rem;
    border: 1px solid var(--border);
    border-radius: 999px;
    color: var(--text);
    font-size: 0.75rem;
    font-weight: 600;
    line-height: 1.5;
    white-space: nowrap;
  }

  .locked {
    border-color: var(--status-warning);
  }
</style>
