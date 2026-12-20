<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { tick } from 'svelte';
  import {
    changedProps,
    datasetNameProblem,
    defaultMountpoint,
    editableProps,
    fetchDataset,
    inheritable,
    initialForm,
    isSizeProp,
    onMeansLz4,
    previewDataset,
    propValues,
    runDataset,
    validValue,
    changeableName,
    type DatasetDetail,
    type DatasetPreview,
    type DatasetRequest,
    type EditableProp,
  } from '../lib/datasets';
  import { datasetFailure, propText, type Failure } from '../lib/datasetText';
  import { t } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import StatusIcon from './StatusIcon.svelte';

  // Creates a file system or changes the properties of one: the form, then
  // the preview from the server. onDone gets the success text and a warning
  // of zfs, if there was one.
  let { onDone }: { onDone: (text: string, warning?: string) => void } = $props();

  const uid = $props.id();
  const ownPath = '/';

  let dialog = $state<HTMLDialogElement | null>(null);
  let heading = $state<HTMLHeadingElement | null>(null);
  let mode = $state<'create' | 'set'>('create');
  let dataset = $state('');
  let parent = $state('');
  let name = $state('');
  let nameTouched = $state(false);
  let initial = $state(initialForm(null));
  let form = $state(initialForm(null));
  /** The properties of the dataset above, to show what is inherited. */
  let above = $state<DatasetDetail | null>(null);
  let preview = $state<DatasetPreview | null>(null);
  let busy = $state(false);
  let error = $state<Failure | null>(null);
  let aboveRequest = 0;

  const all = $derived(live.datasets?.datasets ?? []);
  const parents = $derived(all.filter((d) => d.type === 'filesystem' && d.key_loaded && changeableName(d.name)).map((d) => d.name));
  const lz4 = $derived(onMeansLz4(live.pools, mode === 'create' ? parent : dataset));
  const badName = $derived(mode === 'create' ? datasetNameProblem(parent, name, all.map((d) => d.name)) : null);
  const changes = $derived(changedProps(initial, form));
  const invalid = $derived(editableProps.filter((p) => p in changes && !validValue(p, changes[p])));
  const ready = $derived(
    !badName && invalid.length === 0 && (mode === 'create' ? parent !== '' : Object.keys(changes).length > 0),
  );
  const blocked = $derived(!!preview?.warnings.includes('quota_below_used'));
  const request = $derived<DatasetRequest>(mode === 'create' ? { parent, name, properties: changes } : { dataset, properties: changes });

  async function loadAbove(of: string): Promise<void> {
    const mine = ++aboveRequest;
    above = null;
    if (of === '') return;
    try {
      const d = await fetchDataset(of);
      if (mine === aboveRequest) above = d;
    } catch {
      // Only a hint is missing.
    }
  }

  async function open(): Promise<void> {
    form = { ...initial };
    preview = null;
    error = null;
    dialog?.showModal();
    await tick();
    heading?.focus();
  }

  /** Opens the dialog for a new file system below a dataset. */
  export function create(below: string): void {
    mode = 'create';
    parent = parents.includes(below) ? below : (parents[0] ?? '');
    name = '';
    nameTouched = false;
    initial = initialForm(null);
    void loadAbove(parent);
    void open();
  }

  /** Opens the dialog for the properties of a file system. */
  export function edit(d: DatasetDetail): void {
    mode = 'set';
    dataset = d.name;
    initial = initialForm(d.properties);
    void loadAbove(d.name.includes('/') ? d.name.slice(0, d.name.lastIndexOf('/')) : '');
    void open();
  }

  /** The choice "inherit", with the value if it is known. */
  function inheritLabel(p: EditableProp): string {
    if (mode === 'set' && !dataset.includes('/')) return t('dataset.form.default');
    const value = above?.properties.find((x) => x.name === p)?.value;
    if (!value) return t('dataset.form.inherit');
    const last = mode === 'create' ? name : dataset.split('/').at(-1);
    const shown = p === 'mountpoint' ? (defaultMountpoint(value, last || '…') ?? value) : propText(p, value, lz4);
    return t('dataset.form.inheritValue', { value: shown });
  }

  /** Select for the mountpoint: inherit, none, or a path of its own. */
  const mountMode = $derived(form.mountpoint === 'inherit' || form.mountpoint === 'none' ? form.mountpoint : 'path');

  async function next(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    nameTouched = true;
    if (!ready || busy) return;
    busy = true;
    error = null;
    try {
      preview = await previewDataset(mode, request);
    } catch (err) {
      error = datasetFailure(err);
    } finally {
      busy = false;
    }
  }

  async function run(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (!preview || busy || blocked) return;
    busy = true;
    error = null;
    try {
      const res = await runDataset(mode, request);
      dialog?.close();
      onDone(t(mode === 'create' ? 'dataset.create.done' : 'dataset.edit.done', { name: res.dataset }), res.warning);
    } catch (err) {
      error = datasetFailure(err);
    } finally {
      busy = false;
    }
  }
