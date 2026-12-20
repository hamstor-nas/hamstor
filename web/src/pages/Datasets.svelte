<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import DatasetBadges from '../components/DatasetBadges.svelte';
  import DatasetDialog from '../components/DatasetDialog.svelte';
  import StaleLabel from '../components/StaleLabel.svelte';
  import StatusIcon from '../components/StatusIcon.svelte';
  import { depth, onMeansLz4, treeRows } from '../lib/datasets';
  import { propText } from '../lib/datasetText';
  import { flash } from '../lib/flash.svelte';
  import { formatBytes, formatNumber } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { links, navigate } from '../lib/router.svelte';

  let dialog = $state<DatasetDialog | null>(null);
  let notice = $state<string | null>(flash.take());
  let warning = $state<string | undefined>();
  let pool = $state('all');
  let search = $state('');

  const status = $derived(live.datasets);
  const datasets = $derived(status?.datasets ?? []);
  const pools = $derived([...new Set(datasets.map((d) => d.pool))]);
  // The pool can be gone while its filter is still set.
  const filter = $derived(pools.includes(pool) ? pool : 'all');
  const rows = $derived(treeRows(datasets, filter, search));

  const size = (n: number | null) => (n === null ? '–' : formatBytes(n));

  function create(): void {
    notice = null;
    warning = undefined;
    dialog?.create(filter === 'all' ? (pools[0] ?? '') : filter);
  }
</script>

<div class="head">
  <h1>{t('nav.datasets')}</h1>
  <button type="button" class="primary" disabled={!status?.available || !!status.error || pools.length === 0} onclick={create}>
    {t('dataset.create.button')}
  </button>
</div>

{#if notice}
  <div class="notice" class:warning={!!warning} role="status">
    <StatusIcon level={warning ? 'warning' : 'good'} />
    <div>
      <span>{notice}</span>
      {#if warning}<span class="mono" lang="en">{warning}</span>{/if}
    </div>
  </div>
{/if}

<DatasetDialog
  bind:this={dialog}
  onDone={(text, message) => {
    notice = text;
    warning = message;
  }}
/>

<div class="filters">
  <label>
    <span>{t('list.search')}</span>
    <input type="search" bind:value={search} placeholder={t('datasets.searchPlaceholder')} />
  </label>
  <label>
    <span>{t('dataset.pool')}</span>
    <select value={filter} onchange={(e) => (pool = e.currentTarget.value)}>
      <option value="all">{t('list.all')}</option>
      {#each pools as p (p)}
        <option value={p}>{p}</option>
      {/each}
    </select>
  </label>
</div>

{#if status === null}
  <p class="muted" aria-busy="true">{t('app.loading')}</p>
{:else if status.error && datasets.length === 0}
  <p class="critical-text">{t('dataset.error.zfs_command_failed')}</p>
{:else if status.available && datasets.length === 0}
  <div class="empty muted">
    {t('datasets.none')} <a href={links.pools}>{t('nav.pools')}</a>
  </div>
{:else if datasets.length > 0}
  <StaleLabel time={status.stale_since} />
  <div class="table-wrap" class:stale={!!status.stale_since}>
    <table>
      <thead>
        <tr>
          <th class="name">{t('dataset.name')}</th>
          <th class="numeric" title={t('dataset.tip.used')}>{t('dataset.used')}</th>
          <th class="numeric" title={t('dataset.tip.available')}>{t('dataset.available')}</th>
          <th class="numeric" title={t('dataset.tip.referenced')}>{t('dataset.referenced')}</th>
          <th class="numeric" title={t('dataset.tip.snapshots')}>{t('dataset.snapshots')}</th>
          <th>{t('dataset.prop.mountpoint')}</th>
          <th>{t('dataset.mounted')}</th>
          <th>{t('dataset.prop.compression')}</th>
          <th class="numeric">{t('dataset.prop.quota')}</th>
        </tr>
      </thead>
      <tbody>
        {#each rows as { dataset: d, context } (d.name)}
          <!-- The name is a link for keyboard and screen reader users; the
               row click is a mouse shortcut. -->
          <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
          <tr class:context onclick={() => navigate(links.dataset(d.name))}>
            <td class="name" style:--depth={depth(d.name)}>
              <span class="entry">
                <a href={links.dataset(d.name)} aria-label={d.name} title={d.name}>{d.name.split('/').at(-1)}</a>
                <DatasetBadges dataset={d} />
              </span>
            </td>
            <td class="numeric">{size(d.used)}</td>
            <td class="numeric">{size(d.available)}</td>
            <td class="numeric">{size(d.referenced)}</td>
            <td class="numeric">
              {size(d.used_by_snapshots)}
              {#if d.snapshots === null}
                <span class="muted" title={t('dataset.snapshotsUnknown')}>(?)</span>
              {:else}
                <a
                  href={links.datasetSnapshots(d.name)}
                  aria-label={t('dataset.snapshotsOf', { count: d.snapshots, name: d.name })}
                  title={t('dataset.snapshotsOf', { count: d.snapshots, name: d.name })}
                  onclick={(e) => e.stopPropagation()}>({formatNumber(d.snapshots)})</a
                >
              {/if}
            </td>
            <td class="path">{d.mountpoint || '–'}</td>
            <td>{d.type === 'volume' ? '–' : d.mounted ? t('value.yes') : t('value.no')}</td>
            <td>{propText('compression', d.compression, onMeansLz4(live.pools, d.name)) || '–'}</td>
            <td class="numeric">{d.quota && d.quota !== 'none' ? propText('quota', d.quota, false) : '–'}</td>
          </tr>
        {:else}
          <tr><td colspan="9" class="muted">{t('list.noMatch')}</td></tr>
        {/each}
      </tbody>
    </table>
  </div>
{/if}

<style>
  .head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 1rem;
  }

  .notice {
    display: flex;
    gap: 0.5rem;
    align-items: center;
    margin-bottom: 1rem;
    padding: 0.75rem 1rem;
    border: 1px solid var(--border);
    border-left: 4px solid var(--status-good);
    border-radius: 8px;
  }

  .notice.warning {
    border-left-color: var(--status-warning);
  }

  .notice div {
    display: flex;
    flex-direction: column;
    overflow-wrap: anywhere;
  }

  .filters {
    display: flex;
    flex-wrap: wrap;
    gap: 0.75rem 1.5rem;
    margin-bottom: 1rem;
  }

  .filters label {
    display: flex;
    align-items: center;
    gap: 0.5rem;
  }

  .empty {
    padding: 1.5rem;
    border: 1px dashed var(--border);
    border-radius: 8px;
    text-align: center;
  }

  td.name {
    padding-left: calc(0.75rem + var(--depth) * 1.25rem);
    min-width: 10rem;
  }

  .entry {
    display: inline-flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.15rem 0.5rem;
    overflow-wrap: anywhere;
  }

  .path {
    overflow-wrap: anywhere;
    min-width: 8rem;
  }

  tbody tr {
    cursor: pointer;
  }

  tbody tr:hover {
    background: var(--hover);
  }

  tr.context td {
    color: var(--muted);
  }

  .mono {
    font-family: ui-monospace, monospace;
    font-size: 0.85rem;
  }

  .muted {
    color: var(--muted);
  }

  .critical-text {
    color: var(--status-critical-text);
  }

  button:disabled {
    cursor: not-allowed;
  }
</style>
