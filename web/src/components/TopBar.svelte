<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { i18n, messages, supportedLocales, t } from '../lib/i18n.svelte';
  import { logout, session } from '../lib/session.svelte';
  import { theme, themeChoices } from '../lib/theme.svelte';
</script>

<header class="topbar">
  <span class="brand">{t('app.name')}</span>
  <div class="controls">
    <label>
      <span>{t('language.label')}</span>
      <select bind:value={i18n.locale}>
        {#each supportedLocales as code (code)}
          <option value={code}>{messages[code]['locale.name']}</option>
        {/each}
      </select>
    </label>
    <label>
      <span>{t('theme.label')}</span>
      <select bind:value={theme.choice}>
        {#each themeChoices as choice (choice)}
          <option value={choice}>{t(`theme.${choice}`)}</option>
        {/each}
      </select>
    </label>
    {#if session.info}
      <span class="user">{t('session.user', { user: session.info.username })}</span>
      <button type="button" class="logout" onclick={() => void logout()}>{t('session.logout')}</button>
    {/if}
  </div>
</header>

<style>
  .topbar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem 1rem;
    padding: 0.75rem 1rem;
    background: var(--topbar-bg);
    color: var(--topbar-text);
  }

  .brand {
    font-weight: 700;
    letter-spacing: 0.08em;
  }

  .controls {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.5rem 1rem;
    font-size: 0.875rem;
  }

  label {
    display: flex;
    align-items: center;
    gap: 0.4rem;
  }

  .user {
    font-weight: 600;
  }

  .logout {
    padding: 0.25rem 0.75rem;
    border: 1px solid currentColor;
    background: transparent;
    color: inherit;
  }

  .logout:hover {
    background: rgb(255 255 255 / 0.12);
  }
</style>
