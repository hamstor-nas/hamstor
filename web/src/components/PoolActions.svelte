<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { ApiError } from '../lib/api';
  import { flash } from '../lib/flash.svelte';
  import { t, type MessageKey } from '../lib/i18n.svelte';
  import {
    actionEnabled,
    fetchPreview,
    knownActionErrors,
    poolActions,
    runAction,
    type ActionInfo,
    type PoolAction,
  } from '../lib/poolActions';
  import type { Pool } from '../lib/pools';
  import { links, navigate } from '../lib/router.svelte';
  import StatusIcon from './StatusIcon.svelte';

  // stale: the pool state shown is old (reading fails); no actions then.
  let { pool, stale }: { pool: Pool; stale: boolean } = $props();

  let dialog = $state<HTMLDialogElement | null>(null);
  // The action whose preview is loading, whose dialog is open or that runs.
  let busy = $state<PoolAction | null>(null);
  let running = $state(false);
  let preview = $state<ActionInfo | null>(null);
  let result = $state<{ ok: boolean; text: string; detail?: string } | null>(null);
  // The typed pool name for "typed" confirmations.
  let typedName = $state('');
  // Whether export is possible for this pool (protected pools are not);
  // loaded once per pool, the server checks again.
  let exportInfo = $state<ActionInfo | null>(null);
  let exportInfoError = $state(false);

  $effect(() => {
    const name = pool.name;
    exportInfo = null;
    exportInfoError = false;
    fetchPreview(name, 'export')
      .then((info) => {
        if (info.pool === pool.name) exportInfo = info;
      })
      .catch(() => {
        exportInfoError = true;
      });
  });

  const typedOk = $derived(preview?.confirm !== 'typed' || typedName === preview.pool);

  function reasonText(info: ActionInfo): string {
    const text = info.reason ? errorText(info.reason) : '';
    return info.message ? `${text} (${info.message})` : text;
  }

  function label(a: PoolAction): string {
    if (a === 'scrub-start' && pool.scan.state === 'scanning' && pool.scan.function === 'scrub' && pool.scan.paused) {
      return t('action.scrub-resume');
    }
    return t(`action.${a}`);
  }

  function errorText(code: string): string {
    return (knownActionErrors as readonly string[]).includes(code)
      ? t(`action.error.${code}` as MessageKey)
      : t('action.error.generic');
  }

  function failure(err: unknown): { ok: false; text: string; detail?: string } {
    if (err instanceof ApiError) return { ok: false, text: errorText(err.code), detail: err.detail };
    return { ok: false, text: t('action.error.network') };
  }

  async function open(a: PoolAction): Promise<void> {
    if (busy) return;
    busy = a;
    result = null;
    preview = null;
    typedName = '';
    try {
      preview = await fetchPreview(pool.name, a);
      dialog?.showModal();
    } catch (err) {
      result = failure(err);
      busy = null;
    }
  }

  function close(): void {
    if (running) return;
    dialog?.close();
  }

  // Closing by Escape or the cancel button ends the action.
  function onClose(): void {
    if (!running) {
      busy = null;
      preview = null;
    }
  }

  async function confirm(): Promise<void> {
    if (!preview || running || !typedOk) return;
    const a = preview.action;
    const name = pool.name;
    running = true;
    try {
      await runAction(name, a, preview.confirm === 'typed' ? typedName : undefined);
      if (a === 'export') {
        // The pool is gone; leave its page.
        flash.set(t('action.success.export', { pool: name }));
        running = false;
        dialog?.close();
        navigate(links.pools);
        return;
      }
      result = { ok: true, text: t(`action.success.${a}`, { pool: name }) };
    } catch (err) {
      result = failure(err);
    } finally {
      running = false;
      dialog?.close();
    }
  }
</script>

