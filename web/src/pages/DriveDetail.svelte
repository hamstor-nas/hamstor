<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { onMount } from 'svelte';
  import DriveHealth from '../components/DriveHealth.svelte';
  import StatusIcon from '../components/StatusIcon.svelte';
  import { ApiError, apiFetch } from '../lib/api';
  import { formatBytes, formatDateTime, formatHours, formatNumber, formatTemperature } from '../lib/format';
  import { t, type MessageKey } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { notMonitored, type Drive, type Reason } from '../lib/drives';
  import { links } from '../lib/router.svelte';

  let { id }: { id: string } = $props();

  // The details (attributes, logs) come from GET /api/drives/{id}; they
  // are cached on the server, so loading them again when the live list
  // changes does not run smartctl more often than the cache allows.
  let drive = $state<Drive | null>(null);
  let error = $state<string | null>(null);

  async function load(): Promise<void> {
    try {
      drive = await apiFetch<Drive>(`/api/drives/${encodeURIComponent(id)}`);
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.code : 'network';
    }
  }

  onMount(() => {
    void load();
  });

  // Reload when the live list reports a change for this drive.
  const liveDrive = $derived(live.drives?.drives.find((d) => d.id === id));
  let lastLive = '';
  $effect(() => {
    const key = JSON.stringify(liveDrive ?? null);
    if (lastLive !== '' && key !== lastLive) void load();
    lastLive = key;
  });

  function reasonText(r: Reason): string {
    return t(`drive.reason.${r.code}` as MessageKey, {
      value: r.value === undefined ? '' : formatNumber(r.value),
      limit: r.limit === undefined ? '' : formatNumber(r.limit),
      attribute: r.attribute ?? '',
    });
  }

  const nvmeRows: { key: keyof NonNullable<NonNullable<Drive['detail']>['nvme']>; label: MessageKey }[] = [
    { key: 'critical_warning', label: 'nvme.critical_warning' },
    { key: 'available_spare', label: 'nvme.available_spare' },
    { key: 'available_spare_threshold', label: 'nvme.available_spare_threshold' },
    { key: 'percentage_used', label: 'nvme.percentage_used' },
    { key: 'media_errors', label: 'nvme.media_errors' },
    { key: 'num_err_log_entries', label: 'nvme.num_err_log_entries' },
    { key: 'unsafe_shutdowns', label: 'nvme.unsafe_shutdowns' },
    { key: 'power_cycles', label: 'nvme.power_cycles' },
    { key: 'warning_temp', label: 'nvme.warning_temp' },
    { key: 'critical_temp', label: 'nvme.critical_temp' },
  ];
</script>

<p class="back"><a href={links.drives}>← {t('nav.drives')}</a></p>

