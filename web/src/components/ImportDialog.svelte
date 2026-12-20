<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { ApiError } from '../lib/api';
  import { formatDateTime } from '../lib/format';
  import { t, type MessageKey } from '../lib/i18n.svelte';
  import { knownActionErrors } from '../lib/poolActions';
  import {
    fetchImportPreview,
    runImport,
    scanImportable,
    type ImportablePool,
    type ImportInfo,
    type ImportScan,
  } from '../lib/poolImport';
  import HealthBadge from './HealthBadge.svelte';

  // onImported: called with the success text after an import.
  let { onImported }: { onImported: (text: string) => void } = $props();

  let dialog = $state<HTMLDialogElement | null>(null);
  let scanning = $state(false);
  let scan = $state<ImportScan | null>(null);
  let selected = $state<string | null>(null); // GUID
  let readOnly = $state(false);
  let force = $state(false);
  let preview = $state<ImportInfo | null>(null);
  let typedName = $state('');
  let running = $state(false);
  let error = $state<{ text: string; detail?: string } | null>(null);

  const pool = $derived<ImportablePool | undefined>(scan?.pools.find((p) => p.guid === selected));
  const typedOk = $derived(preview?.confirm !== 'typed' || typedName === preview.pool);

  function errorText(code: string): string {
    return (knownActionErrors as readonly string[]).includes(code)
      ? t(`action.error.${code}` as MessageKey)
      : t('action.error.generic');
  }

  function failure(err: unknown): { text: string; detail?: string } {
    if (err instanceof ApiError) return { text: errorText(err.code), detail: err.detail };
    return { text: t('action.error.network') };
  }

  /** Opens the dialog; nothing is scanned until the user asks. */
  export function show(): void {
    scan = null;
    selected = null;
    preview = null;
    error = null;
    readOnly = false;
    force = false;
    typedName = '';
    dialog?.showModal();
  }

  async function doScan(): Promise<void> {
    if (scanning) return;
    scanning = true;
    error = null;
    preview = null;
    try {
      scan = await scanImportable();
      if (!scan.pools.some((p) => p.guid === selected)) selected = null;
    } catch (err) {
      error = failure(err);
    } finally {
      scanning = false;
    }
  }

  function choose(p: ImportablePool): void {
    selected = p.guid;
    force = false;
    preview = null;
    error = null;
  }

  async function next(): Promise<void> {
    if (!pool) return;
    error = null;
    typedName = '';
    try {
      preview = await fetchImportPreview(pool.guid, { readOnly, force });
    } catch (err) {
      error = failure(err);
    }
  }

  async function confirm(): Promise<void> {
    if (!preview || running || !typedOk) return;
    running = true;
    error = null;
    const o = { readOnly: preview.read_only, force: preview.force };
    try {
      const res = await runImport(preview.guid, o, preview.confirm === 'typed' ? typedName : undefined);
      running = false;
      dialog?.close();
      onImported(t(o.readOnly ? 'import.successReadOnly' : 'import.success', { pool: res.pool }));
    } catch (err) {
      error = failure(err);
    } finally {
      running = false;
    }
  }

  function close(): void {
    if (!running) dialog?.close();
  }

  function notes(p: ImportablePool): string[] {
    const n: string[] = [];
    if (p.other_system) n.push(t('import.note.otherSystem'));
    if (p.missing_devices) n.push(t('import.note.missingDevices'));
    if (p.name_conflict) n.push(t('import.note.nameConflict'));
    if (!p.importable) n.push(t('import.note.notImportable'));
    return n;
  }
</script>

<dialog
  bind:this={dialog}
  oncancel={(e) => running && e.preventDefault()}
  aria-labelledby="import-title"
  class="import"
