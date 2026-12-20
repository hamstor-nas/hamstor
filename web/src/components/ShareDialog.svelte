<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { tick } from 'svelte';
  import { datasetFailure, type Failure } from '../lib/datasetText';
  import { t } from '../lib/i18n.svelte';
  import { links } from '../lib/router.svelte';
  import {
    accessOf,
    accessText,
    previewShare,
    rightsOf,
    runShare,
    shareNameProblem,
    suggestName,
    targetText,
    validComment,
    type Principal,
    type Right,
    type Share,
    type ShareList,
    type SharePreview,
    type ShareRequest,
  } from '../lib/shares';
  import StatusIcon from './StatusIcon.svelte';

  // Creates or changes a share. The preview from the server is what Samba gets.
  let { onDone, onFailed }: { onDone: (text: () => string, warning?: string) => void; onFailed: () => void } = $props();

  const uid = $props.id();
  const typingPause = 300; // ms without a key before the server is asked
  const rights: Right[] = ['none', 'read', 'write'];

  let dialog = $state<HTMLDialogElement | null>(null);
  let heading = $state<HTMLHeadingElement | null>(null);
  let list = $state.raw<ShareList | null>(null);
  let old = $state.raw<Share | null>(null);
  let dataset = $state('');
  let name = $state('');
  let nameTyped = false;
  let comment = $state('');
  let readOnly = $state(false);
  let chosen = $state<Record<string, Right>>({});
  let preview = $state.raw<SharePreview | null>(null);
  let busy = $state(false);
  let error = $state<Failure | null>(null);
  let request = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const principals = $derived(list?.principals ?? []);
  const targets = $derived(list?.targets ?? []);
  const nameProblem = $derived(old ? null : shareNameProblem(name, list));
  const commentOk = $derived(validComment(comment));
  const access = $derived(accessOf(principals, chosen));
  const complete = $derived(!nameProblem && commentOk && dataset !== '' && access.length > 0);

  export async function show(l: ShareList, share?: Share): Promise<void> {
    list = l;
    old = share ?? null;
    dataset = share?.dataset ?? '';
    name = share?.name ?? '';
    nameTyped = false;
    comment = share?.comment ?? '';
    readOnly = share?.read_only ?? false;
    chosen = rightsOf(l.principals, share?.access ?? []);
    busy = false;
    changed();
    dialog?.showModal();
    await tick();
    heading?.focus();
  }

  function body(): ShareRequest {
    const req: ShareRequest = { name, comment, read_only: readOnly, access };
    if (!old) req.dataset = dataset;
    return req;
  }

  /** Something was entered: the preview no longer fits. */
  function changed(): void {
    const mine = ++request;
    clearTimeout(timer);
    preview = null;
    error = null;
    if (!complete) return;
    timer = setTimeout(async () => {
      try {
        const p = await previewShare(old ? 'update' : 'create', body());
        if (mine === request) preview = p;
      } catch (err) {
        // Nothing to save yet is no error.
        if (mine === request) error = err instanceof Error && 'code' in err && err.code === 'share_no_changes' ? null : datasetFailure(err);
      }
    }, typingPause);
  }

  function datasetChosen(): void {
    if (!nameTyped) name = suggestName(dataset, list);
    changed();
  }

  function display(p: Principal): string {
    return p.display_name ? `${accessText({ ...p, write: false })} (${p.display_name})` : accessText({ ...p, write: false });
  }

  async function submit(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (!preview || busy) return;
    busy = true;
    error = null;
    const action = old ? 'update' : 'create';
    try {
      const res = await runShare(action, body());
      dialog?.close();
      onDone(() => t(`share.${action}.done`, { name: res.name }), res.warning);
    } catch (err) {
      error = datasetFailure(err);
      onFailed();
    } finally {
      busy = false;
    }
  }
</script>