<section class="card actions">
  <h2>{t('actions.title')}</h2>
  <div class="buttons">
    {#each poolActions as a (a)}
      <button type="button" disabled={stale || busy !== null || !actionEnabled(pool, a)} onclick={() => open(a)}>
        {label(a)}
      </button>
    {/each}
  </div>
  <div class="buttons export">
    <button
      type="button"
      class="danger"
      disabled={stale || busy !== null || !exportInfo?.allowed}
      onclick={() => open('export')}
    >
      {t('action.export')}
    </button>
    {#if exportInfo && !exportInfo.allowed}
      <span class="muted small">{reasonText(exportInfo)}</span>
    {:else if exportInfoError}
      <span class="muted small">{t('actions.exportUnknown')}</span>
    {/if}
  </div>
  {#if stale}
    <p class="muted small">{t('actions.stale')}</p>
  {:else if pool.read_only}
    <p class="muted small">{t('actions.readOnly')}</p>
  {/if}
  {#if result}
    <div class="result" class:failed={!result.ok} role="status">
      <StatusIcon level={result.ok ? 'good' : 'critical'} />
      <div>
        <p>{result.text}</p>
        {#if result.detail}<p class="mono small" lang="en">{result.detail}</p>{/if}
      </div>
    </div>
  {/if}
</section>

<dialog bind:this={dialog} onclose={onClose} oncancel={(e) => running && e.preventDefault()} aria-labelledby="action-title">
  {#if preview}
    <h2 id="action-title">{t('action.confirmTitle', { action: label(preview.action), pool: preview.pool })}</h2>
    <p>{t(`action.explain.${preview.action}`)}</p>
    {#if preview.shares?.length}<p><strong>{t('action.export.shares', { names: preview.shares.join(', ') })}</strong></p>{/if}
    <p class="small">{t('action.command')}</p>
    <pre class="mono command">{preview.command}</pre>
    {#if !preview.allowed}
      <p class="critical-text">
        {t('action.notAllowed')}
        {reasonText(preview)}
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
    <div class="dialog-buttons">
      <button type="button" onclick={close} disabled={running}>{t('action.cancel')}</button>
      <button
        type="button"
        class="primary"
        class:danger={preview.confirm === 'typed'}
        onclick={confirm}
        disabled={running || !preview.allowed || !typedOk}
        aria-busy={running}
      >
        {running ? t('action.running') : t('action.confirm')}
      </button>
    </div>
  {/if}
</dialog>

<style>
  .actions {
    padding: 1.25rem;
    margin-bottom: 1rem;
  }

  h2 {
    margin: 0 0 0.75rem;
    font-size: 1.1rem;
  }

  .buttons {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem;
  }

  .buttons button,
  .dialog-buttons button:not(.primary) {
    padding: 0.5rem 0.9rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
  }

  .buttons button:disabled {
    cursor: not-allowed;
  }

  .buttons.export {
    align-items: center;
    margin-top: 0.75rem;
    padding-top: 0.75rem;
    border-top: 1px solid var(--border);
  }

  .buttons button.danger:not(:disabled) {
    border-color: var(--status-critical);
    color: var(--status-critical-text);
  }

  .dialog-buttons button.primary.danger:not(:disabled) {
    background: var(--status-critical);
    border-color: var(--status-critical);
  }

  .typed {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    margin-top: 0.5rem;
  }

  .typed input {
    font-family: ui-monospace, monospace;
    padding: 0.45rem 0.6rem;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--bg);
    color: var(--text);
  }

  .result {
    display: flex;
    gap: 0.5rem;
    align-items: flex-start;
    margin-top: 1rem;
    padding: 0.75rem 1rem;
    border: 1px solid var(--border);
    border-left: 4px solid var(--status-good);
    border-radius: 8px;
  }

  .result.failed {
    border-left-color: var(--status-critical);
  }

  .result p {
    margin: 0;
  }

  .result p + p {
    margin-top: 0.25rem;
  }

  dialog {
    width: min(36rem, calc(100vw - 2rem));
    padding: 1.5rem;
    border: 1px solid var(--border);
    border-radius: 12px;
    background: var(--surface);
    color: var(--text);
  }

  dialog::backdrop {
    background: rgb(0 0 0 / 0.5);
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

  .dialog-buttons {
    display: flex;
    justify-content: flex-end;
    gap: 0.5rem;
    margin-top: 1.25rem;
  }

  .mono {
    font-family: ui-monospace, monospace;
    font-size: 0.9em;
  }

  .muted {
    color: var(--muted);
  }

  .small {
    font-size: 0.85rem;
  }

  .critical-text {
    color: var(--status-critical-text);
  }
</style>
