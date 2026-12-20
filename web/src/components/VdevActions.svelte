<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { tick } from 'svelte';
  import { ApiError } from '../lib/api';
  import { candidateReason } from '../lib/candidates';
  import { formatBytes } from '../lib/format';
  import { t, type MessageKey } from '../lib/i18n.svelte';
  import { knownActionErrors } from '../lib/poolActions';
  import type { Pool, Vdev } from '../lib/pools';
  import {
    fetchCandidates,
    previewVdev,
    runVdev,
    vdevActions,
    vdevBlocked,
    type CandidateList,
    type VdevAction,
    type VdevActionInfo,
  } from '../lib/vdevActions';
  import StatusIcon from './StatusIcon.svelte';

  // The menu and dialogs for the devices of a pool. The device table calls
  // openMenu; there is one menu for the whole page (a popover, because the
  // tables scroll and would cut it off).
  let { pool, stale }: { pool: Pool; stale: boolean } = $props();

  let menu = $state<HTMLDivElement | null>(null);
  let dialog = $state<HTMLDialogElement | null>(null);
  let vdev = $state<Vdev | null>(null);
  let action = $state<VdevAction>('offline');
  let list = $state<CandidateList | null>(null);
  let listError = $state<string | null>(null);
  let chosen = $state('');
  let temporary = $state(false);
  let typedName = $state('');
  let preview = $state<VdevActionInfo | null>(null);
  let running = $state(false);
  let error = $state<{ text: string; detail?: string } | null>(null);
  let result = $state<{ warning: boolean; text: string; detail?: string } | null>(null);
  let request = 0; // the latest request; older answers are dropped

  const typedOk = $derived(preview?.confirm !== 'typed' || typedName === preview.pool);

  function errorText(code: string): string {
    return (knownActionErrors as readonly string[]).includes(code)
      ? t(`action.error.${code}` as MessageKey)
      : t('action.error.generic');
  }

  function failure(err: unknown): { text: string; detail?: string } {
    if (!(err instanceof ApiError)) return { text: t('action.error.network') };
    if (err.code === 'device_not_eligible' && err.detail) {
      return { text: `${errorText(err.code)} ${candidateReason(err.detail)}` };
    }
    return { text: errorText(err.code), detail: err.detail };
  }

  /** Why a menu item is disabled, or null. */
  function blocked(v: Vdev, a: VdevAction): string | null {
    if (stale) return t('actions.stale');
    const key = vdevBlocked(pool, v, a);
    if (key) return t(key);
    if (a !== 'replace') return null;
    if (listError) return listError;
    if (!list) return t('vdevAction.checking');
    if (list.allowed) return null;
    const text = errorText(list.reason ?? '');
    return list.message ? `${text} (${list.message})` : text;
  }

  async function loadList(guid: string): Promise<void> {
    const id = ++request;
    list = null;
    listError = null;
    try {
      const l = await fetchCandidates(pool.name, guid);
      if (id === request) list = l;
    } catch (err) {
      if (id === request) listError = failure(err).text;
    }
  }

  /** Opens the menu for a device below its button. */
  export async function openMenu(v: Vdev, button: HTMLElement): Promise<void> {
    if (!menu || !v.guid) return;
    vdev = v;
    const loaded = loadList(v.guid);
    menu.showPopover();
    await place(button);
    await loaded; // the reasons can change the height
    await place(button);
  }

  /** Puts the rendered menu below the button, inside the window. */
  async function place(button: HTMLElement): Promise<void> {
    await tick();
    if (!menu?.matches(':popover-open')) return;
    const r = button.getBoundingClientRect();
    menu.style.left = `${Math.max(8, r.right - menu.offsetWidth)}px`;
    menu.style.top = `${Math.max(8, Math.min(r.bottom + 4, window.innerHeight - menu.offsetHeight - 8))}px`;
  }

  async function loadPreview(): Promise<void> {
    if (!vdev?.guid) return;
    const id = ++request;
    preview = null;
    error = null;
    try {
      const p = await previewVdev(pool.name, vdev.guid, action, options());
      if (id === request) preview = p;
    } catch (err) {
      if (id === request) error = failure(err);
    }
  }

  function options(): { temporary?: boolean; newDevice?: string } {
    if (action === 'offline') return { temporary };
    return action === 'replace' ? { newDevice: chosen } : {};
  }

  function open(a: VdevAction): void {
    menu?.hidePopover();
    action = a;
    chosen = '';
    temporary = false;
    typedName = '';
    preview = null;
    error = null;
    result = null;
    dialog?.showModal();
    if (a !== 'replace') void loadPreview();
  }

  async function confirm(): Promise<void> {
    if (!vdev?.guid || !preview || running || !typedOk) return;
    running = true;
    error = null;
    const name = vdev.name;
    try {
      const res = await runVdev(pool.name, vdev.guid, action, options(), preview.confirm === 'typed' ? typedName : undefined);
      result = { warning: !!res.warning, text: t(`vdevAction.success.${action}`, { device: name }), detail: res.warning };
      dialog?.close();
    } catch (err) {
      error = failure(err);
    } finally {
      running = false;
    }
  }
