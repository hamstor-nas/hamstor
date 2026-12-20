<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { tick } from 'svelte';
  import { ApiError } from '../lib/api';
  import { candidateReason } from '../lib/candidates';
  import { formatBytes } from '../lib/format';
  import { t, type MessageKey } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { knownActionErrors } from '../lib/poolActions';
  import {
    fetchCreateCandidates,
    missingFeature,
    mountpointProblem,
    nameProblem,
    previewCreate,
    runCreate,
    sizesRefused,
    sortDisks,
    trimReason,
    type CreateCandidates,
    type CreateOptions,
    type CreatePreview,
    type LayoutName,
  } from '../lib/poolCreate';
  import { warningText } from '../lib/poolCreateText';
  import StatusIcon from './StatusIcon.svelte';
  import WipeDialog from './WipeDialog.svelte';

  // Two steps: the form, then the preview from the server with the typed
  // confirmation. onCreated gets the success text and zpool's warning.
  let { onCreated }: { onCreated: (text: string, warning?: string) => void } = $props();

  const defaults: CreateOptions = { ashift: 12, compression: 'lz4', autotrim: '', mountpoint: '', compatibility: '' };

  let dialog = $state<HTMLDialogElement | null>(null);
  let heading = $state<HTMLHeadingElement | null>(null);
  let nameInput = $state<HTMLInputElement | null>(null);
  let wipeDialog = $state<WipeDialog | null>(null);
  let list = $state<CreateCandidates | null>(null);
  let name = $state('');
  let nameTouched = $state(false);
  let layout = $state<LayoutName>('mirror');
  let selected = $state<string[]>([]);
  let options = $state<CreateOptions>({ ...defaults });
  let usbConfirmed = $state(false);
  let preview = $state<CreatePreview | null>(null);
  let typedName = $state('');
  let busy = $state(false);
  let error = $state<{ text: string; detail?: string; note?: string } | null>(null);

  const disks = $derived(sortDisks(list?.disks ?? []));
  const chosen = $derived(disks.filter((d) => d.available && selected.includes(d.id)));
  const minDisks = $derived(list?.layouts.find((l) => l.name === layout)?.min_disks ?? 1);
  const usb = $derived(chosen.some((d) => d.usb));
  const trim = $derived(trimReason(chosen));
  const badName = $derived(nameProblem(name, (live.pools?.pools ?? []).map((p) => p.name)));
  const mountpoint = $derived(options.mountpoint || `/${name}`);
  const badMount = $derived(badName ? null : mountpointProblem(mountpoint));

  /** The first thing that is missing before the preview, or null. */
  const missing = $derived.by(() => {
    if (badName) return t(`create.nameProblem.${badName}`);
    if (chosen.length < minDisks) return t('create.needDisks', { min: minDisks, count: chosen.length });
    if (usb && !usbConfirmed) return t('create.needUsb');
    if (badMount) return t(`create.mountProblem.${badMount}`, { path: mountpoint, name });
    return null;
  });

  function failure(err: unknown): { text: string; detail?: string; note?: string } {
    if (!(err instanceof ApiError)) return { text: t('action.error.network') };
    const text = (knownActionErrors as readonly string[]).includes(err.code)
      ? t(`action.error.${err.code}` as MessageKey)
      : t('action.error.generic');
    if (err.code === 'device_not_eligible') {
      return { text: `${text} ${err.device ?? ''}: ${candidateReason(err.detail ?? '')}` };
    }
    const late = err.code === 'zfs_action_failed' || err.code === 'zfs_action_timeout';
    return { text, detail: err.detail, note: late ? t('create.failedNote') : undefined };
  }

  /** Opens the dialog with an empty form and reads the disks. */
  export async function show(): Promise<void> {
    name = '';
    nameTouched = false;
    layout = 'mirror';
    selected = [];
    options = { ...defaults };
    usbConfirmed = false;
    preview = null;
    dialog?.showModal();
    void loadDisks();
    await tick();
    nameInput?.focus();
  }

  async function loadDisks(): Promise<void> {
    list = null;
    error = null;
    try {
      list = await fetchCreateCandidates();
      const free = list.disks.filter((d) => d.available).map((d) => d.id);
      selected = selected.filter((id) => free.includes(id));
    } catch (err) {
      error = failure(err);
    }
  }

  /** Reads the disks again after one was wiped; the form stays as it is. */
  async function wiped(device: string): Promise<void> {
    try {
      const fresh = await fetchCreateCandidates();
      const free = fresh.disks.filter((d) => d.available).map((d) => d.id);
      selected = selected.filter((id) => free.includes(id));
      list = fresh;
    } catch (err) {
      error = failure(err);
    }
    await tick();
    document.getElementById(`create-disk-${device}`)?.focus(); // its button is gone
  }

  /** The buttons change with the step, so the focus has to move along. */
  async function focusHeading(): Promise<void> {
    await tick();
    heading?.focus();
  }

  async function next(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    nameTouched = true;
    if (missing || busy || !list) return;
    busy = true;
    error = null;
    typedName = '';
    try {
      preview = await previewCreate({
        name,
        layout,
        devices: chosen.map((d) => d.id),
        options: $state.snapshot(options),
        usb_confirmed: usb && usbConfirmed,
      });
      await focusHeading();
    } catch (err) {
      error = failure(err);
    } finally {
      busy = false;
    }
  }

  async function create(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (!preview || busy || typedName !== preview.pool || sizesRefused(preview)) return;
    busy = true;
    error = null;
    const pool = preview.pool;
    try {
      const res = await runCreate(preview, usbConfirmed, typedName);
      dialog?.close();
      onCreated(t(res.warning ? 'create.successWarning' : 'create.success', { pool }), res.warning);
    } catch (err) {
      error = failure(err);
    } finally {
      busy = false;
    }
  }

  async function back(): Promise<void> {
    preview = null;
    await loadDisks(); // the disks may have changed, e.g. after a failure
    await focusHeading();
  }
