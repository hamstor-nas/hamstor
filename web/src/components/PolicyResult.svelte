<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { reasonText } from '../lib/alertText';
  import { formatDateTime } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { runReason, type Policy } from '../lib/policies';
  import { shortName } from '../lib/snapshots';

  // The last run of a policy and its result.
  let { policy: p }: { policy: Policy } = $props();

  const run = $derived(p.last_run);
</script>

{#if !run}
  <span class="muted">{t('policy.noRun')}</span>
{:else}
  <span class="nowrap">{formatDateTime(run.time)}</span>:
  {#if run.result === 'created'}
    {t('policy.result.created')} <span class="name">{shortName(run.snapshot ?? '')}</span>
  {:else}
    {reasonText(runReason(run))}
    {#if p.missing}{t('policy.retry')}{/if}
  {/if}
{/if}

<style>
  .nowrap {
    white-space: nowrap;
  }

  .name {
    overflow-wrap: anywhere;
  }

  .muted {
    color: var(--muted);
  }
</style>
