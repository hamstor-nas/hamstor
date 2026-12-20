<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import AlertText from '../components/AlertText.svelte';
  import CapacityBar from '../components/CapacityBar.svelte';
  import DriveHealth from '../components/DriveHealth.svelte';
  import DrivesNotice from '../components/DrivesNotice.svelte';
  import HealthBadge from '../components/HealthBadge.svelte';
  import ReadOnlyBadge from '../components/ReadOnlyBadge.svelte';
  import ScanSummary from '../components/ScanSummary.svelte';
  import StaleLabel from '../components/StaleLabel.svelte';
  import StatusIcon from '../components/StatusIcon.svelte';
  import SystemInfo from '../components/SystemInfo.svelte';
  import { overallStatus, type Gap, poolErrorCounts, sortAlerts, sortDrives, sortPools } from '../lib/dashboard';
  import { driveStatusLevel } from '../lib/drives';
  import { formatBytes, formatDateTime, formatTemperature } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { fetchActiveAlerts, type Alert } from '../lib/notifications';
  import { usageKnown } from '../lib/pools';
  import { links } from '../lib/router.svelte';

  // Read-only start page: nothing here changes the system.

  const alertsRetryMs = 10_000;

  let loaded = $state<Alert[] | null>(null);
  let alertsFailed = $state(false);
  let attempt = $state(0);

  // Load the active alerts when the page opens, when the live stream reports
  // a change or is back, and again after a failure.
  $effect(() => {
    void live.alerts;
    void live.connection;
    void attempt;
    const abort = new AbortController();
    let retry: ReturnType<typeof setTimeout> | undefined;
    fetchActiveAlerts(abort.signal)
      .then((s) => {
        loaded = s.alerts;
        alertsFailed = false;
      })
      .catch(() => {
        if (abort.signal.aborted) return;
        alertsFailed = true;
        retry = setTimeout(() => attempt++, alertsRetryMs);
      });
    return () => {
      abort.abort();
      clearTimeout(retry);
    };
  });

  // While they cannot be loaded, the alerts known from the live stream (or
  // from before) stay visible: a known problem is never hidden.
  const alerts = $derived(alertsFailed ? (live.alerts?.alerts ?? loaded) : loaded);

  const overall = $derived(
    overallStatus({
      alerts,
      alertsFailed,
      pools: live.pools,
      drives: live.drives,
      connectionLost: live.connection === 'lost',
    }),
  );
  const activeAlerts = $derived(sortAlerts(alerts ?? []));
  const pools = $derived(sortPools(live.pools?.pools ?? []));
  const drives = $derived(sortDrives(live.drives?.drives ?? [], alerts ?? []));

  // Where the notice about a missing source is on this page.
  const noticeOf: Record<Exclude<Gap, 'noSmartData'>, string> = $derived({
    connection: 'notice-live',
    alerts: 'notice-alerts',
    zfs: 'notice-zfs',
    poolState: live.pools?.error ? 'notice-zfs' : 'pools-heading',
    smart: 'notice-drives',
    driveList: 'notice-drives',
  });

  // The hash of the URL is the page, so the jump is done here.
  function showNotice(e: MouseEvent, gap: keyof typeof noticeOf): void {
    e.preventDefault();
    const el = document.getElementById(noticeOf[gap]);
    el?.scrollIntoView({ block: 'center' });
    el?.focus({ preventScroll: true });
  }

  // A sleeping drive shows no values, so its active alert is named.
  const hasAlert = (id: string) => activeAlerts.some((a) => a.type.startsWith('drive_') && a.object === id);
</script>

<h1>{t('nav.dashboard')}</h1>

