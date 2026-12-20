<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { tick } from 'svelte';
  import { datasetFailure, type Failure } from '../lib/datasetText';
  import { t } from '../lib/i18n.svelte';
  import { previewSnapshot, runSnapshot, shortName, snapshotNameProblem, type SnapshotPreview } from '../lib/snapshots';
  import StatusIcon from './StatusIcon.svelte';

  // Creates a snapshot of one file system. The server suggests the name and
  // gives the command; both follow what is entered.
  let { datasets, existing, onDone }: { datasets: string[]; existing: string[]; onDone: (text: () => string, warning?: string) => void } = $props();

  const uid = $props.id();
  const typingPause = 250; // ms without a key before the server is asked

  let dialog = $state<HTMLDialogElement | null>(null);
  let heading = $state<HTMLHeadingElement | null>(null);
  let dataset = $state('');
  let name = $state('');
  let preview = $state<SnapshotPreview | null>(null);
  let busy = $state(false);
  let error = $state<Failure | null>(null);
  let request = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const problem = $derived(snapshotNameProblem(dataset, name, existing));
  const ready = $derived(!problem && preview?.snapshot === `${dataset}@${name}`);

  export async function show(of: string): Promise<void> {
    dataset = datasets.includes(of) ? of : (datasets[0] ?? '');
    name = '';
    dialog?.showModal();
    void load();
    await tick();
    heading?.focus();
  }

  /** Loads the preview; without a name, it brings a suggestion. */
  async function load(): Promise<void> {
    clearTimeout(timer);
    const mine = ++request;
    preview = null;
    error = null;
    if (name !== '' && problem) return;
    try {
      const p = await previewSnapshot('create', { dataset, name: name || undefined });
      if (mine !== request) return;
      name = shortName(p.snapshot);
      preview = p;
    } catch (err) {
      if (mine === request) error = datasetFailure(err);
    }
  }

  function typed(): void {
    request++; // an answer on its way is for the old name
    preview = null;
    error = null;
    clearTimeout(timer);
    if (!problem) timer = setTimeout(load, typingPause);
  }

  async function create(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (!ready || busy) return;
    busy = true;
    error = null;
    try {
      const res = await runSnapshot('create', { dataset, name });
      dialog?.close();
      onDone(() => t('snapshot.create.done', { name: res.snapshot }), res.warning);
    } catch (err) {
      error = datasetFailure(err);
    } finally {
      busy = false;
    }
  }
</script>

<dialog bind:this={dialog} oncancel={(e) => busy && e.preventDefault()} aria-labelledby="{uid}-title">
  <h2 id="{uid}-title" bind:this={heading} tabindex="-1">{t('snapshot.create.title')}</h2>
  <form onsubmit={create} novalidate>
    <label class="field">
      <span>{t('snapshot.dataset')}</span>
      {#if datasets.length > 1}
        <select bind:value={dataset} onchange={load} disabled={busy}>
          {#each datasets as d (d)}<option value={d}>{d}</option>{/each}
        </select>
      {:else}
        <strong class="mono">{dataset}</strong>
      {/if}
    </label>
    <label class="field">
      <span>{t('snapshot.name')}</span>
      <input
        type="text"
        class="mono"
        bind:value={name}
        oninput={typed}
        maxlength="255"
        autocomplete="off"
        autocapitalize="off"
        spellcheck="false"
        disabled={busy}
        aria-invalid={!!problem && (name !== '' || !!error)}
        aria-describedby="{uid}-note"
      />
    </label>
    <p id="{uid}-note" class="small" class:muted={!problem || name === ''} class:critical-text={!!problem && name !== ''}>
      {problem ? t(`snapshot.nameProblem.${problem}`) : t('snapshot.create.hint')}
    </p>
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
        {busy ? t('action.running') : t('snapshot.create.submit')}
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
    margin-bottom: 0.5rem;
    overflow-wrap: anywhere;
  }

  .field select {
    min-width: 0;
    padding: 0.4rem 0.5rem;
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

  .box p {
    margin: 0;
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