<dialog bind:this={dialog} oncancel={(e) => busy && e.preventDefault()} aria-labelledby="{uid}-title">
  <h2 id="{uid}-title" bind:this={heading} tabindex="-1">{old ? t('share.update.title', { name }) : t('share.create.title')}</h2>
  <form onsubmit={submit} novalidate>
    {#if old}
      <p>{t('share.dataset')}: <span class="mono">{old.dataset}</span> (<span class="mono">{old.path}</span>)</p>
    {:else}
      <label class="field">
        <span>{t('share.dataset')}</span>
        <select bind:value={dataset} onchange={datasetChosen} disabled={busy} aria-describedby="{uid}-dataset">
          <option value="" disabled>{t('share.chooseDataset')}</option>
          {#each targets as x (x.dataset)}
            <option value={x.dataset} disabled={!!x.reason}>{x.dataset}{x.reason ? ` – ${targetText(x.reason)}` : ` (${x.path})`}</option>
          {/each}
        </select>
      </label>
      <p id="{uid}-dataset" class="small muted">{t('share.datasetHint')}</p>
      <label class="field">
        <span>{t('share.name')}</span>
        <input
          type="text"
          class="mono"
          bind:value={name}
          oninput={() => {
            nameTyped = true;
            changed();
          }}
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
        {nameProblem && name !== '' ? t(`share.nameProblem.${nameProblem}`) : t('share.nameHint')}
      </p>
    {/if}
    <label class="field">
      <span>{t('share.comment')}</span>
      <input type="text" bind:value={comment} oninput={changed} maxlength="128" autocomplete="off" disabled={busy} aria-invalid={!commentOk} aria-describedby="{uid}-comment" />
    </label>
    <p id="{uid}-comment" class="small" class:muted={commentOk} class:critical-text={!commentOk}>
      {commentOk ? t('share.commentHint') : t('share.error.invalid_share_comment')}
    </p>
    <fieldset disabled={busy}>
      <legend>{t('share.access')}</legend>
      {#if principals.length === 0}
        <p class="small">{t('share.nobody')} <a href={links.users}>{t('nav.users')}</a></p>
      {:else}
        <div class="people">
          {#each principals as p (p.type + p.name)}
            <label for="{uid}-{p.type}-{p.name}">
              {display(p)}
              {#if p.smb === 'none'}<span class="small muted">{t('share.noPassword')}</span>{/if}
              {#if p.smb === 'disabled'}<span class="small muted">{t('share.userDisabled')}</span>{/if}
            </label>
            <select id="{uid}-{p.type}-{p.name}" bind:value={chosen[`${p.type}:${p.name}`]} onchange={changed}>
              {#each rights as r (r)}<option value={r}>{t(`share.right.${r}`)}</option>{/each}
            </select>
          {/each}
        </div>
        <p class="small muted">{t('share.accessHint')}</p>
      {/if}
      {#if old && old.missing.length > 0}
        <p class="small">{t('share.missing', { names: old.missing.map(accessText).join(', ') })}</p>
      {/if}
    </fieldset>
    <label class="check"><input type="checkbox" bind:checked={readOnly} onchange={changed} disabled={busy} /> {t('share.readOnly')}</label>
    <p class="small muted">{t('share.readOnlyHint')}</p>
    {#if preview}
      {#if old && preview.connections > 0}<p class="small">{t('share.update.connections')}</p>{/if}
      <details>
        <summary>{t('share.preview')}</summary>
        <pre class="mono commands">{preview.config}</pre>
      </details>
      <p class="small">{t('action.command')}</p>
      <pre class="mono commands" aria-live="polite">{preview.commands.join('\n')}</pre>
    {/if}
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
      <button type="submit" class="primary" disabled={busy || !preview} aria-busy={busy}>
        {busy ? t('action.running') : old ? t('account.save') : t('account.create.submit')}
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

  select {
    max-width: 100%;
  }

  fieldset {
    min-width: 0;
    margin: 0.75rem 0;
    padding: 0.6rem 0.9rem;
    border: 1px solid var(--border);
    border-radius: 8px;
  }

  .people {
    display: grid;
    grid-template-columns: 1fr auto;
    gap: 0.4rem 1rem;
    align-items: center;
    max-height: 16rem;
    overflow-x: hidden;
    overflow-y: auto;
  }

  .people label {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .people label span {
    display: block;
  }

  summary {
    margin-bottom: 0.5rem;
    cursor: pointer;
  }

  @media (max-width: 600px) {
    dialog {
      padding: 1rem;
    }
  }
</style>
