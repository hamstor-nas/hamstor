<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import type { Level } from '../lib/pools';

  // A round status icon whose shape differs per level (check, exclamation,
  // cross, question mark), so the status does not depend on color alone.
  let { level, size = '1.1rem' }: { level: Level; size?: string } = $props();
</script>

<svg class="icon {level}" viewBox="0 0 16 16" width={size} height={size} aria-hidden="true" focusable="false">
  <circle cx="8" cy="8" r="8" />
  {#if level === 'good'}
    <path d="M4.5 8.3l2.3 2.3 4.7-4.9" />
  {:else if level === 'warning'}
    <path d="M8 4v5M8 11.6v.4" />
  {:else if level === 'critical'}
    <path d="M5.2 5.2l5.6 5.6M10.8 5.2l-5.6 5.6" />
  {:else}
    <path d="M6.2 6.2a1.9 1.9 0 1 1 2.6 1.8c-.5.2-.8.6-.8 1.1v.4M8 11.6v.4" />
  {/if}
</svg>

<style>
  .icon {
    flex: none;
    vertical-align: -0.15em;
  }

  circle {
    fill: var(--status-unknown);
  }

  .good circle {
    fill: var(--status-good);
  }

  .warning circle {
    fill: var(--status-warning);
  }

  .critical circle {
    fill: var(--status-critical);
  }

  path {
    fill: none;
    stroke: #fff;
    stroke-width: 1.8;
    stroke-linecap: round;
    stroke-linejoin: round;
  }

  .warning path {
    stroke: #1b2420;
  }
</style>
