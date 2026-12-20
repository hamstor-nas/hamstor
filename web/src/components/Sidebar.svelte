<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { t, type MessageKey } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { links, router, type Route } from '../lib/router.svelte';

  // One entry per module; new modules add a line here.
  const entries: { href: string; label: MessageKey; active: (r: Route) => boolean }[] = [
    { href: links.dashboard, label: 'nav.dashboard', active: (r) => r.page === 'dashboard' },
    { href: links.pools, label: 'nav.pools', active: (r) => r.page === 'pools' || r.page === 'pool' },
    { href: links.datasets, label: 'nav.datasets', active: (r) => r.page === 'datasets' || r.page === 'dataset' },
    { href: links.snapshots, label: 'nav.snapshots', active: (r) => r.page === 'snapshots' },
    { href: links.drives, label: 'nav.drives', active: (r) => r.page === 'drives' || r.page === 'drive' },
    { href: links.shares, label: 'nav.shares', active: (r) => r.page === 'shares' },
    { href: links.users, label: 'nav.users', active: (r) => r.page === 'users' },
    { href: links.events, label: 'nav.events', active: (r) => r.page === 'events' },
    { href: links.notificationSettings, label: 'nav.settings', active: (r) => r.page === 'settings' },
  ];
  const alerts = $derived(live.alerts?.alerts ?? []);
  const critical = $derived(alerts.some((a) => a.severity === 'critical'));
</script>

<nav class="sidebar" aria-label={t('nav.label')}>
  <ul>
    {#each entries as entry (entry.href)}
      <li>
        <a href={entry.href} aria-current={entry.active(router.route) ? 'page' : undefined}>
          {t(entry.label)}
          {#if entry.href === links.events && alerts.length > 0}
            <span class="count" class:critical title={t('alerts.count', { count: alerts.length })}>
              <span aria-hidden="true">{alerts.length}</span>
              <span class="visually-hidden">{t('alerts.count', { count: alerts.length })}</span>
            </span>
          {/if}
        </a>
      </li>
    {/each}
  </ul>
</nav>

<style>
  .sidebar {
    padding: 1rem 0.75rem;
    border-right: 1px solid var(--border);
    background: var(--surface);
  }

  ul {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    margin: 0;
    padding: 0;
    list-style: none;
  }

  a {
    display: block;
    padding: 0.5rem 0.75rem;
    border-radius: 6px;
    color: var(--text);
    text-decoration: none;
  }

  a:hover {
    background: var(--hover);
  }

  a[aria-current='page'] {
    background: var(--selected-bg);
    color: var(--selected-text);
    font-weight: 600;
  }

  .count {
    display: inline-block;
    min-width: 1.4em;
    margin-left: 0.35rem;
    padding: 0 0.4em;
    border-radius: 999px;
    background: var(--status-warning);
    color: #1b2420;
    font-size: 0.75rem;
    font-weight: 700;
    text-align: center;
  }

  .count.critical {
    background: var(--status-critical);
    color: #fff;
  }

  @media (max-width: 48rem) {
    .sidebar {
      padding: 0.5rem 1rem;
      border-right: none;
      border-bottom: 1px solid var(--border);
    }

    ul {
      flex-direction: row;
      flex-wrap: wrap;
    }
  }
</style>
