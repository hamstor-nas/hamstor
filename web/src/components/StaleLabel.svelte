<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { formatTime } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import StatusIcon from './StatusIcon.svelte';

  // Shown above data that is the last good result of a failed poll: the
  // pools unless another time is given.
  let { time = live.pools?.stale_since }: { time?: string } = $props();
  const since = $derived(time ?? null);
</script>

{#if since}
  <p class="stale-label">
    <StatusIcon level="critical" size="0.95rem" />
    {t('zfs.staleSince', { time: formatTime(since) })}
  </p>
{/if}

<style>
  .stale-label {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    margin: 0 0 0.5rem;
    color: var(--status-critical-text);
    font-weight: 600;
  }
</style>
