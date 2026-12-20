<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import CapacityBar from '../components/CapacityBar.svelte';
  import HealthBadge from '../components/HealthBadge.svelte';
  import PoolActions from '../components/PoolActions.svelte';
  import ReadOnlyBadge from '../components/ReadOnlyBadge.svelte';
  import StaleLabel from '../components/StaleLabel.svelte';
  import StatusIcon from '../components/StatusIcon.svelte';
  import VdevActions from '../components/VdevActions.svelte';
  import {
    formatBytes,
    formatDateTime,
    formatDuration,
    formatNumber,
    formatPercent,
    formatRate,
  } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { usageKnown, vdevErrors, type Vdev, type VdevGroup } from '../lib/pools';
  import { links } from '../lib/router.svelte';
  import { hasVdevMenu } from '../lib/vdevActions';

  let { name }: { name: string } = $props();

  let actions = $state<VdevActions | null>(null);

  const pool = $derived(live.pools?.pools.find((p) => p.name === name));
  const scan = $derived(pool?.scan);
</script>

<p class="back"><a href={links.pools}>← {t('nav.pools')}</a></p>

{#if live.pools === null}
  <p class="muted" aria-busy="true">{t('app.loading')}</p>
{:else if !pool}
  {#if live.pools.available && !live.pools.error}
    <h1>{name}</h1>
    <p>{t('pool.notFound')}</p>
  {/if}
{:else}
  <StaleLabel />
  <div class:stale={!!live.pools.stale_since}>
  <h1>
    {pool.name}
    {#if pool.is_root_pool}<span class="root-badge" title={t('term.rootPool')}>{t('pool.rootPool')}</span>{/if}
    {#if pool.read_only}<ReadOnlyBadge />{/if}
  </h1>

  {#if pool.status || pool.action}
    <!-- Free text from ZFS: shown as plain text (Svelte escapes it), in
         English as ZFS prints it, with its line breaks. -->
    <details class="card zfs-message" open>
      <summary>{t('pool.zfsMessage')}</summary>
      <dl lang="en">
        {#if pool.status}
          <dt>{t('pool.zfsStatus')}</dt>
          <dd>{pool.status}</dd>
        {/if}
        {#if pool.action}
          <dt>{t('pool.zfsAction')}</dt>
          <dd>{pool.action}</dd>
        {/if}
      </dl>
    </details>
  {/if}

  <div class="grid">
    <section class="card">
      <h2>{t('pool.properties')}</h2>
      <dl>
        <dt title={t('term.health')}>{t('pool.health')}</dt>
        <dd><HealthBadge health={pool.health} /></dd>
        <dt>{t('pool.size')}</dt>
        <dd>{formatBytes(pool.size)}</dd>
        {#if usageKnown(pool)}
          <dt>{t('pool.used')}</dt>
          <dd>{formatBytes(pool.allocated)}</dd>
          <dt>{t('pool.free')}</dt>
          <dd>{formatBytes(pool.free)}</dd>
          <dt title={t('term.capacity')}>{t('pool.capacity')}</dt>
          <dd><CapacityBar percent={pool.capacity} /></dd>
          <dt title={t('term.fragmentation')}>{t('pool.fragmentation')}</dt>
          <dd>{pool.fragmentation === null ? t('value.notAvailable') : formatPercent(pool.fragmentation)}</dd>
        {:else}
          <dt>{t('pool.used')}</dt>
          <dd>– <span class="muted usage-note">{t('pool.usageNotReported')}</span></dd>
          <dt>{t('pool.free')}</dt>
          <dd>–</dd>
          <dt title={t('term.capacity')}>{t('pool.capacity')}</dt>
          <dd>–</dd>
          <dt title={t('term.fragmentation')}>{t('pool.fragmentation')}</dt>
          <dd>–</dd>
        {/if}
        <dt title={t('term.dataErrors')}>{t('pool.errors')}</dt>
        <dd>
          {#if pool.data_errors === null}
            {t('value.notAvailable')}
          {:else if pool.data_errors === 0}
            <span class="inline"><StatusIcon level="good" /> {t('pool.noDataErrors')}</span>
          {:else}
            <span class="inline critical-text">
              <StatusIcon level="critical" />
              {t('pool.dataErrors', { count: pool.data_errors })}
            </span>
          {/if}
        </dd>
      </dl>
    </section>

    {#if scan}
      <section class="card">
        <h2 title={scan.function === 'resilver' ? t('term.resilver') : t('term.scrub')}>
          {scan.function === 'none' ? t('scan.title') : t(`scan.fn.${scan.function}`)}
        </h2>
        {#if scan.function === 'none'}
          <p class="muted">{t('scan.never')}</p>
        {:else}
          {#if scan.state === 'scanning' || scan.state === 'unknown'}
            {#if scan.state === 'scanning'}<p>{scan.paused ? t('scan.paused') : t('scan.running')}</p>{/if}
            {#if scan.percent !== null}
              <div
                class="progress"
                role="progressbar"
                aria-valuemin="0"
                aria-valuemax="100"
                aria-valuenow={scan.percent}
                aria-label={t('scan.progress')}
              >
                <div class="progress-fill" style:width="{scan.percent}%"></div>
              </div>
            {/if}
          {/if}
          <dl>
            <dt>{t('scan.state')}</dt>
            <dd>
              {t(`scan.state.${scan.state}`)}{#if scan.state_raw}&nbsp;({scan.state_raw}){/if}
            </dd>
            {#if scan.function_raw}
              <dt>{t('scan.function')}</dt>
              <dd>{scan.function_raw}</dd>
            {/if}
            {#if scan.start_time}
              <dt>{t('scan.started')}</dt>
              <dd>{formatDateTime(scan.start_time)}</dd>
            {/if}
            {#if scan.end_time}
              <dt>{t('scan.ended')}</dt>
              <dd>{formatDateTime(scan.end_time)}</dd>
            {/if}
            {#if scan.state === 'scanning' || scan.state === 'unknown'}
              {#if scan.percent !== null}
                <dt>{t('scan.progress')}</dt>
                <dd>
                  {formatPercent(scan.percent, 2)} · {t('scan.issuedOf', {
                    issued: formatBytes(scan.issued),
                    total: formatBytes(scan.total),
                  })}
                </dd>
              {/if}
              <dt title={t('term.scanned')}>{t('scan.scanned')}</dt>
              <dd>{t('scan.examinedOf', { examined: formatBytes(scan.examined), total: formatBytes(scan.total) })}</dd>
              <dt>{t('scan.rate')}</dt>
              <dd>{scan.rate === null ? t('value.notAvailable') : formatRate(scan.rate)}</dd>
              <dt>{t('scan.eta')}</dt>
              <dd>{scan.eta_seconds === null ? t('value.notAvailable') : formatDuration(scan.eta_seconds)}</dd>
            {:else}
              <dt>{t('scan.examined')}</dt>
              <dd>{formatBytes(scan.examined)}</dd>
            {/if}
            <dt>{t('scan.repaired')}</dt>
            <dd>{formatBytes(scan.repaired)}</dd>
            <dt>{t('scan.errors')}</dt>
            <dd class:critical-text={scan.errors > 0}>{formatNumber(scan.errors)}</dd>
          </dl>
        {/if}
      </section>
    {/if}
  </div>

  <PoolActions {pool} stale={!!live.pools.stale_since} />

  <section class="card vdevs">
    <h2 title={t('term.vdev')}>{t('vdev.title')}</h2>
    <VdevActions bind:this={actions} {pool} stale={!!live.pools.stale_since} />
    {#each pool.vdev_groups ?? [] as group (group.class)}
      <h3>{t(`vdev.class.${group.class}`)}</h3>
      <div class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>{t('vdev.name')}</th>
              <th class="state">{t('vdev.state')}</th>
              <th class="numeric" title={t('term.readErrors')}>{t('vdev.read')}</th>
              <th class="numeric" title={t('term.writeErrors')}>{t('vdev.write')}</th>
              <th class="numeric" title={t('term.checksumErrors')}>{t('vdev.checksum')}</th>
              <th class="menu"><span class="visually-hidden">{t('vdevAction.menu')}</span></th>
            </tr>
          </thead>
          <tbody>
            {#each group.vdevs as vdev, i (i)}
              {@render vdevRow(vdev, 0, group.class)}
            {/each}
          </tbody>
        </table>
      </div>
    {:else}
      <p class="muted">{t('value.notAvailable')}</p>
    {/each}
  </section>
  </div>
{/if}

{#snippet vdevRow(v: Vdev, depth: number, cls: VdevGroup['class'])}
  <tr class:has-errors={vdevErrors(v) > 0}>
    <td style:padding-left="{0.75 + depth * 1.25}rem">
      <div class="vdev-name">
        <span title={v.path ? `${v.name} (${v.path})` : v.name}>{v.name}</span>
        {#if v.type !== 'disk' && v.type !== 'file'}<span class="muted type">{v.type}</span>{/if}
      </div>
      {#if v.scan_processed !== undefined}
        <div class="muted vdev-meta" title={t('term.scanProcessed')}>
          {t('vdev.scanProcessed', { bytes: formatBytes(v.scan_processed) })}
        </div>
      {/if}
    </td>
    <td><HealthBadge health={v.state} /></td>
    {#each [v.read_errors, v.write_errors, v.checksum_errors] as n, i (i)}
      <td class="numeric">
        {#if n === null}<span class="muted" title={t('value.notAvailable')}>–</span>{:else}{formatNumber(n)}{/if}
      </td>
    {/each}
    <td class="menu">
      {#if hasVdevMenu(v, cls)}
        <button
          type="button"
          class="menu-button"
          aria-haspopup="true"
          aria-label={t('vdevAction.menuFor', { device: v.name })}
          title={t('vdevAction.menu')}
          onclick={(e) => actions?.openMenu(v, e.currentTarget)}>⋮</button
        >
      {/if}
    </td>
  </tr>
  {#each v.children ?? [] as child, i (i)}
    {@render vdevRow(child, depth + 1, cls)}
  {/each}
{/snippet}

<style>
  .usage-note {
    font-size: 0.85rem;
  }

  .back {
    margin: 0 0 0.5rem;
  }

  .zfs-message {
    margin-bottom: 1rem;
    padding: 1rem 1.25rem;
    border-left: 4px solid var(--status-warning);
  }

  .zfs-message summary {
    cursor: pointer;
    font-weight: 600;
  }

  .zfs-message dl {
    margin-top: 0.75rem;
  }

  .zfs-message dd {
    white-space: pre-line;
  }

  h1 {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.75rem;
    overflow-wrap: anywhere;
  }

  h2 {
    margin: 0 0 0.75rem;
    font-size: 1.1rem;
  }

  h3 {
    margin: 1rem 0 0.5rem;
    font-size: 1rem;
  }

  .grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(20rem, 1fr));
    gap: 1rem;
    margin-bottom: 1rem;
  }

  .card {
    padding: 1.25rem;
  }

  dl {
    display: grid;
    grid-template-columns: max-content 1fr;
    gap: 0.5rem 1.25rem;
    margin: 0;
  }

  dt {
    font-weight: 600;
  }

  dt[title],
  h2[title],
  th[title] {
    cursor: help;
  }

  dd {
    margin: 0;
  }

  .inline {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }

  .critical-text {
    color: var(--status-critical-text);
    font-weight: 600;
  }

  .muted {
    color: var(--muted);
  }

  .type {
    margin-left: 0.4rem;
    font-size: 0.85em;
  }

  /* Same column widths in every vdev table; the tables scroll
     horizontally on small screens instead of breaking names. */
  .vdevs table {
    table-layout: fixed;
    min-width: 40rem;
  }

  .vdevs th.state {
    width: 9.5rem;
  }

  .vdevs th.numeric {
    width: 6.5rem;
  }

  .vdevs th.menu {
    width: 3.5rem;
  }

  td.menu {
    padding-block: 0.2rem;
    text-align: right;
  }

  .menu-button {
    padding: 0.15rem 0.6rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
    font-weight: 700;
  }

  /* Long device names are cut with an ellipsis (full name and path in
     the tooltip); the processed bytes get their own line so they stay
     visible. */
  .vdev-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .vdev-meta {
    font-size: 0.85em;
  }

  .has-errors td.numeric {
    color: var(--status-critical-text);
    font-weight: 600;
  }

  .progress {
    height: 0.75rem;
    margin-bottom: 1rem;
    border-radius: 999px;
    background: var(--track);
    overflow: hidden;
  }

  .progress-fill {
    height: 100%;
    background: var(--accent);
  }
</style>
