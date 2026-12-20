<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { onMount } from 'svelte';
  import Dashboard from '../pages/Dashboard.svelte';
  import DatasetDetail from '../pages/DatasetDetail.svelte';
  import Datasets from '../pages/Datasets.svelte';
  import DriveDetail from '../pages/DriveDetail.svelte';
  import Drives from '../pages/Drives.svelte';
  import Events from '../pages/Events.svelte';
  import NotificationSettings from '../pages/NotificationSettings.svelte';
  import PoolDetail from '../pages/PoolDetail.svelte';
  import Pools from '../pages/Pools.svelte';
  import Shares from '../pages/Shares.svelte';
  import Snapshots from '../pages/Snapshots.svelte';
  import Users from '../pages/Users.svelte';
  import { t } from '../lib/i18n.svelte';
  import { startLive, stopLive } from '../lib/live.svelte';
  import { links, router } from '../lib/router.svelte';
  import LiveNotice from './LiveNotice.svelte';
  import Sidebar from './Sidebar.svelte';

  // Layout after login: sidebar on the left, the current page on the
  // right. The live stream runs while this component is shown.
  onMount(() => {
    startLive();
    return stopLive;
  });
</script>

<div class="shell">
  <Sidebar />
  <main>
    <LiveNotice pools={['dashboard', 'pools', 'pool', 'datasets', 'dataset', 'snapshots'].includes(router.route.page)} />
    {#if router.route.page === 'dashboard'}
      <Dashboard />
    {:else if router.route.page === 'pools'}
      <Pools />
    {:else if router.route.page === 'pool'}
      {#key router.route.name}
        <PoolDetail name={router.route.name} />
      {/key}
    {:else if router.route.page === 'datasets'}
      <Datasets />
    {:else if router.route.page === 'dataset'}
      {#key router.route.name}
        <DatasetDetail name={router.route.name} section={router.route.section} />
      {/key}
    {:else if router.route.page === 'snapshots'}
      <Snapshots />
    {:else if router.route.page === 'drives'}
      <Drives />
    {:else if router.route.page === 'drive'}
      {#key router.route.id}
        <DriveDetail id={router.route.id} />
      {/key}
    {:else if router.route.page === 'shares'}
      {#key router.route.protocol}
        <Shares protocol={router.route.protocol ?? 'smb'} />
      {/key}
    {:else if router.route.page === 'users'}
      <Users />
    {:else if router.route.page === 'events'}
      <Events />
    {:else if router.route.page === 'settings'}
      <NotificationSettings />
    {:else}
      <h1>{t('page.notFound')}</h1>
      <p><a href={links.dashboard}>{t('nav.dashboard')}</a></p>
    {/if}
  </main>
</div>

<style>
  .shell {
    display: grid;
    grid-template-columns: 13rem 1fr;
    min-height: calc(100vh - 3.5rem);
  }

  main {
    min-width: 0;
    padding: 1.5rem;
  }

  @media (max-width: 48rem) {
    .shell {
      grid-template-columns: 1fr;
      grid-template-rows: auto 1fr;
    }

    main {
      padding: 1rem;
    }
  }
</style>
