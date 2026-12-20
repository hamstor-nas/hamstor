<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script module lang="ts">
  export interface ConfirmAction {
    title: string;
    texts: string[];
    /** Names the action is about; a long list is shortened. */
    names?: string[];
    /** What else to know, after the names. */
    notes?: string[];
    submit: string;
    danger?: boolean;
    run: () => Promise<void>;
  }
</script>

<script lang="ts">
  import { tick } from 'svelte';
  import { datasetFailure, type Failure } from '../lib/datasetText';
  import { formatNumber } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import StatusIcon from './StatusIcon.svelte';

  // Asks once before an action (typed confirmation: TypedConfirmDialog).
  const uid = $props.id();
  const firstNames = 10;

  let dialog = $state<HTMLDialogElement | null>(null);
  let heading = $state<HTMLHeadingElement | null>(null);
  let action = $state.raw<ConfirmAction | null>(null);
  let all = $state(false);
  let busy = $state(false);
  let error = $state<Failure | null>(null);

  const names = $derived(action?.names ?? []);

  export async function show(a: ConfirmAction): Promise<void> {
    action = a;
    all = false;
    error = null;
    dialog?.showModal();
    await tick();
    heading?.focus();
  }

  async function submit(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (!action || busy) return;
    busy = true;
    error = null;
    try {
      await action.run();
      dialog?.close();
    } catch (err) {
      error = datasetFailure(err);
    } finally {
      busy = false;
    }
  }
</script>

<dialog bind:this={dialog} oncancel={(e) => busy && e.preventDefault()} aria-labelledby="{uid}-title">
  <h2 id="{uid}-title" bind:this={heading} tabindex="-1">{action?.title}</h2>
  <form onsubmit={submit}>
    {#each action?.texts ?? [] as text, i (i)}<p>{text}</p>{/each}
    {#if names.length > 0}
      <ul class="names">
        {#each all ? names : names.slice(0, firstNames) as n (n)}<li>{n}</li>{/each}
      </ul>
      {#if !all && names.length > firstNames}
        <button type="button" class="more" onclick={() => (all = true)}>{t('snapshot.showAll', { count: formatNumber(names.length) })}</button>
      {/if}
    {/if}
    {#each action?.notes ?? [] as text, i (i)}<p class="small muted">{text}</p>{/each}
    {#if error}
      <div class="box" role="alert">
        <StatusIcon level="critical" />
        <div>
          <p>{error.text}</p>
          {#if error.detail}<p class="small" lang="en">{error.detail}</p>{/if}
        </div>
      </div>
    {/if}
    <div class="dialog-buttons">
      <button type="button" onclick={() => dialog?.close()} disabled={busy}>{t('action.cancel')}</button>
      <button type="submit" class="primary" class:danger={action?.danger} disabled={busy} aria-busy={busy}>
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

  .names {
    max-height: 14rem;
    margin: 0 0 0.5rem;
    padding: 0.6rem 0.8rem 0.6rem 1.6rem;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--bg);
    font-family: ui-monospace, monospace;
    font-size: 0.85rem;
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
    margin: 0;
  }

  .dialog-buttons {
    display: flex;
    flex-wrap: wrap;
    justify-content: flex-end;
    gap: 0.5rem;
    margin-top: 1rem;
  }

  .dialog-buttons button:not(.primary),
  .more {
    padding: 0.5rem 0.9rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
  }

  .dialog-buttons .danger:not(:disabled) {
    background: var(--status-critical);
    color: #fff;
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
