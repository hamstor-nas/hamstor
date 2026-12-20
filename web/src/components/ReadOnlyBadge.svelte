<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { t } from '../lib/i18n.svelte';

  // Marks a pool imported read-only: lock icon, text and an amber outline
  // (a note, not an error). With tip, it marks a dataset.
  let { tip }: { tip?: string } = $props();
</script>

<span class="read-only-badge" title={tip ?? t('pool.readOnlyTip')}>
  <svg viewBox="0 0 16 16" width="0.8rem" height="0.8rem" aria-hidden="true" focusable="false">
    <path class="shackle" d="M5 7V5a3 3 0 0 1 6 0v2" />
    <rect x="3" y="7" width="10" height="7.5" rx="1.5" />
  </svg>
  {t('pool.readOnly')}
</span>

<style>
  .read-only-badge {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    padding: 0.05rem 0.5rem;
    border: 1px solid var(--status-warning);
    border-radius: 999px;
    color: var(--text);
    font-size: 0.75rem;
    font-weight: 600;
    line-height: 1.5;
    white-space: nowrap;
    cursor: help;
  }

  rect {
    fill: currentColor;
  }

  .shackle {
    fill: none;
    stroke: currentColor;
    stroke-width: 1.8;
  }
</style>
