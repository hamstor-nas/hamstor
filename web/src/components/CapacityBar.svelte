<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { formatPercent } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { capacityLevel } from '../lib/pools';
  import StatusIcon from './StatusIcon.svelte';

  // Used capacity as a bar. Colors follow the thresholds (80 % warning,
  // 90 % critical); above a threshold an icon is shown as well.
  let { percent }: { percent: number } = $props();
  const level = $derived(capacityLevel(percent));
</script>

<div class="capacity">
  <div
    class="bar"
    role="meter"
    aria-valuemin="0"
    aria-valuemax="100"
    aria-valuenow={percent}
    aria-label={t('pool.capacity')}
    title={t('term.capacity')}
  >
    <div class="fill {level}" style:width="{Math.min(100, Math.max(0, percent))}%"></div>
  </div>
  <span class="label">
    {#if level !== 'good'}
      <StatusIcon {level} size="0.95rem" />
      <span class="visually-hidden">{t(`capacity.${level}`)}</span>
    {/if}
    {formatPercent(percent)}
  </span>
</div>

<style>
  .capacity {
    display: flex;
    align-items: center;
    gap: 0.5rem;
  }

  .bar {
    flex: 1;
    min-width: 4rem;
    height: 0.6rem;
    border-radius: 999px;
    background: var(--track);
    overflow: hidden;
  }

  .fill {
    height: 100%;
    border-radius: inherit;
  }

  .good {
    background: var(--status-good);
  }

  .warning {
    background: var(--status-warning);
  }

  .critical {
    background: var(--status-critical);
  }

  .label {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
    min-width: 3.5rem;
    justify-content: flex-end;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }
</style>
