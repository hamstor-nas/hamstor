<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import DriveHealth from '../components/DriveHealth.svelte';
  import DrivesNotice from '../components/DrivesNotice.svelte';
  import StatusIcon from '../components/StatusIcon.svelte';
  import WipeDialog from '../components/WipeDialog.svelte';
  import { formatBytes, formatHours, formatTemperature } from '../lib/format';
  import { t, type MessageKey } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { driveHealthRank, driveTypes, healthStates, type Drive } from '../lib/drives';
  import { links, navigate } from '../lib/router.svelte';
  import { wipeReason } from '../lib/wipe';

  type Column = 'id' | 'model' | 'serial' | 'size' | 'type' | 'temperature' | 'health' | 'hours' | 'pool';

  const columns: { key: Column; label: MessageKey; numeric?: boolean; tip?: MessageKey }[] = [
    { key: 'id', label: 'drive.device' },
    { key: 'model', label: 'drive.model' },
    { key: 'serial', label: 'drive.serial' },
    { key: 'size', label: 'drive.size', numeric: true },
    { key: 'type', label: 'drive.type' },
    { key: 'temperature', label: 'drive.temperature', numeric: true, tip: 'term.driveTemperature' },
    { key: 'health', label: 'drive.health', tip: 'term.smart' },
    { key: 'hours', label: 'drive.powerOn', numeric: true },
    { key: 'pool', label: 'drive.pool' },
  ];

  let wipeDialog = $state<WipeDialog | null>(null);
  let wiped = $state('');
  let search = $state('');
  let healthFilter = $state('all');
  let typeFilter = $state('all');
  let sortKey = $state<Column>('id');
  let ascending = $state(true);

  const status = $derived(live.drives);
  const drives = $derived(status?.drives ?? []);

  function healthOf(d: Drive): string {
    return d.smart.state === 'ok' ? d.health.state : 'unknown';
  }

  function sortValue(d: Drive, key: Column): string | number {
    switch (key) {
      case 'id':
        return d.id;
      case 'model':
        return d.model.toLowerCase();
      case 'serial':
        return d.serial.toLowerCase();
      case 'size':
        return d.size;
      case 'type':
        return d.type;
      case 'temperature':
        return d.temperature ?? -1000;
      case 'health':
        return driveHealthRank(d.smart.state === 'ok' ? d.health.state : 'unknown');
      case 'hours':
        return d.power_on_hours ?? -1;
      case 'pool':
        return d.pools[0]?.pool ?? '';
    }
  }

  const rows = $derived.by(() => {
    const q = search.trim().toLowerCase();
    const list = drives.filter(
      (d) =>
        (healthFilter === 'all' || healthOf(d) === healthFilter) &&
        (typeFilter === 'all' || d.type === typeFilter) &&
        (q === '' || [d.id, d.model, d.serial, ...d.pools.map((p) => p.pool)].some((s) => s.toLowerCase().includes(q))),
    );
    return list.sort((a, b) => {
      const va = sortValue(a, sortKey);
      const vb = sortValue(b, sortKey);
      const cmp = va < vb ? -1 : va > vb ? 1 : a.id.localeCompare(b.id);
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

<h1>{t('nav.drives')}</h1>

<div role="status">
  {#if wiped}<p class="wiped"><StatusIcon level="good" /> {t('wipe.success', { device: wiped })}</p>{/if}
</div>
<WipeDialog bind:this={wipeDialog} onWiped={(device) => (wiped = device)} />

{#if status === null}
  <p class="muted" aria-busy="true">{t('app.loading')}</p>
{:else if !status.available || status.error}
  <!-- Without smartctl (or without the drive list) only the notice shows. -->
  <DrivesNotice {status} />
{:else if drives.length === 0}
  <p class="muted">{t('drives.none')}</p>
{:else}
  <div class="filters">
    <label>
      <span>{t('list.search')}</span>
      <input type="search" bind:value={search} placeholder={t('drives.searchPlaceholder')} />
    </label>
    <label>
      <span>{t('drive.health')}</span>
      <select bind:value={healthFilter}>
        <option value="all">{t('list.all')}</option>
        {#each healthStates as h (h)}
          <option value={h}>{t(`drive.health.${h}`)}</option>
        {/each}
      </select>
    </label>
    <label>
      <span>{t('drive.type')}</span>
      <select bind:value={typeFilter}>
        <option value="all">{t('list.all')}</option>
        {#each driveTypes as ty (ty)}
          <option value={ty}>{t(`drive.type.${ty}`)}</option>
        {/each}
      </select>
    </label>
  </div>

  <div class="table-wrap">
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
          <th class="wipe"><span class="visually-hidden">{t('wipe.column')}</span></th>
        </tr>
      </thead>
      <tbody>
        {#each rows as d (d.id)}
          <!-- The device name is a link for keyboard and screen reader users;
               the row click is a mouse shortcut. -->
          <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
          <tr onclick={() => navigate(links.drive(d.id))}>
            <td class="nowrap">
              <a href={links.drive(d.id)}>{d.id}</a>
              {#if d.usb}<span class="usb-badge" title={t('drive.usbTip')}>USB</span>{/if}
            </td>
            <td>{d.model || '–'}</td>
            <td class="mono">{d.serial || '–'}</td>
            <td class="numeric">{formatBytes(d.size)}</td>
            <td>{t(`drive.type.${d.type}`)}</td>
            <td class="numeric">{d.temperature === null ? '–' : formatTemperature(d.temperature)}</td>
            <td><DriveHealth drive={d} /></td>
            <td class="numeric">{d.power_on_hours === null ? '–' : formatHours(d.power_on_hours)}</td>
            <td>
              {#each d.pools as p, i (i)}
                <div>{p.pool} <span class="muted">({t(`vdev.class.${p.class as 'data'}`)})</span></div>
              {:else}
                {#if d.wipe.empty}
                  <span class="muted" title={t('drive.emptyTip')}>{t('drive.empty')}</span>
                {:else}
                  <span class="muted">–</span>
                {/if}
              {/each}
            </td>
            <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
            <td class="wipe" onclick={(e) => e.stopPropagation()}>
              <button
                type="button"
                disabled={!d.wipe.allowed}
                onclick={() => {
                  wiped = '';
                  void wipeDialog?.show(d.wipe.id, d.id, d.wipe.empty);
                }}
                aria-label={t('wipe.openFor', { device: d.id })}
                aria-describedby={d.wipe.allowed ? undefined : `wipe-reason-${d.id}`}
              >
                {t('wipe.open')}
              </button>
              {#if !d.wipe.allowed}
                <span class="muted reason" id="wipe-reason-{d.id}">{wipeReason(d.wipe.reason ?? '', d.wipe.detail)}</span>
              {/if}
            </td>
          </tr>
        {:else}
          <tr><td colspan={columns.length + 1} class="muted">{t('list.noMatch')}</td></tr>
        {/each}
      </tbody>
    </table>
  </div>
{/if}

<style>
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

  /* Stays visible while the table scrolls sideways. */
  .wipe {
    position: sticky;
    right: 0;
    background: var(--surface);
    cursor: default;
  }

  .wipe button {
    padding: 0.25rem 0.7rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
    white-space: nowrap;
  }

  .wipe button:disabled {
    color: var(--muted);
    cursor: not-allowed;
  }

  .reason {
    display: block;
    max-width: 9rem;
    margin-top: 0.2rem;
    font-size: 0.8rem;
  }

  .wiped {
    margin: 0 0 1rem;
  }

  .nowrap {
    white-space: nowrap;
  }

  .mono {
    font-family: ui-monospace, monospace;
    font-size: 0.85em;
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
    text-align: inherit;
    white-space: normal;
  }

  .arrow {
    display: inline-block;
    width: 0.8em;
    font-size: 0.7em;
  }
</style>
