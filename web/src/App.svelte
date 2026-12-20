<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { onMount } from 'svelte';
  import Login from './components/Login.svelte';
  import Shell from './components/Shell.svelte';
  import TopBar from './components/TopBar.svelte';
  import { t } from './lib/i18n.svelte';
  import { loadSession, session } from './lib/session.svelte';

  onMount(() => {
    void loadSession();
  });

  $effect(() => {
    document.title = t('app.name');
  });
</script>

<TopBar />

{#if session.state === 'loading'}
  <main class="loading" aria-busy="true">{t('app.loading')}</main>
{:else if session.state === 'authenticated'}
  <Shell />
{:else}
  <Login />
{/if}

<style>
  .loading {
    margin: 3rem auto;
    text-align: center;
    color: var(--muted);
  }
</style>
