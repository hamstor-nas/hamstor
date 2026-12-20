<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import CreatePoolDialog from '../components/CreatePoolDialog.svelte';
  import HealthBadge from '../components/HealthBadge.svelte';
  import ImportDialog from '../components/ImportDialog.svelte';
  import StatusIcon from '../components/StatusIcon.svelte';
  import { flash } from '../lib/flash.svelte';
  import ReadOnlyBadge from '../components/ReadOnlyBadge.svelte';
  import ScanSummary from '../components/ScanSummary.svelte';
  import StaleLabel from '../components/StaleLabel.svelte';
  import { formatBytes, formatPercent } from '../lib/format';
  import { t, type MessageKey } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { healthRank, usageKnown, type Pool } from '../lib/pools';
  import { links, navigate } from '../lib/router.svelte';

  type Column = 'name' | 'health' | 'size' | 'allocated' | 'free' | 'fragmentation' | 'scan' | 'root';

  const columns: { key: Column; label: MessageKey; numeric?: boolean; tip?: MessageKey }[] = [
    { key: 'name', label: 'pool.name' },
    { key: 'health', label: 'pool.health', tip: 'term.health' },
    { key: 'size', label: 'pool.size', numeric: true },
    { key: 'allocated', label: 'pool.used', numeric: true },
    { key: 'free', label: 'pool.free', numeric: true },
    { key: 'fragmentation', label: 'pool.fragmentation', numeric: true, tip: 'term.fragmentation' },
    { key: 'scan', label: 'pool.scan', tip: 'term.scrub' },
    { key: 'root', label: 'pool.rootPool', tip: 'term.rootPool' },
  ];

  let importDialog = $state<ImportDialog | null>(null);
  let createDialog = $state<CreatePoolDialog | null>(null);
  // Success message of an import or a new pool here, or of an export on the
  // pool page; with a warning if ZFS printed one.
  let notice = $state<string | null>(flash.take());
  let warning = $state<string | undefined>();

  function open(dialog: { show(): unknown } | null): void {
    notice = null;
    warning = undefined;
    dialog?.show();
  }

  function done(text: string, message?: string): void {
    notice = text;
    warning = message;
  }

  let search = $state('');
  let healthFilter = $state('all');
  let sortKey = $state<Column>('name');
  let ascending = $state(true);

  const pools = $derived(live.pools?.pools ?? []);
  const healthOptions = $derived([...new Set(pools.map((p) => p.health))].sort());

  function sortValue(p: Pool, key: Column): string | number {
    switch (key) {
      case 'name':
        return p.name.toLowerCase();
      case 'health':
        return healthRank(p.health);
      case 'fragmentation':
        return usageKnown(p) ? (p.fragmentation ?? -1) : -1;
      case 'allocated':
      case 'free':
        return usageKnown(p) ? p[key] : -1;
      case 'scan':
        return p.scan.end_time ?? p.scan.start_time ?? '';
      case 'root':
        return p.is_root_pool ? 1 : 0;
      default:
        return p[key];
    }
  }

  const rows = $derived.by(() => {
    const q = search.trim().toLowerCase();
    const list = pools.filter(
      (p) => (healthFilter === 'all' || p.health === healthFilter) && (q === '' || p.name.toLowerCase().includes(q)),
    );
    return list.sort((a, b) => {
      const va = sortValue(a, sortKey);
      const vb = sortValue(b, sortKey);
      const cmp = va < vb ? -1 : va > vb ? 1 : a.name.localeCompare(b.name);
      return ascending ? cmp : -cmp;
    });
  });

  function sortBy(key: Column): void {
    if (sortKey === key) {
      ascending = !ascending;
    } else {
      sortKey = key;
      ascending = true;
    }
  }
</script>

<div class="head">
  <h1>{t('nav.pools')}</h1>
  <div class="buttons">
    {@render createButton()}
    <button type="button" class="secondary" disabled={!live.pools?.available} onclick={() => open(importDialog)}>
      {t('import.button')}
    </button>
  </div>
</div>

