<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { tick } from 'svelte';
  import { datasetFailure, type Failure } from '../lib/datasetText';
  import { t } from '../lib/i18n.svelte';
  import { previewShare, runShare, type SharePreview } from '../lib/shares';
  import StatusIcon from './StatusIcon.svelte';

  // Sets Samba up for hamstor once: shows the file, the line for smb.conf and
  // the commands before anything is written.
  let { onDone, onFailed }: { onDone: () => void; onFailed: () => void } = $props();

  const uid = $props.id();

  let dialog = $state<HTMLDialogElement | null>(null);
  let heading = $state<HTMLHeadingElement | null>(null);
  let preview = $state.raw<SharePreview | null>(null);
  let busy = $state(false);
  let error = $state<Failure | null>(null);
  let request = 0;

  export async function show(): Promise<void> {
    const mine = ++request;
    preview = null;
    error = null;
    dialog?.showModal();
    await tick();
    heading?.focus();
    try {
      const p = await previewShare('setup', {});
      if (mine === request) preview = p;
    } catch (err) {
      if (mine === request) error = datasetFailure(err);
    }
  }

  async function submit(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (!preview || busy) return;
    busy = true;
    error = null;
    try {
      await runShare('setup', {});
      dialog?.close();
      onDone();
    } catch (err) {
      error = datasetFailure(err);
      onFailed();
    } finally {
      busy = false;
    }
  }
</script>

<dialog bind:this={dialog} oncancel={(e) => busy && e.preventDefault()} aria-labelledby="{uid}-title">
  <h2 id="{uid}-title" bind:this={heading} tabindex="-1">{t('share.setup.title')}</h2>
  <form onsubmit={submit}>
    {#if preview}
      <ul>
        <li>{t('share.setup.file')}</li>
        {#if preview.line}
          <li>{t('share.setup.line')} <code>{preview.line.trim()}</code></li>
          <li>{t('share.setup.backup')} <code>{preview.backup}</code></li>
        {/if}
        <li>{t('share.setup.effect')}</li>
        <li>{t('share.setup.restart')}</li>
        <li>{t('share.setup.nmbd')} <code>systemctl disable --now nmbd</code></li>
      </ul>
      <details>
        <summary>{t('share.setup.config')}</summary>
        <pre class="mono commands">{preview.config}</pre>
      </details>
      <p class="small">{t('action.command')}</p>
      <pre class="mono commands">{preview.commands.join('\n')}</pre>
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
        </div>
      </div>
    {/if}
    <div class="dialog-buttons">
      <button type="button" onclick={() => dialog?.close()} disabled={busy}>{t('action.cancel')}</button>
      <button type="submit" class="primary" disabled={busy || !preview} aria-busy={busy}>{busy ? t('action.running') : t('share.setup.submit')}</button>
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

  .small {
    font-size: 0.85rem;
  }

  ul {
    margin: 0 0 0.75rem;
    padding-left: 1.2rem;
  }

  li {
    margin: 0.25rem 0;
    overflow-wrap: anywhere;
  }

  summary {
    margin-bottom: 0.5rem;
    cursor: pointer;
  }

  code {
    font-family: ui-monospace, monospace;
    font-size: 0.9em;
  }

  @media (max-width: 600px) {
    dialog {
      padding: 1rem;
    }
  }
</style>
