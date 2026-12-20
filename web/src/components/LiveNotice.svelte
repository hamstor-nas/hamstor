<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { formatTime } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import StatusIcon from './StatusIcon.svelte';

  // Hints above the content: lost live connection (all pages); ZFS not
  // available, pool state not readable, root pool unknown (pool pages).
  let { pools = true }: { pools?: boolean } = $props();
  const status = $derived(pools ? live.pools : null);
</script>

{#if live.connection === 'lost'}
  <div id="notice-live" tabindex="-1" class="notice warning" role="status">
    <StatusIcon level="warning" />
    <span>{t('live.lost')}</span>
  </div>
{/if}

{#if status?.root_pool_status === 'unknown'}
  <div class="notice warning" role="status">
    <StatusIcon level="warning" />
    <span>{t('zfs.rootPoolUnknown')}</span>
  </div>
{/if}

{#if status && !status.available}
  <div id="notice-zfs" tabindex="-1" class="notice unknown" role="status">
    <StatusIcon level="unknown" />
    <div>
      <strong>{t('zfs.unavailable')}</strong>
      <span>
        {status.reason === 'zpool_not_found'
          ? t('zfs.reason.zpool_not_found')
          : status.reason === 'module_not_loaded'
            ? t('zfs.reason.module_not_loaded')
            : t('zfs.reason.unknown')}
      </span>
    </div>
  </div>
{:else if status?.error}
  <div id="notice-zfs" tabindex="-1" class="notice critical" role="alert">
    <StatusIcon level="critical" />
    <span>
      {t('zfs.commandFailed')}
      {#if status.stale_since}{t('zfs.showingStale', { time: formatTime(status.stale_since) })}{/if}
    </span>
  </div>
{/if}

<style>
  .notice {
    display: flex;
    align-items: flex-start;
    gap: 0.6rem;
    margin-bottom: 1rem;
    padding: 0.75rem 1rem;
    border: 1px solid var(--border);
    border-left-width: 4px;
    border-radius: 8px;
    background: var(--surface);
  }

  .notice div {
    display: flex;
    flex-direction: column;
  }

  .warning {
    border-left-color: var(--status-warning);
  }

  .critical {
    border-left-color: var(--status-critical);
  }

  .unknown {
    border-left-color: var(--status-unknown);
  }
</style>