{#if error === 'drive_not_found'}
  <h1>{id}</h1>
  <p>{t('drive.notFound')}</p>
{:else if error === 'smart_unavailable'}
  <h1>{id}</h1>
  <p>{t('drives.reason.smartctl_not_found')}</p>
{:else if error}
  <h1>{id}</h1>
  <p class="critical-text">{t('drive.loadFailed')}</p>
{:else if drive === null}
  <p class="muted" aria-busy="true">{t('app.loading')}</p>
{:else}
  {@const d = drive}
  {@const det = d.detail}
  <h1>
    {d.id}
    {#if d.usb}<span class="usb-badge">USB</span>{/if}
  </h1>

  {#if d.usb}
    <div class="note" role="note">
      <StatusIcon level="warning" />
      <span>{t('drive.usbNote')}</span>
    </div>
  {/if}

  {#if notMonitored(d)}
    <div class="note" role="note">
      <StatusIcon level="warning" />
      <span>{t(`drive.smartTip.${d.smart.state}`)}</span>
    </div>
  {/if}

  <div class="grid">
    <section class="card">
      <h2>{t('drive.identity')}</h2>
      <dl>
        <dt>{t('drive.path')}</dt>
        <dd class="mono">{d.path}</dd>
        <dt>{t('drive.model')}</dt>
        <dd>{d.model || '–'}</dd>
        {#if det?.model_family}
          <dt>{t('drive.family')}</dt>
          <dd>{det.model_family}</dd>
        {/if}
        <dt>{t('drive.serial')}</dt>
        <dd class="mono">{d.serial || '–'}</dd>
        {#if det?.firmware}
          <dt>{t('drive.firmware')}</dt>
          <dd>{det.firmware}</dd>
        {/if}
        <dt>{t('drive.size')}</dt>
        <dd>{formatBytes(d.size)}</dd>
        <dt>{t('drive.type')}</dt>
        <dd>{t(`drive.type.${d.type}`)}</dd>
        <dt>{t('drive.transport')}</dt>
        <dd>{[d.transport, det?.protocol].filter(Boolean).join(' · ') || '–'}</dd>
      </dl>
    </section>

    <section class="card">
      <h2 title={t('term.smart')}>{t('drive.health')}</h2>
      <dl>
        <dt>{t('drive.state')}</dt>
        <dd><DriveHealth drive={d} /></dd>
        {#if d.smart.passed !== null}
          <dt>{t('drive.assessment')}</dt>
          <dd>{d.smart.passed ? t('drive.passed') : t('drive.failed')}</dd>
        {/if}
        <dt>{t('drive.temperature')}</dt>
        <dd>{d.temperature === null ? t('value.notAvailable') : formatTemperature(d.temperature)}</dd>
        <dt>{t('drive.powerOn')}</dt>
        <dd>{d.power_on_hours === null ? t('value.notAvailable') : formatHours(d.power_on_hours)}</dd>
        {#if det && det.error_log_count !== null}
          <dt title={d.type === 'nvme' ? t('term.nvmeErrorLog') : undefined}>{t('drive.errorLog')}</dt>
          <dd>{formatNumber(det.error_log_count)}</dd>
        {/if}
        <dt title={t('term.exitStatus')}>{t('drive.exitStatus')}</dt>
        <dd>{d.smart.exit_status}</dd>
      </dl>
      {#if d.health.reasons.length > 0}
        <ul class="reasons">
          {#each d.health.reasons as r, i (i)}
            <li>
              <StatusIcon level={r.severity} size="0.95rem" />
              <span>{reasonText(r)}</span>
            </li>
          {/each}
        </ul>
      {/if}
    </section>
  </div>

  <section class="card">
    <h2>{t('drive.pool')}</h2>
    {#if d.pools.length === 0}
      <p class="muted">{t('drive.noPool')}</p>
      {#if d.wipe.empty}
        <p><strong>{t('drive.empty')}</strong> <span class="muted">{t('drive.emptyTip')}</span></p>
      {/if}
    {:else}
      <ul class="plain">
        {#each d.pools as p, i (i)}
          <li>
            <a href={links.pool(p.pool)}>{p.pool}</a> · {t(`vdev.class.${p.class as 'data'}`)} · {p.vdev}
            <span class="muted">({p.device}, {p.state})</span>
          </li>
        {/each}
      </ul>
    {/if}
  </section>

  {#if det && det.attributes.length > 0}
    <section class="card">
      <h2>{t('drive.attributes')}</h2>
      <div class="table-wrap">
        <table>
          <thead>
            <tr>
              <th class="numeric">ID</th>
              <th>{t('drive.attr.name')}</th>
              <th class="numeric">{t('drive.attr.value')}</th>
              <th class="numeric">{t('drive.attr.worst')}</th>
              <th class="numeric">{t('drive.attr.thresh')}</th>
              <th>{t('drive.attr.raw')}</th>
              <th>{t('drive.attr.failed')}</th>
            </tr>
          </thead>
          <tbody>
            {#each det.attributes as a (a.id)}
              <tr class:failing={a.when_failed !== ''}>
                <td class="numeric">{a.id}</td>
                <td>{a.name}{#if a.prefailure}&nbsp;<span class="muted" title={t('drive.attr.prefailTip')}>(P)</span>{/if}</td>
                <td class="numeric">{a.value ?? '–'}</td>
                <td class="numeric">{a.worst ?? '–'}</td>
                <td class="numeric">{a.thresh ?? '–'}</td>
                <td class="mono">{a.raw}</td>
                <td>{a.when_failed || '–'}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>
  {/if}

  {#if det?.nvme}
    <section class="card">
      <h2>{t('drive.nvmeLog')}</h2>
      <dl>
        {#each nvmeRows as row (row.key)}
          {#if det.nvme[row.key] !== null && det.nvme[row.key] !== undefined}
            <dt>{t(row.label)}</dt>
            <dd>{formatNumber(det.nvme[row.key] as number)}</dd>
          {/if}
        {/each}
      </dl>
    </section>
  {/if}

  {#if det}
    <section class="card">
      <h2>{t('drive.selfTests')}</h2>
      {#if det.self_tests.length === 0}
        <p class="muted">{t('drive.noSelfTests')}</p>
      {:else}
        <div class="table-wrap">
          <table>
            <thead>
              <tr>
                <th>{t('drive.selfTest.type')}</th>
                <th>{t('drive.selfTest.status')}</th>
                <th class="numeric">{t('drive.selfTest.hours')}</th>
              </tr>
            </thead>
            <tbody>
              {#each det.self_tests as s, i (i)}
                <tr>
                  <td>{s.type}</td>
                  <td>
                    {#if s.passed !== null}<StatusIcon level={s.passed ? 'good' : 'critical'} size="0.95rem" />{/if}
                    {s.status}
                  </td>
                  <td class="numeric">{s.hours === null ? '–' : formatNumber(s.hours)}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>

    {#if det.messages.length > 0}
      <section class="card">
        <h2>{t('drive.messages')}</h2>
        <ul class="plain mono" lang="en">
          {#each det.messages as m, i (i)}
            <li>{m}</li>
          {/each}
        </ul>
      </section>
    {/if}
  {/if}

  {#if d.smart.checked_at}
    <p class="muted small">{t('drive.checkedAt', { time: formatDateTime(d.smart.checked_at) })}</p>
  {/if}
{/if}

<style>
  .back {
    margin: 0 0 0.5rem;
  }

  h1 {
    display: flex;
    align-items: center;
    gap: 0.75rem;
  }

  h2 {
    margin: 0 0 0.75rem;
    font-size: 1.1rem;
  }

  .grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(20rem, 1fr));
    gap: 1rem;
    margin-bottom: 1rem;
  }

  .card {
    padding: 1.25rem;
    margin-bottom: 1rem;
  }

  .grid .card {
    margin-bottom: 0;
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

  dd {
    margin: 0;
    overflow-wrap: anywhere;
  }

  .mono {
    font-family: ui-monospace, monospace;
    font-size: 0.9em;
  }

  .muted {
    color: var(--muted);
  }

  .small {
    font-size: 0.85rem;
  }

  .critical-text {
    color: var(--status-critical-text);
  }

  .reasons,
  .plain {
    margin: 0.75rem 0 0;
    padding: 0;
    list-style: none;
  }

  .plain {
    margin: 0;
  }

  .reasons li {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    margin-bottom: 0.25rem;
  }

  .note {
    display: flex;
    gap: 0.6rem;
    align-items: flex-start;
    margin-bottom: 1rem;
    padding: 0.75rem 1rem;
    border: 1px solid var(--border);
    border-left: 4px solid var(--status-warning);
    border-radius: 8px;
    background: var(--surface);
  }

  tr.failing td {
    color: var(--status-critical-text);
    font-weight: 600;
  }
</style>
