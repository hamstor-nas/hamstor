<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { headlineParts, reasonText } from '../lib/alertText';
  import { t } from '../lib/i18n.svelte';
  import type { Alert, LogEvent } from '../lib/notifications';
  import { links } from '../lib/router.svelte';

  // What an alert is about, with a link to the pool, dataset, drive or the
  // dashboard (memory), and
  // why. For an entry of the event log, event is its type; what is over needs
  // no reasons.
  let { alert, event }: { alert: Alert; event?: LogEvent['type'] } = $props();

  const parts = $derived(headlineParts(alert, event));
  const reasons = $derived(event !== 'cleared' && event !== 'gone');

  const href = $derived.by(() => {
    if (alert.type === 'snapshot_orphaned') return links.snapshots; // the dataset is gone
    if (alert.type === 'memory_errors') return links.dashboard; // the memory controllers are shown there
    if (alert.type.startsWith('snapshot_')) return links.dataset(alert.object);
    return alert.type.startsWith('pool_') ? links.pool(alert.object) : links.drive(alert.object);
  });
</script>

<div>
  {parts[0]}<a {href}>{alert.object}</a>{parts[1]}
  {#if alert.usb}<span class="usb-badge" title={t('drive.usbTip')}>USB</span>{/if}
  {#if alert.model}<span class="muted">({alert.model})</span>{/if}
</div>
{#if reasons}
  {#each alert.reasons as r, i (i)}
    <div class="muted">{reasonText(r)}</div>
  {/each}
{/if}

<style>
  .muted {
    color: var(--muted);
    font-size: 0.875rem;
  }
</style>