>
  <h2 id="import-title">{t('import.title')}</h2>

  {#if !preview}
    <p class="small">{t('import.intro')}</p>
    <div class="row">
      <button type="button" onclick={doScan} disabled={scanning} aria-busy={scanning}>
        {scanning ? t('import.scanning') : scan ? t('import.rescan') : t('import.scan')}
      </button>
      {#if scan}
        <span class="muted small">{t('import.scannedAt', { time: formatDateTime(scan.scanned_at) })}</span>
      {/if}
    </div>

    {#if scan}
      <ul class="paths small">
        {#each scan.paths as sp (sp.path)}
          <li>
            <span class="mono">{sp.path}</span>
            {#if sp.error}
              <span class="critical-text">{t(`import.pathError.${sp.error}`)}</span>
              {#if sp.message}<span class="mono muted" lang="en">{sp.message}</span>{/if}
            {/if}
          </li>
        {/each}
      </ul>

      {#if scan.pools.length === 0}
        <p>{t('import.none')}</p>
      {:else}
        <fieldset class="pools">
          <legend>{t('import.choose')}</legend>
          {#each scan.pools as p (p.guid)}
            <label class="pool" class:disabled={!p.importable || p.name_conflict}>
              <input
                type="radio"
                name="import-pool"
                value={p.guid}
                checked={selected === p.guid}
                disabled={!p.importable || p.name_conflict}
                onchange={() => choose(p)}
              />
              <span class="pool-body">
                <span class="pool-head">
                  <strong>{p.name}</strong>
                  <HealthBadge health={p.state} />
                </span>
                <span class="mono small muted">GUID {p.guid}</span>
                {#each notes(p) as note (note)}
                  <span class="small warning-text">{note}</span>
                {/each}
                {#if p.status}
                  <span class="small muted" lang="en">{p.status}</span>
                {/if}
              </span>
            </label>
          {/each}
        </fieldset>
      {/if}

      {#if pool}
        <div class="options">
          <label class="check">
            <input type="checkbox" bind:checked={readOnly} />
            <span>{t('import.readOnly')}</span>
          </label>
          {#if readOnly}
            <p class="small muted note">{t('import.readOnlyNote')}</p>
          {/if}
          {#if pool.needs_force}
            <label class="check">
              <input type="checkbox" bind:checked={force} />
              <span>{t('import.force')}</span>
            </label>
            <p class="small warning-text note">{t('import.forceNote')}</p>
          {/if}
        </div>
      {/if}
    {/if}
  {:else}
    <p>{t('import.confirmText', { pool: preview.pool })}</p>
    {#if preview.read_only}<p class="small muted">{t('import.readOnlyNote')}</p>{/if}
    {#if preview.force}<p class="small warning-text">{t('import.forceNote')}</p>{/if}
    <p class="small">{t('action.command')}</p>
    <pre class="mono command">{preview.command}</pre>
    {#if !preview.allowed}
      <p class="critical-text">{t('action.notAllowed')} {preview.reason ? errorText(preview.reason) : ''}</p>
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
    <div class="error" role="alert">
      <p>{error.text}</p>
      {#if error.detail}<p class="mono small" lang="en">{error.detail}</p>{/if}
    </div>
  {/if}

  <div class="dialog-buttons">
    {#if preview}
      <button type="button" onclick={() => (preview = null)} disabled={running}>{t('import.back')}</button>
    {/if}
    <button type="button" onclick={close} disabled={running}>{t('action.cancel')}</button>
    {#if preview}
      <button
        type="button"
        class="primary"
        class:danger={preview.force}
        onclick={confirm}
        disabled={running || !preview.allowed || !typedOk}
        aria-busy={running}
      >
        {running ? t('action.running') : t('import.confirm')}
      </button>
    {:else}
      <button type="button" class="primary" onclick={next} disabled={!pool || scanning}>{t('import.next')}</button>
    {/if}
  </div>
</dialog>

<style>
  dialog {
    width: min(40rem, calc(100vw - 2rem));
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

  .row {
    display: flex;
    align-items: center;
    gap: 0.75rem;
    flex-wrap: wrap;
  }

  button:not(.primary) {
    padding: 0.5rem 0.9rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
  }

  .paths {
    list-style: none;
    padding: 0;
    margin: 0.75rem 0;
  }

  .paths li {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem;
  }

  .pools {
    border: 1px solid var(--border);
    border-radius: 8px;
    padding: 0.5rem 0.75rem;
    margin: 0.75rem 0;
  }

  .pools legend {
    padding: 0 0.25rem;
    font-size: 0.9rem;
  }

  .pool {
    display: flex;
    gap: 0.6rem;
    align-items: flex-start;
    padding: 0.5rem 0;
    cursor: pointer;
  }

  .pool + .pool {
    border-top: 1px solid var(--border);
  }

  .pool.disabled {
    cursor: not-allowed;
    opacity: 0.75;
  }

  .pool input {
    margin-top: 0.3rem;
  }

  .pool-body {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .pool-head {
    display: flex;
    gap: 0.6rem;
    align-items: center;
    flex-wrap: wrap;
  }

  .options {
    margin: 0.5rem 0;
  }

  .check {
    display: flex;
    gap: 0.5rem;
    align-items: center;
    margin-top: 0.5rem;
  }

  .note {
    margin: 0.25rem 0 0 1.6rem;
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

  .typed {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
  }

  .typed input {
    font-family: ui-monospace, monospace;
    padding: 0.45rem 0.6rem;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--bg);
    color: var(--text);
  }

  .error {
    margin-top: 1rem;
    padding: 0.6rem 0.9rem;
    border: 1px solid var(--border);
    border-left: 4px solid var(--status-critical);
    border-radius: 8px;
  }

  .error p {
    margin: 0;
  }

  .dialog-buttons {
    display: flex;
    justify-content: flex-end;
    gap: 0.5rem;
    margin-top: 1.25rem;
  }

  .dialog-buttons button.primary.danger:not(:disabled) {
    background: var(--status-critical);
    border-color: var(--status-critical);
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

  .warning-text {
    font-weight: 500;
  }
</style>
