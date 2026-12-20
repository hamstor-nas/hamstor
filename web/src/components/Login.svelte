<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { ApiError } from '../lib/api';
  import { t } from '../lib/i18n.svelte';
  import { login } from '../lib/session.svelte';

  let username = $state('');
  let password = $state('');
  let busy = $state(false);
  let error = $state<string | null>(null);

  function errorMessage(err: unknown): string {
    if (err instanceof ApiError) {
      switch (err.code) {
        case 'invalid_credentials':
          return t('login.error.invalid');
        case 'pam_not_installed':
          return t('login.error.pamNotInstalled');
        case 'server_busy':
          return t('login.error.busy');
        case 'too_many_attempts':
          return t('login.error.locked', { minutes: Math.max(1, Math.ceil((err.retryAfterSeconds ?? 60) / 60)) });
        default:
          return t('login.error.server');
      }
    }
    return t('login.error.network');
  }

  async function submit(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (busy) return;
    busy = true;
    error = null;
    try {
      await login(username, password);
    } catch (err) {
      error = errorMessage(err);
    } finally {
      // Do not keep the password in the page longer than needed.
      password = '';
      busy = false;
    }
  }
</script>

<main>
  <form class="card" onsubmit={submit}>
    <h1>{t('app.name')}</h1>
    <p class="tagline">{t('app.subtitle')}</p>
    <p class="title">{t('login.title')}</p>

    <label>
      <span>{t('login.username')}</span>
      <input
        name="username"
        autocomplete="username"
        autocapitalize="none"
        spellcheck="false"
        required
        bind:value={username}
      />
    </label>
    <label>
      <span>{t('login.password')}</span>
      <input type="password" name="password" autocomplete="current-password" required bind:value={password} />
    </label>

    {#if error}
      <p class="error" role="alert">
        <span class="error-icon" aria-hidden="true">✕</span>
        <span>{error}</span>
      </p>
    {/if}

    <button type="submit" class="primary" disabled={busy}>
      {busy ? t('login.submitting') : t('login.submit')}
    </button>
    <p class="hint">{t('login.hint')}</p>
  </form>
  <footer>{t('login.disclaimer')}</footer>
</main>

<style>
  main {
    max-width: 24rem;
    margin: 3rem auto;
    padding: 0 1rem;
  }

  form {
    display: flex;
    flex-direction: column;
    gap: 1rem;
  }

  h1 {
    margin: 0;
    font-size: 2rem;
    letter-spacing: 0.08em;
    color: var(--brand-text);
  }

  .tagline {
    margin: -0.75rem 0 0;
    color: var(--muted);
  }

  .title {
    margin: 0;
  }

  label {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    font-weight: 600;
  }

  input {
    font: inherit;
    font-weight: 400;
    padding: 0.5rem 0.6rem;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--bg);
    color: var(--text);
  }

  input:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }

  .error {
    display: flex;
    gap: 0.5rem;
    align-items: flex-start;
    margin: 0;
    padding: 0.6rem 0.75rem;
    border: 1px solid var(--status-critical);
    border-radius: 6px;
  }

  .error-icon {
    color: var(--status-critical);
    font-weight: 700;
  }

  .hint {
    margin: 0;
    color: var(--muted);
    font-size: 0.875rem;
  }

  footer {
    margin-top: 1rem;
    color: var(--muted);
    font-size: 0.8rem;
  }
</style>
