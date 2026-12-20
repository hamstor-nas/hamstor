<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { tick } from 'svelte';
  import { previewAccount, runAccount, type Account } from '../lib/accounts';
  import { datasetFailure, type Failure } from '../lib/datasetText';
  import { t } from '../lib/i18n.svelte';
  import { minPassword, passwordProblem } from '../lib/shares';
  import StatusIcon from './StatusIcon.svelte';

  // Sets the password of a user for network shares. It is sent once and
  // forgotten when the dialog closes.
  let { onDone }: { onDone: (text: () => string, warning?: string) => void } = $props();

  const uid = $props.id();

  let dialog = $state<HTMLDialogElement | null>(null);
  let heading = $state<HTMLHeadingElement | null>(null);
  let account = $state.raw<Account | null>(null);
  let password = $state('');
  let repeated = $state('');
  let commands = $state.raw<string[] | null>(null);
  let busy = $state(false);
  let error = $state<Failure | null>(null);
  let request = 0;

  const problem = $derived(passwordProblem(password));
  const differs = $derived(repeated !== '' && repeated !== password);

  export async function show(a: Account): Promise<void> {
    const mine = ++request;
    account = a;
    password = repeated = '';
    commands = null;
    error = null;
    dialog?.showModal();
    await tick();
    heading?.focus();
    try {
      const p = await previewAccount('users', 'smb-password', { name: a.name });
      if (mine === request) commands = p.commands;
    } catch (err) {
      if (mine === request) error = datasetFailure(err);
    }
  }

  async function submit(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (!account || busy || !commands || problem || repeated !== password) return;
    const name = account.name;
    busy = true;
    error = null;
    try {
      const res = await runAccount('users', 'smb-password', { name, password });
      dialog?.close();
      onDone(() => t('account.smb.password.done', { name }), res.warning);
    } catch (err) {
      error = datasetFailure(err);
    } finally {
      busy = false;
    }
  }
</script>

<dialog bind:this={dialog} oncancel={(e) => busy && e.preventDefault()} onclose={() => (password = repeated = '')} aria-labelledby="{uid}-title">
  <h2 id="{uid}-title" bind:this={heading} tabindex="-1">{t('account.smb.password.title', { name: account?.name ?? '' })}</h2>
  <form onsubmit={submit} novalidate>
    <p class="small muted">{t('account.smb.password.hint')}</p>
    {#if account?.smb === 'enabled'}<p class="small">{t('account.smb.password.sessions')}</p>{/if}
    {#if account?.smb === 'disabled'}<p class="small">{t('account.smb.password.staysDisabled')}</p>{/if}
    <label class="field">
      <span>{t('account.smb.password.new')}</span>
      <input type="password" bind:value={password} autocomplete="new-password" disabled={busy} aria-invalid={password !== '' && !!problem} aria-describedby="{uid}-rule" />
    </label>
    <p id="{uid}-rule" class="small" class:muted={password === '' || !problem} class:critical-text={password !== '' && !!problem}>
      {problem === 'chars' ? t('share.error.smb_password_invalid') : problem === 'long' ? t('share.error.smb_password_too_long') : t('account.smb.password.rule', { min: minPassword })}
    </p>
    <label class="field">
      <span>{t('account.smb.password.repeat')}</span>
      <input type="password" bind:value={repeated} autocomplete="new-password" disabled={busy} aria-invalid={differs} aria-describedby="{uid}-repeat" />
    </label>
    <p id="{uid}-repeat" class="small critical-text" aria-live="polite">{differs ? t('account.smb.password.differs') : ''}</p>
    <p class="small">{t('action.command')}</p>
    <pre class="mono commands">{commands?.join('\n') ?? '…'}</pre>
    <p class="small muted">{t('account.smb.password.stdin')}</p>
    {#if error}
      <div class="box" role="alert">
        <StatusIcon level="critical" />
        <div>
          <p>{error.text}</p>
          {#if error.detail}<p class="mono small" lang="en">{error.detail}</p>{/if}
          {#if error.applied}<p class="small">{error.applied}</p>{/if}
        </div>
      </div>
    {/if}
    <div class="dialog-buttons">
      <button type="button" onclick={() => dialog?.close()} disabled={busy}>{t('action.cancel')}</button>
      <button type="submit" class="primary" disabled={busy || !commands || !!problem || repeated !== password} aria-busy={busy}>
        {busy ? t('action.running') : t('account.smb.password.submit')}
      </button>
    </div>
  </form>
</dialog>

<style>
  dialog {
    width: min(36rem, calc(100vw - 1rem));
    max-height: calc(100dvh - 1rem);
    padding: 1.5rem;
    border: 1px solid var(--border);
    border-radius: 12px;
    background: var(--surface);
    color: var(--text);
  }

  dialog::backdrop {
    background: rgb(0 0 0 / 0.5);
  }

  h2 {
    margin: 0 0 0.75rem;
    font-size: 1.1rem;
    overflow-wrap: anywhere;
  }

  h2:focus {
    outline: none;
  }

  p {
    margin: 0.25rem 0 0.5rem;
    overflow-wrap: anywhere;
  }

  .field {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    margin-top: 0.5rem;
  }

  .commands {
    max-height: 18rem;
    margin: 0 0 1rem;
    padding: 0.6rem 0.8rem;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--bg);
    white-space: pre-wrap;
    overflow: auto;
    overflow-wrap: anywhere;
  }

  .box {
    display: flex;
    gap: 0.5rem;
    align-items: flex-start;
    margin: 0.75rem 0;
    padding: 0.6rem 0.9rem;
    border: 1px solid var(--border);
    border-left: 4px solid var(--status-critical);
    border-radius: 8px;
    color: var(--status-critical-text);
  }

  .box p {
    margin: 0 0 0.35rem;
  }

  .dialog-buttons {
    display: flex;
    flex-wrap: wrap;
    justify-content: flex-end;
    gap: 0.5rem;
    margin-top: 1rem;
  }

  .dialog-buttons button:not(.primary) {
    padding: 0.5rem 0.9rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
  }

  .dialog-buttons button:disabled {
    cursor: not-allowed;
  }

  .mono {
    font-family: ui-monospace, monospace;
    font-size: 0.9em;
  }

  .muted {
    color: var(--muted);
  }

  .critical-text {
    color: var(--status-critical-text);
  }

  .small {
    font-size: 0.85rem;
  }

  @media (max-width: 600px) {
    dialog {
      padding: 1rem;
    }
  }
</style>
