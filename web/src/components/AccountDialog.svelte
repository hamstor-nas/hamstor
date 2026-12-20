<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { tick } from 'svelte';
  import {
    accountNameProblem,
    maxNumber,
    minNumber,
    parseNumber,
    previewAccount,
    runAccount,
    validDisplayName,
    warningText,
    type Account,
    type AccountList,
    type AccountPreview,
    type AccountRequest,
  } from '../lib/accounts';
  import { blockedText, datasetFailure, type Failure } from '../lib/datasetText';
  import { t } from '../lib/i18n.svelte';
  import StatusIcon from './StatusIcon.svelte';

  // Creates a user or a group, or changes the display name of a user. The
  // server suggests the number and gives the command.
  let { list, onDone }: { list: AccountList | null; onDone: (text: () => string, warning?: string) => void } = $props();

  type Mode = 'user' | 'group' | 'rename';

  const uid = $props.id();
  const typingPause = 300; // ms without a key before the server is asked

  let dialog = $state<HTMLDialogElement | null>(null);
  let heading = $state<HTMLHeadingElement | null>(null);
  let mode = $state<Mode>('user');
  let name = $state('');
  let display = $state('');
  let oldDisplay = $state('');
  let automatic = $state(true);
  let numberText = $state('');
  let accepted = $state(false);
  let preview = $state.raw<AccountPreview | null>(null);
  let busy = $state(false);
  let error = $state<Failure | null>(null);
  let request = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const object = $derived(mode === 'group' ? ('groups' as const) : ('users' as const));
  const action = $derived(mode === 'rename' ? ('update' as const) : ('create' as const));
  const nameProblem = $derived(mode === 'rename' ? null : accountNameProblem(name, list));
  const displayOk = $derived(mode === 'group' || validDisplayName(display));
  const number = $derived(parseNumber(numberText));
  const complete = $derived(!nameProblem && displayOk && (mode === 'rename' ? display !== oldDisplay : automatic || number !== null));
  const warnings = $derived(preview?.warnings ?? []);
  const ready = $derived(complete && preview !== null && (warnings.length === 0 || accepted));

  export async function show(m: Mode, account?: Account): Promise<void> {
    mode = m;
    name = account?.name ?? '';
    display = oldDisplay = account?.display_name ?? '';
    automatic = true;
    numberText = '';
    busy = false;
    changed();
    dialog?.showModal();
    await tick();
    heading?.focus();
  }

  function body(): AccountRequest {
    const req: AccountRequest = { name };
    if (mode !== 'group') req.display_name = display;
    if (mode !== 'rename' && !automatic && number !== null) req.number = number;
    return req;
  }

  /** Something was entered: the preview no longer fits. */
  function changed(): void {
    const mine = ++request;
    clearTimeout(timer);
    preview = null;
    accepted = false;
    error = null;
    if (!complete) return;
    timer = setTimeout(async () => {
      try {
        const p = await previewAccount(object, action, body());
        if (mine === request) preview = p;
      } catch (err) {
        if (mine === request) error = datasetFailure(err);
      }
    }, typingPause);
  }

  async function submit(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (!ready || busy || !preview) return;
    busy = true;
    error = null;
    const done = mode === 'user' ? 'account.create.done' : mode === 'group' ? 'account.group.create.done' : 'account.rename.done';
    const req = { ...body(), number_confirmed: accepted };
    if (mode !== 'rename' && automatic) req.expected_number = preview.number;
    try {
      const res = await runAccount(object, action, req);
      dialog?.close();
      onDone(() => t(done, { name: res.name, number: res.number }), res.warning);
    } catch (err) {
      error = datasetFailure(err);
    } finally {
      busy = false;
    }
  }
</script>

