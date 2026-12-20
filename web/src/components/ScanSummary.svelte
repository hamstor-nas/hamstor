<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { formatBytes, formatDateTime, formatPercent } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import type { Scan } from '../lib/pools';

  // One-line summary of the last or running scrub/resilver.
  // showResult: also say what was repaired, or that there were no errors.
  let { scan, showResult = false }: { scan: Scan; showResult?: boolean } = $props();

  // For a resilver, this counts the data copied to the new device.
  const repaired = $derived(scan.function !== 'resilver' && scan.repaired > 0);
</script>

{#if scan.function === 'none'}
  <span class="muted">{t('scan.never')}</span>
{:else if scan.state === 'scanning'}
  <span>
    {t(`scan.fn.${scan.function}`)}:
    {scan.paused ? t('scan.paused') : t('scan.running')}
    {#if scan.percent !== null}({formatPercent(scan.percent, 1)}){/if}
  </span>
{:else if scan.state === 'unknown'}
  <span>
    {t(`scan.fn.${scan.function}`)}: {t('scan.state.unknown')} ({scan.state_raw})
    {#if scan.percent !== null}· {formatPercent(scan.percent, 1)}{/if}
  </span>
{:else if scan.state === 'canceled'}
  <span>{t(`scan.fn.${scan.function}`)}: {t('scan.canceled')}</span>
{:else}
  <span>
    {t(`scan.fn.${scan.function}`)}:
    {scan.end_time ? formatDateTime(scan.end_time) : t('scan.finished')}
    {#if scan.errors > 0}
      · <strong class="errors">{t('scan.errorsFound', { count: scan.errors })}</strong>
    {:else if showResult && !repaired}
      · {t('scan.noErrors')}
    {/if}
    {#if showResult && repaired}
      · {t('scan.repairedBytes', { bytes: formatBytes(scan.repaired) })}
    {/if}
  </span>
{/if}

<style>
  .muted {
    color: var(--muted);
  }

  .errors {
    color: var(--status-critical-text);
  }
</style>
