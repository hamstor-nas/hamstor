<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import PolicyTable from '../components/PolicyTable.svelte';
  import SnapshotPanel from '../components/SnapshotPanel.svelte';
  import { t } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { links } from '../lib/router.svelte';
  import type { SnapshotKind } from '../lib/snapshots';

  // The policies for automatic snapshots, and the snapshots of all datasets,
  // newest first.
  let panel = $state<SnapshotPanel | null>(null);
  let pool = $state('all');
  let dataset = $state('all');
  let kind = $state<SnapshotKind>('all');
  let search = $state('');

  const status = $derived(live.datasets);
  const datasets = $derived(status?.datasets ?? []);
  const pools = $derived([...new Set(datasets.map((d) => d.pool))]);
  // What a filter is set to can be gone.
  const poolFilter = $derived(pools.includes(pool) ? pool : 'all');
  const names = $derived(datasets.filter((d) => poolFilter === 'all' || d.pool === poolFilter).map((d) => d.name));
  const datasetFilter = $derived(names.includes(dataset) ? dataset : 'all');
</script>

<div class="head">
  <h1>{t('nav.snapshots')}</h1>
  <button type="button" class="primary" disabled={!status?.available || !!status.error || !panel?.canCreate()} onclick={() => panel?.create()}>
    {t('snapshot.create.button')}
  </button>
</div>

<PolicyTable />

<div class="filters">
  <label>
    <span>{t('list.search')}</span>
    <input type="search" bind:value={search} placeholder={t('snapshot.searchPlaceholder')} />
  </label>
  <label>
    <span>{t('dataset.pool')}</span>
    <select value={poolFilter} onchange={(e) => (pool = e.currentTarget.value)}>
      <option value="all">{t('list.all')}</option>
      {#each pools as p (p)}<option value={p}>{p}</option>{/each}
    </select>
  </label>
  <label>
    <span>{t('snapshot.dataset')}</span>
    <select value={datasetFilter} onchange={(e) => (dataset = e.currentTarget.value)}>
      <option value="all">{t('list.all')}</option>
      {#each names as n (n)}<option value={n}>{n}</option>{/each}
    </select>
  </label>
  <label>
    <span>{t('snapshot.kind')}</span>
    <select bind:value={kind}>
      <option value="all">{t('list.all')}</option>
      <option value="manual">{t('snapshot.kind.manual')}</option>
      <option value="automatic">{t('snapshot.kind.automatic')}</option>
      <option value="unmanaged">{t('snapshot.unmanaged')}</option>
    </select>
  </label>
</div>

{#if status === null}
  <p class="muted" aria-busy="true">{t('app.loading')}</p>
{:else if status.available && !status.error && datasets.length === 0}
  <div class="empty muted">{t('datasets.none')} <a href={links.pools}>{t('nav.pools')}</a></div>
{:else if status.available}
  <SnapshotPanel bind:this={panel} pool={poolFilter} dataset={datasetFilter} {kind} {search} />
{/if}

<style>
  .head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 1rem;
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
    min-width: 0;
    max-width: 100%;
  }

  .filters select {
    min-width: 0;
    max-width: 21rem;
  }

  .empty {
    padding: 1.5rem;
    border: 1px dashed var(--border);
    border-radius: 8px;
    text-align: center;
  }

  .muted {
    color: var(--muted);
  }

  button:disabled {
    cursor: not-allowed;
  }
</style>
