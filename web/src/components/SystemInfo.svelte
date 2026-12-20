<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { formatBytes, formatNumber, formatPercent, formatUptime } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import type { SystemInfo } from '../lib/system';

  // Host name, version, uptime, load and memory. "–": could not be read.
  let { system }: { system: SystemInfo } = $props();
</script>

<dl>
  <div>
    <dt>{t('system.hostname')}</dt>
    <dd>{system.hostname || '–'}</dd>
  </div>
  <div>
    <dt>{t('system.version')}</dt>
    <dd>{system.version}</dd>
  </div>
  <div>
    <dt>{t('system.uptime')}</dt>
    <dd>{system.uptime_seconds === null ? '–' : formatUptime(system.uptime_seconds)}</dd>
  </div>
  <div>
    <dt title={t('system.loadTip')}>{t('system.load')}</dt>
    <dd>
      {#if system.load}
        {system.load.map((v) => formatNumber(v, 2)).join(' · ')}
        <span class="muted">({t('system.cpus', { n: system.cpus })})</span>
      {:else}
        –
      {/if}
    </dd>
  </div>
  <div>
    <dt title={t('system.memoryTip')}>{t('system.memory')}</dt>
    <dd>
      {#if system.memory}
        {t('pool.usedOf', { used: formatBytes(system.memory.used), size: formatBytes(system.memory.total) })}
        <span class="muted">({formatPercent((100 * system.memory.used) / system.memory.total)})</span>
      {:else}
        –
      {/if}
    </dd>
  </div>
</dl>

<style>
  dl {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(min(15rem, 100%), 1fr));
    gap: 0.75rem 1.5rem;
    margin: 0;
  }

  dt {
    color: var(--muted);
    font-size: 0.875rem;
  }

  dd {
    margin: 0;
    overflow-wrap: anywhere;
  }

  .muted {
    color: var(--muted);
    font-size: 0.875rem;
  }
</style>