<div class="overall {overall.level}" role="status" aria-busy={overall.level === 'loading'}>
  {#if overall.level === 'loading'}
    <span>{t('app.loading')}</span>
  {:else}
    <StatusIcon level={overall.level === 'incomplete' ? 'unknown' : overall.level} size="1.6rem" />
    <strong>{t(`dashboard.overall.${overall.level}`)}</strong>
    {#if overall.cause}<span class="muted">{t(`dashboard.cause.${overall.cause}`)}</span>{/if}
    {#each overall.gaps as gap (gap)}
      <span class="muted">
        {t(`dashboard.gap.${gap}`)}
        {#if gap === 'noSmartData'}
          <a href={links.drives} aria-label={t('dashboard.gapLink.noSmartData')}>{t('dashboard.gapDetails')}</a>
        {:else}
          <a href={links.dashboard} onclick={(e) => showNotice(e, gap)} aria-label={t(`dashboard.gapLink.${gap}`)}>
            {t('dashboard.gapDetails')}
          </a>
        {/if}
      </span>
    {/each}
  {/if}
</div>

<div class="sections">
  <section class="card" aria-labelledby="alerts-heading">
    <div class="head">
      <h2 id="alerts-heading">{t('alerts.active')}</h2>
      <a href={links.events}>{t('dashboard.toEvents')}</a>
    </div>
    {#if alertsFailed}
      <p id="notice-alerts" tabindex="-1" role="alert"><StatusIcon level="critical" /> {t('dashboard.alertsFailed')}</p>
    {/if}
    {#if activeAlerts.length > 0}
      <ul>
        {#each activeAlerts as a (a.type + a.object)}
          <li class="row alert-row">
            <span class="badge"><StatusIcon level={a.severity} /> {t(`drive.health.${a.severity}`)}</span>
            <div class="grow"><AlertText alert={a} /></div>
            <span class="muted">{t('dashboard.since', { time: formatDateTime(a.since) })}</span>
          </li>
        {/each}
      </ul>
    {:else if !alertsFailed}
      {#if alerts === null}
        <p class="muted" aria-busy="true">{t('app.loading')}</p>
      {:else}
        <p><StatusIcon level="good" /> {t('alerts.none')}</p>
      {/if}
    {/if}
  </section>

  <section class="card" aria-labelledby="pools-heading">
    <div class="head"><h2 id="pools-heading" tabindex="-1">{t('nav.pools')}</h2></div>
    {#if live.pools === null}
      <p class="muted" aria-busy="true">{t('app.loading')}</p>
    {:else if !live.pools.available}
      <!-- The reason is in the notice above the page. -->
      <p><StatusIcon level="unknown" /> {t('zfs.unavailable')}</p>
    {:else if live.pools.error && pools.length === 0}
      <p><StatusIcon level="critical" /> {t('dashboard.poolsFailed')}</p>
    {:else if pools.length === 0}
      <p class="muted">{t('pools.none')}</p>
    {:else}
      <StaleLabel />
      <ul class:stale={!!live.pools.stale_since}>
        {#each pools as pool (pool.name)}
          {@const errors = poolErrorCounts(pool)}
          <li>
            <a class="row pool-row" href={links.pool(pool.name)}>
              <span class="name">
                {pool.name}
                {#if pool.is_root_pool}<span class="root-badge" title={t('term.rootPool')}>{t('pool.rootPool')}</span>{/if}
                {#if pool.read_only}<ReadOnlyBadge />{/if}
              </span>
              <HealthBadge health={pool.health} />
              <span class="usage">
                {#if usageKnown(pool)}
                  <CapacityBar percent={pool.capacity} />
                {/if}
                <span class="muted">
                  {t('pool.usedOf', {
                    used: usageKnown(pool) ? formatBytes(pool.allocated) : '–',
                    size: formatBytes(pool.size),
                  })}
                </span>
              </span>
              <span class="muted scan"><ScanSummary scan={pool.scan} showResult /></span>
              {#if errors}
                <span class="errors">
                  <StatusIcon level="warning" />
                  {t('alert.reason.device_errors', {
                    read: errors.read,
                    write: errors.write,
                    checksum: errors.checksum,
                  })}
                </span>
              {/if}
            </a>
          </li>
        {/each}
      </ul>
    {/if}
  </section>

  <section class="card" aria-labelledby="drives-heading">
    <div class="head"><h2 id="drives-heading">{t('nav.drives')}</h2></div>
    {#if live.drives === null}
      <p class="muted" aria-busy="true">{t('app.loading')}</p>
    {:else if !live.drives.available || live.drives.error}
      <DrivesNotice status={live.drives} />
    {:else if drives.length === 0}
      <p class="muted">{t('drives.none')}</p>
    {:else}
      <ul>
        {#each drives as d (d.id)}
          {@const asleep = d.smart.state === 'standby'}
          <li>
            <a class="row drive-row" href={links.drive(d.id)}>
              <span class="name">
                {d.id}
                {#if d.usb}<span class="usb-badge" title={t('drive.usbTip')}>USB</span>{/if}
                {#if d.model}<span class="muted model">{d.model}</span>{/if}
              </span>
              <span class="status">
                <DriveHealth drive={d} />
                {#if hasAlert(d.id) && driveStatusLevel(d) === 'unknown'}
                  <span class="note"><StatusIcon level="warning" size="0.95rem" /> {t('dashboard.activeAlert')}</span>
                {/if}
              </span>
              <span class="temperature">
                <span class="visually-hidden">{t('drive.temperature')}:</span>
                {asleep || d.temperature === null ? '–' : formatTemperature(d.temperature)}
              </span>
              <span class="muted">{t(`drive.type.${d.type}`)} · {formatBytes(d.size)}</span>
              <span class="muted pools">
                {#if d.pools.length > 0}
                  {t('dashboard.inPool', { name: [...new Set(d.pools.map((p) => p.pool))].join(', ') })}
                {:else}
                  {t('dashboard.noPool')}
                {/if}
              </span>
            </a>
          </li>
        {/each}
      </ul>
    {/if}
  </section>

  <section class="card" aria-labelledby="system-heading">
    <div class="head"><h2 id="system-heading">{t('dashboard.system')}</h2></div>
    {#if live.system === null}
      <p class="muted" aria-busy="true">{t('app.loading')}</p>
    {:else}
      <SystemInfo system={live.system} />
    {/if}
  </section>
</div>

<style>
  .overall {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.4rem 0.75rem;
    margin-bottom: 1rem;
    padding: 0.9rem 1.25rem;
    border: 1px solid var(--border);
    border-left: 6px solid var(--status-unknown);
    border-radius: 12px;
    background: var(--surface);
  }

  .overall strong {
    font-size: 1.2rem;
  }

  .overall.good {
    border-left-color: var(--status-good);
  }

  .overall.warning {
    border-left-color: var(--status-warning);
  }

  .overall.critical {
    border-left-color: var(--status-critical);
  }

  .sections {
    display: grid;
    gap: 1rem;
  }

  .card {
    min-width: 0;
    padding: 1rem 1.25rem;
  }

  .head {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.25rem 1rem;
    margin-bottom: 0.5rem;
  }

  h2 {
    margin: 0;
    font-size: 1.1rem;
  }

  p {
    margin: 0.25rem 0;
  }

  ul {
    margin: 0;
    padding: 0;
    list-style: none;
  }

  li + li {
    border-top: 1px solid var(--border);
  }

  .row {
    display: grid;
    align-items: center;
    gap: 0.25rem 1rem;
    padding: 0.6rem 0.5rem;
    color: inherit;
    text-decoration: none;
  }

  a.row:hover {
    background: var(--hover);
  }

  .alert-row {
    grid-template-columns: 7rem 1fr auto;
  }

  .pool-row {
    grid-template-columns: minmax(8rem, 1.2fr) 8rem minmax(11rem, 1.3fr) minmax(11rem, 1.5fr);
  }

  .drive-row {
    grid-template-columns: minmax(10rem, 2fr) minmax(11rem, 1.2fr) 4rem minmax(8rem, 1fr) minmax(7rem, 1fr);
  }

  .name {
    font-weight: 700;
    overflow-wrap: anywhere;
  }

  .model {
    display: block;
    font-weight: 400;
  }

  .badge {
    font-weight: 600;
    white-space: nowrap;
  }

  .usage {
    display: grid;
    gap: 0.1rem;
  }

  .errors {
    grid-column: 1 / -1;
  }

  .status {
    display: grid;
    justify-items: start;
  }

  .note {
    font-size: 0.875rem;
  }

  .temperature {
    text-align: right;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }

  .muted {
    color: var(--muted);
    font-size: 0.875rem;
  }

  @media (max-width: 64rem) {
    .pool-row,
    .drive-row {
      grid-template-columns: 1fr auto;
    }

    .alert-row {
      grid-template-columns: 1fr;
    }

    .usage,
    .scan {
      grid-column: 1 / -1;
    }

    .temperature {
      grid-row: 2;
      grid-column: 2;
    }

    .drive-row > .muted:not(.pools) {
      grid-row: 2;
      grid-column: 1;
    }

    .pools {
      grid-column: 1 / -1;
    }
  }
</style>