</script>

<dialog bind:this={dialog} oncancel={(e) => busy && e.preventDefault()} aria-labelledby="create-title">
  <h2 id="create-title" bind:this={heading} tabindex="-1">
    {preview ? t('create.confirmTitle', { pool: preview.pool }) : t('create.title')}
  </h2>

  {#if !preview}
    <form onsubmit={next} novalidate>
      <label class="field">
        <span>{t('create.name')}</span>
        <input
          type="text"
          class="mono"
          bind:this={nameInput}
          bind:value={name}
          onblur={() => (nameTouched = name !== '')}
          maxlength="80"
          autocomplete="off"
          autocapitalize="off"
          spellcheck="false"
          aria-invalid={(nameTouched || name !== '') && !!badName}
          aria-describedby="create-name-note"
        />
      </label>
      <p id="create-name-note" class="small critical-text" aria-live="polite">
        {(nameTouched || name !== '') && badName ? t(`create.nameProblem.${badName}`) : ''}
      </p>

      <label class="field">
        <span>{t('create.layout')}</span>
        <select bind:value={layout} aria-describedby="create-layout-note">
          {#each list?.layouts ?? [] as l (l.name)}
            <option value={l.name}>{t(`create.layout.${l.name}`)}</option>
          {/each}
        </select>
      </label>
      <p id="create-layout-note" class="small muted">{t(`create.layoutNote.${layout}`)}</p>
      {#if layout === 'stripe'}
        <div class="box critical" role="note">
          <StatusIcon level="critical" />
          <p>{t('create.warning.no_redundancy')}</p>
        </div>
      {/if}

      <h3 id="create-disks">{t('create.disks')}</h3>
      {#if !list}
        {#if !error}<p class="muted" aria-busy="true">{t('app.loading')}</p>{/if}
      {:else if disks.length === 0}
        <p>{t('create.noDisks')}</p>
      {:else}
        {#if !disks.some((d) => d.available)}<p>{t('create.noneAvailable')}</p>{/if}
        <table aria-labelledby="create-disks">
          <thead>
            <tr>
              <th><span class="visually-hidden">{t('create.select')}</span></th>
              <th>{t('drive.device')}</th>
              <th>{t('drive.model')}</th>
              <th class="numeric">{t('drive.size')}</th>
              <th>{t('drive.type')}</th>
            </tr>
          </thead>
          <tbody>
            {#each disks as d (d.device)}
              <tr class:off={!d.available}>
                <td>
                  <input
                    type="checkbox"
                    id="create-disk-{d.device}"
                    value={d.id}
                    bind:group={selected}
                    disabled={!d.available}
                    aria-label={t('create.selectDisk', {
                      device: d.device,
                      model: d.model || t('value.notAvailable'),
                      size: formatBytes(d.size),
                    })}
                    aria-describedby={d.available ? undefined : `create-reason-${d.device}`}
                  />
                </td>
                <td><label class="mono" for="create-disk-{d.device}">{d.device}</label></td>
                <td class="model">
                  <label for="create-disk-{d.device}">{d.model || t('value.notAvailable')}</label>
                  {#if !d.available}
                    <span class="small reason" id="create-reason-{d.device}">
                      {candidateReason(d.reason ?? '', d.detail)}
                    </span>
                    {#if d.wipeable}
                      <button
                        type="button"
                        class="wipe"
                        onclick={() => wipeDialog?.show(d.id, d.device)}
                        aria-label={t('wipe.openFor', { device: d.device })}
                      >
                        {t('wipe.open')}
                      </button>
                    {/if}
                  {/if}
                </td>
                <td class="numeric">{formatBytes(d.size)}</td>
                <td>
                  {t(`drive.type.${d.type}`)}{#if d.usb}<span class="usb-badge">{t('create.usbBadge')}</span>{/if}
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
        {#if disks.some((d) => d.wipeable)}<p class="small muted">{t('create.wipeHint')}</p>{/if}
      {/if}

      {#if usb}
        <label class="check box warning">
          <input type="checkbox" bind:checked={usbConfirmed} />
          <span>{t('create.usbConfirm')}</span>
        </label>
      {/if}

      <details>
        <summary>{t('create.advanced')}</summary>
        <label class="field">
          <span>{t('create.ashift')}</span>
          <select bind:value={options.ashift} aria-describedby="create-ashift-note">
            <option value={12}>{t('create.ashift.12')}</option>
            <option value={13}>{t('create.ashift.13')}</option>
          </select>
        </label>
        <p id="create-ashift-note" class="small muted">{t('create.ashiftNote')}</p>
        <label class="field">
          <span>{t('create.compression')}</span>
          <select bind:value={options.compression}>
            <option value="lz4">{t('create.compression.lz4')}</option>
            <option value="zstd">{t('create.compression.zstd')}</option>
            <option value="off">{t('create.compression.off')}</option>
          </select>
        </label>
        <label class="field">
          <span>{t('create.autotrim')}</span>
          <select bind:value={options.autotrim} aria-describedby="create-trim-note">
            <option value="">{t('create.autotrim.auto')}</option>
            <option value="on">{t('create.autotrim.on')}</option>
            <option value="off">{t('create.autotrim.off')}</option>
          </select>
        </label>
        {#if chosen.length > 0 && (options.autotrim === '' || trim)}
          <p id="create-trim-note" class="small muted">{t(`create.trim.${trim ?? 'on'}`)}</p>
        {/if}
        <label class="field">
          <span>{t('create.mountpoint')}</span>
          <input
            type="text"
            class="mono"
            bind:value={options.mountpoint}
            placeholder={name && !badName ? `/${name}` : ''}
            maxlength="255"
            autocomplete="off"
            autocapitalize="off"
            spellcheck="false"
            aria-invalid={!!badMount}
            aria-describedby="create-mount-note"
          />
        </label>
        <p id="create-mount-note" class="small" class:muted={!badMount} class:critical-text={!!badMount}>
          {badMount
            ? t(`create.mountProblem.${badMount}`, { path: mountpoint, name })
            : t('create.mountpointNote', { path: `/${badName ? '…' : name}` })}
        </p>
        {#if list && list.compatibility.length > 0}
          <label class="field">
            <span>{t('create.compatibility')}</span>
            <select bind:value={options.compatibility} aria-describedby="create-compat-note">
              <option value="">{t('create.compatibility.none')}</option>
              {#each list.compatibility as c (c.name)}
                {@const lacks = missingFeature(c, options.compression)}
                <option value={c.name} disabled={!!lacks && options.compatibility !== c.name}>
                  {lacks ? t('create.compatibility.lacks', { name: c.name, feature: lacks }) : c.name}
                </option>
              {/each}
            </select>
          </label>
          <p id="create-compat-note" class="small muted">{t('create.compatibilityNote')}</p>
        {/if}
      </details>

      {@render failed()}
      {#if list && missing}<p class="small missing" aria-live="polite">{missing}</p>{/if}
      <div class="dialog-buttons">
        <button type="button" onclick={() => dialog?.close()}>{t('action.cancel')}</button>
        <button type="submit" class="primary" disabled={busy || !list || !!missing} aria-busy={busy}>
          {t('import.next')}
        </button>
      </div>
    </form>
  {:else}
    <form onsubmit={create} novalidate>
      {#each preview.warnings as w (w)}
        <div class="box" class:critical={w === 'no_redundancy'} class:warning={w !== 'no_redundancy'} role="note">
          <StatusIcon level={w === 'no_redundancy' ? 'critical' : 'warning'} />
          <p>{warningText(w, preview.devices)}</p>
        </div>
      {/each}
      <p><strong>{t('create.dataLoss')}</strong></p>
      <ul class="disks">
        {#each preview.devices as d (d.device)}
          <li>
            <strong class="mono">{d.device}</strong>
            {d.model || t('value.notAvailable')} · {formatBytes(d.size)}
            {#if d.usb}<span class="usb-badge">{t('create.usbBadge')}</span>{/if}
          </li>
        {/each}
      </ul>
      <p class="small">
        {t('create.layout')}: {t(`create.layout.${preview.layout}`)}<br />
        {t('create.mountpoint')}: <span class="mono">{preview.options.mountpoint}</span>
      </p>
      {#if preview.options.autotrim === 'off' && preview.autotrim_reason}
        <p class="small muted">{t(`create.trim.${preview.autotrim_reason}`)}</p>
      {/if}
      <p class="small">{t('action.command')}</p>
      <pre class="mono command">{preview.command}</pre>
      <label class="typed">
        <span>{t('action.typeName', { pool: preview.pool })}</span>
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
      {@render failed()}
      <div class="dialog-buttons">
        <button type="button" onclick={back} disabled={busy}>{t('import.back')}</button>
        <button type="button" onclick={() => dialog?.close()} disabled={busy}>{t('action.cancel')}</button>
        <button type="submit" class="primary danger" disabled={busy || typedName !== preview.pool || sizesRefused(preview)} aria-busy={busy}>
          {busy ? t('action.running') : t('create.submit')}
        </button>
      </div>
    </form>
  {/if}
</dialog>

<WipeDialog bind:this={wipeDialog} onWiped={wiped} />

{#snippet failed()}
  {#if error}
    <div class="box critical" role="alert">
      <StatusIcon level="critical" />
      <div>
        <p>{error.text}</p>
        {#if error.detail}<p class="mono small" lang="en">{error.detail}</p>{/if}
        {#if error.note}<p class="small">{error.note}</p>{/if}
      </div>
    </div>
  {/if}
{/snippet}

<style>
  dialog {
    width: min(46rem, calc(100vw - 1rem));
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

  h3 {
    margin: 1rem 0 0.4rem;
    font-size: 1rem;
  }

  p {
    margin: 0.25rem 0 0.5rem;
  }

  .field {
    display: grid;
    grid-template-columns: 11rem minmax(0, 1fr);
    gap: 0.25rem 1rem;
    align-items: center;
    margin-top: 0.6rem;
  }

  .field select,
  .field input {
    width: 100%;
    padding: 0.4rem 0.6rem;
  }

  td,
  th {
    padding: 0.4rem 0.5rem;
  }

  .model {
    width: 100%;
    overflow-wrap: anywhere;
  }

  .reason {
    display: block;
  }

  .wipe {
    margin-top: 0.3rem;
    padding: 0.2rem 0.6rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
    font-size: 0.85rem;
  }

  tr.off {
    color: var(--muted);
  }

  tr:not(.off) label {
    cursor: pointer;
  }

  details {
    margin: 1rem 0;
    padding: 0.6rem 0.9rem;
    border: 1px solid var(--border);
    border-radius: 8px;
  }

  summary {
    cursor: pointer;
    font-weight: 600;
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

  .disks {
    margin: 0 0 0.75rem;
    padding-left: 1.25rem;
    overflow-wrap: anywhere;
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

  .missing {
    margin-top: 1rem;
    text-align: right;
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

  .critical-text {
    color: var(--status-critical-text);
  }

  #create-name-note:empty {
    margin: 0;
  }

  @media (max-width: 600px) {
    dialog {
      padding: 1rem;
    }

    .field {
      grid-template-columns: minmax(0, 1fr);
    }

    table {
      font-size: 0.85rem;
    }

    td,
    th {
      padding: 0.4rem 0.25rem;
    }
  }
</style>
