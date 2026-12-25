<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { formatBytes, formatNumber, formatPercent, formatUptime } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { eccLevel, modulesToName, type SystemInfo } from '../lib/system';
  import StatusIcon from './StatusIcon.svelte';

  // Host name, version, uptime, load, memory and memory errors (ECC). "–":
  // could not be read.
  let { system }: { system: SystemInfo } = $props();

  const counts = (c: { corrected: number | null; uncorrectable: number | null }) =>
    t('system.eccCounts', { corrected: number(c.corrected), uncorrectable: number(c.uncorrectable) });
  const number = (v: number | null) => (v === null ? t('system.eccUnknown') : formatNumber(v, 0));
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
  <div>
    <dt title={t('system.eccTip')}>{t('system.ecc')}</dt>
    <dd>
      {#if system.ecc.unreadable}
        <StatusIcon level="unknown" /> {t('system.eccUnreadable')}
      {:else if !system.ecc.detected}
        {t('system.eccNotDetected')}
        <div class="muted">{t('system.eccNotDetectedHint')}</div>
      {:else}
        <ul>
          {#each system.ecc.controllers as c (c.name)}
            <li>
              <StatusIcon level={eccLevel(c)} /> {c.name}: {counts(c)}
              {#each modulesToName(c) as m (m.name)}
                <div class="muted">{m.label || m.name}: {counts(m)}</div>
              {/each}
            </li>
          {/each}
        </ul>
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

  ul {
    list-style: none;
    margin: 0;
    padding: 0;
  }

  .muted {
    color: var(--muted);
    font-size: 0.875rem;
  }
</style>