<dialog bind:this={dialog} oncancel={(e) => busy && e.preventDefault()} aria-labelledby="{uid}-title">
  <h2 id="{uid}-title" bind:this={heading} tabindex="-1">
    {mode === 'user' ? t('account.create.title') : mode === 'group' ? t('account.group.create.title') : t('account.rename.title', { name })}
  </h2>
  <form onsubmit={submit} novalidate>
    {#if mode === 'user'}<p class="small muted">{t('account.create.hint')}</p>{/if}
    {#if mode !== 'rename'}
      <label class="field">
        <span>{t('account.name')}</span>
        <input
          type="text"
          class="mono"
          bind:value={name}
          oninput={changed}
          maxlength="64"
          autocomplete="off"
          autocapitalize="off"
          spellcheck="false"
          disabled={busy}
          aria-invalid={!!nameProblem && name !== ''}
          aria-describedby="{uid}-name"
        />
      </label>
      <p id="{uid}-name" class="small" class:muted={!nameProblem || name === ''} class:critical-text={!!nameProblem && name !== ''}>
        {nameProblem && name !== '' ? t(`account.nameProblem.${nameProblem}`) : t('account.nameHint')}
      </p>
    {/if}
    {#if mode !== 'group'}
      <label class="field">
        <span>{t('account.displayName')}</span>
        <input type="text" bind:value={display} oninput={changed} maxlength="128" autocomplete="off" disabled={busy} aria-invalid={!displayOk} aria-describedby="{uid}-display" />
      </label>
      <p id="{uid}-display" class="small" class:muted={displayOk} class:critical-text={!displayOk}>
        {displayOk ? t('account.displayHint') : t('account.error.invalid_display_name')}
      </p>
    {/if}
    {#if mode !== 'rename'}
      <fieldset disabled={busy}>
        <legend>{mode === 'user' ? t('account.number.user') : t('account.number.group')}</legend>
        <label><input type="radio" bind:group={automatic} value={true} onchange={changed} /> {t('account.number.auto')}</label>
        <label><input type="radio" bind:group={automatic} value={false} onchange={changed} /> {t('account.number.manual')}</label>
        {#if !automatic}
          <input
            type="text"
            inputmode="numeric"
            class="mono number"
            bind:value={numberText}
            oninput={changed}
            maxlength="5"
            autocomplete="off"
            aria-label={t('account.number.manual')}
            aria-describedby="{uid}-number"
            aria-invalid={numberText !== '' && number === null}
          />
          <p id="{uid}-number" class="small muted">{t('account.number.range', { min: minNumber, max: maxNumber })}</p>
        {/if}
      </fieldset>
    {/if}
    {#if warnings.length > 0}
      <div class="box warning">
        <StatusIcon level="warning" />
        <div>
          {#each warnings as w (w.code)}<p>{warningText(w)}</p>{/each}
          <label class="accept"><input type="checkbox" bind:checked={accepted} disabled={busy} /> {t('account.number.accept')}</label>
        </div>
      </div>
    {/if}
    {#if mode === 'user' && preview?.smb_blocked && preview.smb_blocked.code !== 'samba_not_installed'}
      <p class="small muted">{t('account.smb.createUnchecked', { reason: blockedText(preview.smb_blocked) })}</p>
    {/if}
    <p class="small">{t('action.command')}</p>
    <pre class="mono commands" aria-live="polite">{preview?.commands.join('\n') ?? '…'}</pre>
    {#if error}
      <div class="box" role="alert">
        <StatusIcon level="critical" />
        <div>
          <p>{error.text}</p>
          {#if error.detail}<p class="mono small" lang="en">{error.detail}</p>{/if}
        </div>
      </div>
    {/if}
    <div class="dialog-buttons">
      <button type="button" onclick={() => dialog?.close()} disabled={busy}>{t('action.cancel')}</button>
      <button type="submit" class="primary" disabled={busy || !ready} aria-busy={busy}>
        {busy ? t('action.running') : mode === 'rename' ? t('account.save') : t('account.create.submit')}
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

  fieldset {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    min-width: 0;
    margin: 0.5rem 0 0.75rem;
    padding: 0.6rem 0.9rem;
    border: 1px solid var(--border);
    border-radius: 8px;
  }

  .number {
    width: 8rem;
  }

  .commands {
    margin: 0 0 1rem;
    padding: 0.6rem 0.8rem;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--bg);
    white-space: pre-wrap;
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

  .box.warning {
    border-left-color: var(--status-warning);
    color: var(--text);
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