</script>

<dialog bind:this={dialog} oncancel={(e) => busy && e.preventDefault()} aria-labelledby="{uid}-title">
  <h2 id="{uid}-title" bind:this={heading} tabindex="-1">
    {mode === 'create' ? t('dataset.create.title') : t('dataset.edit.title', { name: dataset })}
  </h2>
  {#if !preview}
    <form onsubmit={next} novalidate>
      {#if mode === 'create'}
        <label class="field">
          <span>{t('dataset.form.parent')}</span>
          <select bind:value={parent} onchange={() => loadAbove(parent)}>
            {#each parents as p (p)}<option value={p}>{p}</option>{/each}
          </select>
        </label>
        <label class="field">
          <span>{t('dataset.name')}</span>
          <input
            type="text"
            class="mono"
            bind:value={name}
            onblur={() => (nameTouched = nameTouched || name !== '')}
            maxlength="255"
            autocomplete="off"
            autocapitalize="off"
            spellcheck="false"
            aria-invalid={nameTouched && !!badName}
            aria-describedby="{uid}-name-note"
          />
        </label>
        <p id="{uid}-name-note" class="small" class:muted={!(nameTouched && badName)} class:critical-text={nameTouched && !!badName}>
          {nameTouched && badName ? t(`dataset.nameProblem.${badName}`) : t('dataset.form.fullName', { name: `${parent}/${name || '…'}` })}
        </p>
        <p class="small muted">{t('dataset.form.createHint')}</p>
      {:else}
        <p class="small muted">{t('dataset.form.editHint')}</p>
      {/if}

      {#each editableProps as p (p)}
        {@const bad = invalid.includes(p)}
        <div class="field" class:changed={p in changes}>
          <label for="{uid}-{p}">{t(`dataset.prop.${p}`)} <span class="muted mono">{p}</span></label>
          {#if p === 'mountpoint'}
            <div class="mount">
              <select
                id="{uid}-{p}"
                value={mountMode}
                onchange={(e) => {
                  const m = e.currentTarget.value;
                  form.mountpoint = m === 'path' ? (validValue(p, initial[p]) && initial[p].startsWith('/') ? initial[p] : ownPath) : m;
                }}
              >
                <option value="inherit">{inheritLabel(p)}</option>
                <option value="none">{t('dataset.form.noMountpoint')}</option>
                <option value="path">{t('dataset.form.ownPath')}</option>
              </select>
              {#if mountMode === 'path'}
                <input
                  type="text"
                  class="mono"
                  bind:value={form.mountpoint}
                  maxlength="255"
                  autocomplete="off"
                  autocapitalize="off"
                  spellcheck="false"
                  aria-label={t('dataset.form.ownPath')}
                  aria-invalid={bad}
                  aria-describedby="{uid}-{p}-note"
                />
              {/if}
            </div>
          {:else if isSizeProp(p)}
            <input
              id="{uid}-{p}"
              type="text"
              class="mono"
              bind:value={form[p]}
              maxlength="20"
              autocomplete="off"
              autocapitalize="off"
              spellcheck="false"
              aria-invalid={bad}
              aria-describedby="{uid}-{p}-note"
            />
          {:else}
            <select id="{uid}-{p}" bind:value={form[p]}>
              {#if inheritable(p)}<option value="inherit">{inheritLabel(p)}</option>{/if}
              {#if initial[p] !== 'inherit' && !propValues[p]?.includes(initial[p])}
                <option value={initial[p]}>{propText(p, initial[p], lz4)}</option>
              {/if}
              {#each propValues[p] ?? [] as v (v)}<option value={v}>{v}</option>{/each}
            </select>
          {/if}
          <p id="{uid}-{p}-note" class="small" class:muted={!bad} class:critical-text={bad}>
            {bad ? t(p === 'mountpoint' ? 'dataset.form.badPath' : 'dataset.form.badSize') : t(`dataset.help.${p}`)}
          </p>
        </div>
      {/each}

      {@render failed()}
      <div class="dialog-buttons">
        <button type="button" onclick={() => dialog?.close()}>{t('action.cancel')}</button>
        <button type="submit" class="primary" disabled={busy || !ready} aria-busy={busy}>{t('import.next')}</button>
      </div>
    </form>
  {:else}
    <form onsubmit={run} novalidate>
      {#if mode === 'create'}<p><strong class="mono">{preview.dataset}</strong></p>{/if}
      {#each preview.warnings as w (w)}
        {@const critical = w === 'quota_below_used'}
        <div class="box" class:critical class:warning={!critical} role="note">
          <StatusIcon level={critical ? 'critical' : 'warning'} />
          <p>{t(`dataset.warning.${w}`)}</p>
        </div>
      {/each}
      {#if preview.inheriting > 0}
        <div class="box warning" role="note">
          <StatusIcon level="warning" />
          <p>{t('dataset.inheriting', { count: preview.inheriting })}</p>
        </div>
      {/if}
      <p class="small">{t('dataset.commands')}</p>
      <pre class="mono commands">{preview.commands.join('\n')}</pre>
      {@render failed()}
      <div class="dialog-buttons">
        <button
          type="button"
          onclick={() => {
            preview = null;
            error = null;
          }}
          disabled={busy}>{t('import.back')}</button
        >
        <button type="button" onclick={() => dialog?.close()} disabled={busy}>{t('action.cancel')}</button>
        <button type="submit" class="primary" disabled={busy || blocked} aria-busy={busy}>
          {busy ? t('action.running') : t(mode === 'create' ? 'dataset.create.submit' : 'dataset.edit.submit')}
        </button>
      </div>
    </form>
  {/if}
</dialog>

{#snippet failed()}
  {#if error}
    <div class="box critical" role="alert">
      <StatusIcon level="critical" />
      <div>
        <p>{error.text}</p>
        {#if error.detail}<p class="mono small" lang="en">{error.detail}</p>{/if}
        {#if error.applied}<p>{error.applied}</p>{/if}
      </div>
    </div>
  {/if}
{/snippet}

<style>
  dialog {
    width: min(42rem, calc(100vw - 1rem));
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
    display: grid;
    grid-template-columns: minmax(0, 15rem) minmax(0, 1fr);
    gap: 0.15rem 1rem;
    align-items: center;
    margin-top: 0.75rem;
  }

  .field > p {
    grid-column: 2;
    margin: 0;
  }

  .field input,
  .field select {
    width: 100%;
    min-width: 0;
  }

  .changed > label {
    font-weight: 600;
  }

  .mount {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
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

  .commands {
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

    .field {
      grid-template-columns: minmax(0, 1fr);
    }

    .field > p {
      grid-column: 1;
    }
  }
</style>
