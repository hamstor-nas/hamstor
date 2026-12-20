<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script module lang="ts">
  import type { Failure } from '../lib/datasetText';

  export interface TypedAction<P extends { commands: string[] }> {
    title: string;
    /** The full name that has to be typed, and the text that asks for it. */
    name: string;
    typeName: string;
    submit: string;
    /** Asks the server for the preview; a refusal is shown instead. */
    load: () => Promise<P>;
    /** What the action means: the first one stands out. */
    warnings: (preview: P) => string[];
    run: (typed: string) => Promise<void>;
    /** The server refused it. What is shown may be old, so it cannot be tried again. */
    onRefused?: () => void;
    /** A way out of one of the errors. */
    help?: { code: string; label: string; open: () => void };
  }
</script>

<script lang="ts">
  import { tick } from 'svelte';
  import { datasetFailure } from '../lib/datasetText';
  import { t } from '../lib/i18n.svelte';
  import StatusIcon from './StatusIcon.svelte';

  // Runs an action on a dataset or snapshot after its full name was typed. If
  // the server refuses it, the dialog says why.
  const uid = $props.id();

  interface Shown extends Omit<TypedAction<never>, 'load' | 'warnings'> {
    warnings: string[];
    commands: string[] | null;
  }

  let dialog = $state<HTMLDialogElement | null>(null);
  let heading = $state<HTMLHeadingElement | null>(null);
  let action = $state.raw<Shown | null>(null);
  let typedName = $state('');
  let busy = $state(false);
  let error = $state<Failure | null>(null);
  let refused = $state(false);
  let request = 0;

  export async function show<P extends { commands: string[] }>(a: TypedAction<P>): Promise<void> {
    const mine = ++request;
    action = { ...a, warnings: [], commands: null };
    typedName = '';
    error = null;
    refused = false;
    dialog?.showModal();
    await tick();
    heading?.focus();
    try {
      const preview = await a.load();
      if (mine === request) action = { ...a, warnings: a.warnings(preview), commands: preview.commands };
    } catch (err) {
      if (mine === request) error = datasetFailure(err);
    }
  }

  async function submit(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (!action?.commands || busy || refused || typedName !== action.name) return;
    busy = true;
    error = null;
    try {
      await action.run(typedName);
      dialog?.close();
    } catch (err) {
      error = datasetFailure(err);
      if (action.onRefused && error.code !== 'network') {
        refused = true;
        action.onRefused();
      }
    } finally {
      busy = false;
    }
  }
</script>

<dialog bind:this={dialog} oncancel={(e) => busy && e.preventDefault()} aria-labelledby="{uid}-title">
  <h2 id="{uid}-title" bind:this={heading} tabindex="-1">{action?.title}</h2>
  <form onsubmit={submit} novalidate>
    {#if action?.commands}
      {#each action.warnings as text, i (i)}
        <p>{#if i === 0}<strong>{text}</strong>{:else}{text}{/if}</p>
      {/each}
      <p class="small">{t('action.command')}</p>
      <pre class="mono commands">{action.commands.join('\n')}</pre>
      <label class="typed">
        <span>{action.typeName}</span>
        <input
          type="text"
          class="mono"
          bind:value={typedName}
          autocomplete="off"
          autocapitalize="off"
          spellcheck="false"
          disabled={busy || refused}
        />
      </label>
    {:else if !error}
      <p class="muted" aria-busy="true">{t('app.loading')}</p>
    {/if}
    {#if error}
      <div class="box" role="alert">
        <StatusIcon level="critical" />
        <div>
          <p>{error.text}</p>
          {#if error.detail}<p class="mono small" lang="en">{error.detail}</p>{/if}
          {#if error.applied}<p class="small">{error.applied}</p>{/if}
          {#if refused}<p class="small">{t('snapshot.refusedHint')}</p>{/if}
          {#if action?.help && action.help.code === error.code}
            <button
              type="button"
              class="help"
              onclick={() => {
                dialog?.close();
                action?.help?.open();
              }}>{action.help.label}</button
            >
          {/if}
        </div>
      </div>
    {/if}
    <div class="dialog-buttons">
      <button type="button" onclick={() => dialog?.close()} disabled={busy}>{t('action.cancel')}</button>
      <button type="submit" class="primary danger" disabled={busy || refused || !action?.commands || typedName !== action.name} aria-busy={busy}>
        {busy ? t('action.running') : action?.submit}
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

  .help {
    margin-top: 0.5rem;
    padding: 0.35rem 0.75rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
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

  .typed {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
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

  .dialog-buttons button.danger:not(:disabled) {
    background: var(--status-critical);
    color: #fff;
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

  @media (max-width: 600px) {
    dialog {
      padding: 1rem;
    }
  }
</style>
