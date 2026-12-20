<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import AlertText from '../components/AlertText.svelte';
  import StatusIcon from '../components/StatusIcon.svelte';
  import { formatDateTime } from '../lib/format';
  import { t, type MessageKey } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { fetchEvents, type LogEvent } from '../lib/notifications';
  import type { Level } from '../lib/pools';
  import { links } from '../lib/router.svelte';

  let events = $state<LogEvent[] | null>(null);
  let failed = $state(false);

  const alerts = $derived(live.alerts?.alerts ?? null);
  const lastEvent = $derived(live.alerts?.last_event);

  // Load the log again whenever the live stream reports a new entry.
  $effect(() => {
    void lastEvent;
    const abort = new AbortController();
    fetchEvents(abort.signal)
      .then((list) => {
        events = list;
        failed = false;
      })
      .catch(() => {
        if (!abort.signal.aborted) failed = true;
      });
    return () => abort.abort();
  });

  function level(e: LogEvent): Level {
    switch (e.type) {
      case 'raised':
      case 'worsened':
        return e.alert?.severity ?? 'warning';
      case 'cleared':
      case 'mail_sent':
        return e.rejected ? 'warning' : 'good';
      case 'mail_failed':
        return 'critical';
      case 'mail_suppressed':
        return 'warning';
      default:
        return 'unknown';
    }
  }
</script>

<h1>{t('nav.events')}</h1>

<section aria-labelledby="alerts-heading">
  <h2 id="alerts-heading">{t('alerts.active')}</h2>
  {#if alerts === null}
    <p class="muted" aria-busy="true">{t('app.loading')}</p>
  {:else if alerts.length === 0}
    <p class="none"><StatusIcon level="good" /> {t('alerts.none')}</p>
  {:else}
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>{t('alerts.severity')}</th>
            <th>{t('alerts.what')}</th>
            <th>{t('alerts.since')}</th>
          </tr>
        </thead>
        <tbody>
          {#each alerts as a (a.type + a.object)}
            <tr>
              <td class="nowrap"><StatusIcon level={a.severity} /> {t(`drive.health.${a.severity}`)}</td>
              <td><AlertText alert={a} /></td>
              <td class="nowrap">{formatDateTime(a.since)}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</section>

<section aria-labelledby="log-heading">
  <h2 id="log-heading">{t('events.log')}</h2>
  <p class="muted">
    {t('events.hint')} <a href={links.notificationSettings}>{t('events.settingsLink')}</a>
  </p>
  {#if failed}
    <p role="alert"><StatusIcon level="critical" /> {t('events.loadFailed')}</p>
  {/if}
  {#if events === null}
    {#if !failed}<p class="muted" aria-busy="true">{t('app.loading')}</p>{/if}
  {:else if events.length === 0}
    <p class="muted">{t('events.none')}</p>
  {:else}
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>{t('events.time')}</th>
            <th>{t('events.event')}</th>
            <th>{t('events.details')}</th>
          </tr>
        </thead>
        <tbody>
          {#each events as e (e.id)}
            <tr>
              <td class="nowrap">{formatDateTime(e.time)}</td>
              <td class="nowrap"><StatusIcon level={level(e)} /> {t(`event.${e.type}`)}</td>
              <td>
                {#if e.alert}
                  <AlertText alert={e.alert} event={e.type} />
                {:else if e.type === 'mail_failed'}
                  {t(`mail.error.${e.error}` as MessageKey)}
                  {#if e.message}<div class="muted mono">{e.message}</div>{/if}
                {:else if e.type === 'mail_suppressed'}
                  {t('event.suppressedHint')}
                {:else if e.count}
                  {t('event.mailCount', { count: e.count })}
                {:else}
                  {t('event.mailSummary')}
                {/if}
                {#if e.rejected}<div class="muted">{t('event.rejected', { count: e.rejected })}</div>{/if}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</section>

<style>
  h2 {
    margin: 0 0 0.75rem;
    font-size: 1.1rem;
  }

  section + section {
    margin-top: 2rem;
  }

  .none {
    margin: 0;
  }

  .muted {
    color: var(--muted);
    font-size: 0.875rem;
  }

  .mono {
    font-family: ui-monospace, monospace;
    overflow-wrap: anywhere;
  }

  .nowrap {
    white-space: nowrap;
  }

  td {
    vertical-align: top;
  }
</style>