{#snippet createButton()}
  <button type="button" class="primary" disabled={!live.pools?.available} onclick={() => open(createDialog)}>
    {t('create.button')}
  </button>
{/snippet}

{#if notice}
  <div class="notice" class:warning={!!warning} role="status">
    <StatusIcon level={warning ? 'warning' : 'good'} />
    <div>
      <span>{notice}</span>
      {#if warning}<span class="mono" lang="en">{warning}</span>{/if}
    </div>
  </div>
{/if}

<CreatePoolDialog bind:this={createDialog} onCreated={done} />
<ImportDialog bind:this={importDialog} onImported={done} />

<div class="filters">
  <label>
    <span>{t('list.search')}</span>
    <input type="search" bind:value={search} placeholder={t('pools.searchPlaceholder')} />
  </label>
  <label>
    <span>{t('pool.health')}</span>
    <select bind:value={healthFilter}>
      <option value="all">{t('list.all')}</option>
      {#each healthOptions as h (h)}
        <option value={h}>{h}</option>
      {/each}
    </select>
  </label>
</div>

{#if live.pools === null}
  <p class="muted" aria-busy="true">{t('app.loading')}</p>
{:else if live.pools.available && !live.pools.error && pools.length === 0}
  <div class="empty">
    <p class="muted">{t('pools.none')}</p>
    {@render createButton()}
  </div>
{:else if pools.length > 0}
  <StaleLabel />
  <div class="table-wrap" class:stale={!!live.pools.stale_since}>
    <table>
      <thead>
        <tr>
          {#each columns as col (col.key)}
            <th
              class:numeric={col.numeric}
              aria-sort={sortKey === col.key ? (ascending ? 'ascending' : 'descending') : 'none'}
            >
              <button type="button" onclick={() => sortBy(col.key)} title={col.tip ? t(col.tip) : undefined}>
                {t(col.label)}
                <span class="arrow" aria-hidden="true">{sortKey === col.key ? (ascending ? '▲' : '▼') : ''}</span>
              </button>
            </th>
          {/each}
        </tr>
      </thead>
      <tbody>
        {#each rows as pool (pool.name)}
          <!-- The name is a link for keyboard and screen reader users; the
               row click is a mouse shortcut. -->
          <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
          <tr onclick={() => navigate(links.pool(pool.name))}>
            <td>
              <span class="pool-name">
                <a href={links.pool(pool.name)}>{pool.name}</a>
                {#if pool.read_only}<ReadOnlyBadge />{/if}
              </span>
            </td>
            <td><HealthBadge health={pool.health} /></td>
            <td class="numeric">{formatBytes(pool.size)}</td>
            {#if usageKnown(pool)}
              <td class="numeric">{formatBytes(pool.allocated)} <span class="muted">({formatPercent(pool.capacity)})</span></td>
              <td class="numeric">{formatBytes(pool.free)}</td>
              <td class="numeric">{pool.fragmentation === null ? '–' : formatPercent(pool.fragmentation)}</td>
            {:else}
              <td class="numeric" title={t('pool.usageNotReported')}>–</td>
              <td class="numeric" title={t('pool.usageNotReported')}>–</td>
              <td class="numeric" title={t('pool.usageNotReported')}>–</td>
            {/if}
            <td><ScanSummary scan={pool.scan} /></td>
            <td>
              {#if pool.is_root_pool}<span class="root-badge">{t('pool.rootPool')}</span>{/if}
            </td>
          </tr>
        {:else}
          <tr><td colspan={columns.length} class="muted">{t('list.noMatch')}</td></tr>
        {/each}
      </tbody>
    </table>
  </div>
  {#if pools.some((p) => !usageKnown(p))}
    <p class="muted small-note">– {t('pool.usageNotReported')}</p>
  {/if}
{/if}

<style>
  .pool-name {
    display: inline-flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.5rem;
  }

  .small-note {
    font-size: 0.85rem;
    margin-top: 0.5rem;
  }

  .head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 1rem;
    flex-wrap: wrap;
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

  .mono {
    font-family: ui-monospace, monospace;
    font-size: 0.85rem;
  }

  .buttons {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem;
  }

  .secondary {
    padding: 0.55rem 1rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
  }

  button:disabled {
    cursor: not-allowed;
  }

  .empty {
    padding: 1.5rem;
    border: 1px dashed var(--border);
    border-radius: 8px;
    text-align: center;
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

  .muted {
    color: var(--muted);
  }

  tbody tr {
    cursor: pointer;
  }

  tbody tr:hover {
    background: var(--hover);
  }

  th button {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
    padding: 0;
    border: none;
    background: none;
    color: inherit;
    font-weight: 600;
    white-space: nowrap;
  }

  .arrow {
    display: inline-block;
    width: 0.8em;
    font-size: 0.7em;
  }
</style>
