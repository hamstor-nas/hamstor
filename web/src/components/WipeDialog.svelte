<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { tick } from 'svelte';
  import { formatBytes } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { looksEmpty, previewWipe, runWipe, signatureText, wipeFailure, wipeReady, type WipePreview } from '../lib/wipe';
  import StatusIcon from './StatusIcon.svelte';

  // Preview from the server with typed confirmation. Can be opened on top of
  // another dialog. onWiped gets the kernel name of the drive.
  let { onWiped }: { onWiped: (device: string) => void } = $props();

  // Without it, a dialog inside another one would share its title ID.
  const uid = $props.id();

  let dialog = $state<HTMLDialogElement | null>(null);
  let heading = $state<HTMLHeadingElement | null>(null);
  let device = $state('');
  let listEmpty = $state(false);
  let preview = $state<WipePreview | null>(null);
  let usbConfirmed = $state(false);
  let typedName = $state('');
  let busy = $state(false);
  let error = $state<{ text: string; detail?: string } | null>(null);
  let request = 0;

  // The confirmation is the same for an empty drive.
  const ready = $derived(wipeReady(preview, typedName, usbConfirmed));

  /**
   * Opens the dialog for a drive: its opaque ID, its kernel name and whether
   * the drive list shows it as empty (wipe.empty).
   */
  export async function show(id: string, name: string, empty = false): Promise<void> {
    const mine = ++request;
    device = name;
    listEmpty = empty;
    preview = null;
    usbConfirmed = false;
    typedName = '';
    error = null;
    dialog?.showModal();
    await tick();
    heading?.focus();
    try {
      const p = await previewWipe(id);
      if (mine === request) preview = p;
    } catch (err) {
      if (mine === request) error = wipeFailure(err);
    }
  }

  async function wipe(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (!preview || busy || !ready) return;
    busy = true;
    error = null;
    try {
      const res = await runWipe(preview.id, usbConfirmed, typedName);
      dialog?.close();
      onWiped(res.device);
    } catch (err) {
      error = wipeFailure(err);
    } finally {
      busy = false;
    }
  }
</script>

<dialog bind:this={dialog} oncancel={(e) => busy && e.preventDefault()} aria-labelledby="{uid}-title">
  <h2 id="{uid}-title" bind:this={heading} tabindex="-1">{t('wipe.title', { device: preview?.device ?? device })}</h2>
  <form onsubmit={wipe} novalidate>
    {#if preview}
      <p>
        <strong class="mono">{preview.device}</strong>
        {preview.model || t('value.notAvailable')} · {formatBytes(preview.size)}
        {#if preview.usb}<span class="usb-badge">{t('create.usbBadge')}</span>{/if}
      </p>
      <p><strong>{t('wipe.dataLoss')}</strong></p>
      {#if looksEmpty(listEmpty, preview)}
        <div class="box" role="note">
          <StatusIcon level="unknown" />
          <p>{t('wipe.alreadyEmpty')}</p>
        </div>
      {/if}
      {#if preview.found.length > 0}
        <p>{t('wipe.removes')}</p>
        <ul>
          {#each preview.found as s, i (i)}
            <li><span class="mono">{s.device}</span>: {signatureText(s)}</li>
          {/each}
        </ul>
      {:else}
        <p>{t('wipe.nothingFound')}</p>
      {/if}
      <div class="box warning" role="note">
        <StatusIcon level="warning" />
        <p>{t('wipe.notSecure')}</p>
      </div>
      <p class="small">{t('wipe.commands')}</p>
      <pre class="mono commands">{preview.commands.join('\n')}</pre>
      {#if preview.usb}
        <label class="check box warning">
          <input type="checkbox" bind:checked={usbConfirmed} disabled={busy} />
          <span>{t('wipe.usbConfirm')}</span>
        </label>
      {/if}
      <label class="typed">
        <span>{t('wipe.typeName', { device: preview.device })}</span>
        <input
          type="text"
          class="mono"
          bind:value={typedName}
          autocomplete="off"
          autocapitalize="off"
          spellcheck="false"
          disabled={busy}
        />
      </label>
    {:else if !error}
      <p class="muted" aria-busy="true">{t('app.loading')}</p>
    {/if}
    {#if error}
      <div class="box critical" role="alert">
        <StatusIcon level="critical" />
        <div>
          <p>{error.text}</p>
          {#if error.detail}<p class="mono small" lang="en">{error.detail}</p>{/if}
        </div>
      </div>
    {/if}
    <div class="dialog-buttons">
      <button type="button" onclick={() => dialog?.close()} disabled={busy}>{t('action.cancel')}</button>
      <button type="submit" class="primary danger" disabled={busy || !ready} aria-busy={busy}>
        {busy ? t('action.running') : t('wipe.submit')}
      </button>
    </div>
  </form>
</dialog>

<style>
  dialog {
    width: min(42rem, calc(100vw - 1rem));
    max-height: calc(100dvh - 1rem);
    padding: 1.5rem;
    border: 1px solid var(--border);
    border-radius: 12px;
    background: var(--surface);
    color: var(--text);
    cursor: default;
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

  ul {
    margin: 0 0 0.75rem;
    padding-left: 1.25rem;
    overflow-wrap: anywhere;
  }

  .box {
    display: flex;
    gap: 0.5rem;
    align-items: flex-start;
    margin: 0.75rem 0;
    padding: 0.6rem 0.9rem;
    border: 1px solid var(--border);
    border-left: 4px solid var(--border);
    border-radius: 8px;
  }

  .box p {
    margin: 0;
  }

  .box.critical {
    border-left-color: var(--status-critical);
    color: var(--status-critical-text);
  }

  .box.warning {
    border-left-color: var(--status-warning);
  }

  .check input {
    margin-top: 0.3rem;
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