</script>

{#if result}
  <div class="result" class:warning={result.warning} role="status">
    <StatusIcon level={result.warning ? 'warning' : 'good'} />
    <div>
      <p>{result.text}</p>
      {#if result.detail}<p class="mono small" lang="en">{result.detail}</p>{/if}
    </div>
  </div>
{/if}

<div bind:this={menu} popover="auto" class="menu" role="group" aria-label={t('vdevAction.menu')}>
  {#if vdev}
    {#each vdevActions as a (a)}
      {@const reason = blocked(vdev, a)}
      <button type="button" disabled={reason !== null} onclick={() => open(a)}>
        {t(`vdevAction.${a}`)}
        {#if reason}<span class="small reason">{reason}</span>{/if}
      </button>
    {/each}
  {/if}
</div>

<dialog bind:this={dialog} oncancel={(e) => running && e.preventDefault()} aria-labelledby="vdev-title">
  {#if vdev}
    <h2 id="vdev-title">{t('vdevAction.title', { action: t(`vdevAction.${action}`), pool: pool.name })}</h2>
    <p>{t(`vdevAction.explain.${action}`)}</p>

    {#if action === 'replace' && list}
      <h3>{t('vdevAction.oldDevice')}</h3>
      <dl>
        <dt>{t('vdev.name')}</dt>
        <dd class="mono">{list.old.name}</dd>
        {#if list.old.type === 'disk'}
          <dt>{t('vdevAction.device')}</dt>
          <dd class="mono">{list.old.device === 'unknown' ? t('value.notAvailable') : list.old.device}</dd>
          <dt>{t('drive.model')}</dt>
          <dd>{list.old.model || t('value.notAvailable')}</dd>
          <dt>{t('drive.size')}</dt>
          <dd>{list.old.size ? formatBytes(list.old.size) : t('value.notAvailable')}</dd>
          <dt>{t('drive.serial')}</dt>
          <dd class="mono">{list.old.serial || t('value.notAvailable')}</dd>
        {/if}
      </dl>
      <fieldset disabled={running}>
        <legend>{t('vdevAction.newDevice')}</legend>
        {#each list.candidates as c (c.device)}
          <label class="candidate" class:off={!c.eligible}>
            <input
              type="radio"
              name="new-device"
              value={c.id}
              disabled={!c.eligible}
              bind:group={chosen}
              onchange={loadPreview}
            />
            <span>
              <strong class="mono">{c.device}</strong>
              {c.model || t('value.notAvailable')} · {formatBytes(c.size)}
              <br /><span class="small">{t('drive.serial')}: <span class="mono">{c.serial || t('value.notAvailable')}</span></span>
              {#if c.reason}<br /><span class="small">{c.reason === 'too_small' && c.missing_bytes
                  ? t('candidate.too_small_by', { size: formatBytes(c.missing_bytes) })
                  : candidateReason(c.reason, c.detail)}</span>{/if}
            </span>
          </label>
        {:else}
          <p>{t('vdevAction.noDisks')}</p>
        {/each}
      </fieldset>
    {:else if action !== 'replace'}
      <p class="mono">{vdev.name}</p>
    {/if}

    {#if action === 'offline'}
      <label class="check">
        <input type="checkbox" bind:checked={temporary} onchange={loadPreview} disabled={running} />
        <span>{t('vdevAction.temporary')}</span>
      </label>
    {/if}

    {#if preview}
      <p class="small">{t('action.command')}</p>
      <pre class="mono command">{preview.command}</pre>
      {#if !preview.allowed}
        <p class="critical-text">
          {t('action.notAllowed')}
          {errorText(preview.reason ?? '')}
          {preview.message ?? ''}
        </p>
      {:else if preview.confirm === 'typed'}
        <label class="typed">
          <span>{t('action.typeName', { pool: preview.pool })}</span>
          <input
            type="text"
            bind:value={typedName}
            autocomplete="off"
            autocapitalize="off"
            spellcheck="false"
            disabled={running}
          />
        </label>
      {/if}
    {/if}
    {#if error}
      <div class="result failed" role="alert">
        <StatusIcon level="critical" />
        <div>
          <p>{error.text}</p>
          {#if error.detail}<p class="mono small" lang="en">{error.detail}</p>{/if}
        </div>
      </div>
    {/if}
    <div class="dialog-buttons">
      <button type="button" onclick={() => dialog?.close()} disabled={running}>{t('action.cancel')}</button>
      <button
        type="button"
        class="primary"
        class:danger={action === 'replace'}
        onclick={confirm}
        disabled={running || !preview?.allowed || !typedOk}
        aria-busy={running}
      >
        {running ? t('action.running') : t('action.confirm')}
      </button>
    </div>
  {/if}
</dialog>

<style>
  .menu {
    position: fixed;
    inset: auto;
    width: 18rem;
    max-width: calc(100vw - 1rem);
    margin: 0;
    padding: 0.35rem;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface);
    color: var(--text);
    box-shadow: 0 4px 16px rgb(0 0 0 / 0.25);
  }

  .menu button {
    display: block;
    width: 100%;
    padding: 0.5rem 0.7rem;
    border: none;
    background: none;
    color: var(--text);
    text-align: left;
  }

  .menu button:hover:not(:disabled) {
    background: var(--hover);
  }

  .menu button:disabled {
    opacity: 1;
    color: var(--muted);
    cursor: not-allowed;
  }

  .reason {
    display: block;
  }

  dialog {
    width: min(38rem, calc(100vw - 2rem));
    max-height: calc(100vh - 2rem);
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
  }

  h3 {
    margin: 1rem 0 0.4rem;
    font-size: 1rem;
  }

  dl {
    display: grid;
    grid-template-columns: max-content 1fr;
    gap: 0.25rem 1rem;
    margin: 0;
  }

  dt {
    font-weight: 600;
  }

  dd {
    margin: 0;
    overflow-wrap: anywhere;
  }

  fieldset {
    margin: 1rem 0;
    padding: 0.25rem 0.75rem;
    border: 1px solid var(--border);
    border-radius: 8px;
  }

  .candidate {
    display: flex;
    gap: 0.6rem;
    align-items: flex-start;
    padding: 0.5rem 0;
    cursor: pointer;
  }

  .candidate + .candidate {
    border-top: 1px solid var(--border);
  }

  .candidate input {
    margin-top: 0.35rem;
  }

  .candidate.off {
    color: var(--muted);
    cursor: not-allowed;
  }

  .check {
    display: flex;
    gap: 0.5rem;
    align-items: center;
    margin: 0.75rem 0;
  }

  .typed {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
  }

  .typed input {
    padding: 0.45rem 0.6rem;
    background: var(--bg);
    font-family: ui-monospace, monospace;
  }

  .command {
    margin: 0 0 1rem;
    padding: 0.6rem 0.8rem;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--bg);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }

  .result {
    display: flex;
    gap: 0.5rem;
    align-items: flex-start;
    margin: 0.75rem 0;
    padding: 0.75rem 1rem;
    border: 1px solid var(--border);
    border-left: 4px solid var(--status-good);
    border-radius: 8px;
  }

  .result.warning {
    border-left-color: var(--status-warning);
  }

  .result.failed {
    border-left-color: var(--status-critical);
  }

  .result p {
    margin: 0;
  }

  .dialog-buttons {
    display: flex;
    justify-content: flex-end;
    gap: 0.5rem;
    margin-top: 1.25rem;
  }

  .dialog-buttons button:not(.primary) {
    padding: 0.5rem 0.9rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
  }

  .dialog-buttons button.danger:not(:disabled) {
    background: var(--status-critical);
    color: #fff;
  }

  .mono {
    font-family: ui-monospace, monospace;
    font-size: 0.9em;
    overflow-wrap: anywhere;
  }

  .small {
    font-size: 0.85rem;
  }

  .critical-text {
    color: var(--status-critical-text);
  }
</style>
