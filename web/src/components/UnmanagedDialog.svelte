<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { tick } from 'svelte';
  import { datasetFailure, type Failure } from '../lib/datasetText';
  import { formatBytes, formatDateTime, formatNumber } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { shortName } from '../lib/snapshots';
  import {
    adopt,
    destroyUnmanaged,
    previewAdopt,
    previewDestroy,
    skipText,
    type AdoptPreview,
    type UnmanagedResult,
    type UnmanagedSnapshot,
  } from '../lib/unmanaged';
  import StatusIcon from './StatusIcon.svelte';

  // Lets the policy of a dataset take over the automatic snapshots of an
  // earlier one, or destroys a selection of them. Shows first what happens,
  // and afterwards what was skipped and why.
  let { dataset, onDone }: { dataset: string; onDone: (notice?: () => string) => void } = $props();

  const uid = $props.id();

  let dialog = $state<HTMLDialogElement | null>(null);
  let heading = $state<HTMLHeadingElement | null>(null);
  let mode = $state<'adopt' | 'destroy'>('adopt');
  let plan = $state.raw<AdoptPreview | null>(null);
  let list = $state.raw<UnmanagedSnapshot[] | null>(null);
  let selected = $state<Record<string, boolean>>({});
  let typed = $state('');
  let busy = $state(false);
  let error = $state<Failure | null>(null);
  let result = $state.raw<UnmanagedResult | null>(null);
  let request = 0;

  const free = $derived((list ?? []).filter((s) => !s.code));
  const chosen = $derived(free.filter((s) => selected[s.snapshot]));
  const commands = $derived(mode === 'adopt' ? (plan?.commands ?? []) : chosen.map((s) => s.command));
  const loaded = $derived(mode === 'adopt' ? plan !== null : list !== null);
  const ready = $derived(!busy && !error && (mode === 'adopt' ? (plan?.adopt.length ?? 0) > 0 : chosen.length > 0 && typed === dataset));
  const deletes = $derived(mode === 'destroy' || (plan?.delete.length ?? 0) > 0);

  export async function show(what: 'adopt' | 'destroy'): Promise<void> {
    mode = what;
    result = null;
    void load();
    dialog?.showModal();
    await tick();
    heading?.focus();
  }

  async function load(): Promise<void> {
    const mine = ++request;
    plan = null;
    list = null;
    error = null;
    typed = '';
    try {
      if (mode === 'adopt') {
        const p = await previewAdopt(dataset);
        if (mine === request) plan = p;
      } else {
        const p = await previewDestroy(dataset);
        if (mine !== request) return;
        selected = Object.fromEntries(p.snapshots.map((s) => [s.snapshot, !s.code]));
        list = p.snapshots;
      }
    } catch (err) {
      if (mine === request) error = datasetFailure(err);
    }
  }

  function select(all: boolean): void {
    selected = Object.fromEntries(free.map((s) => [s.snapshot, all]));
  }

  async function submit(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (!ready) return;
    busy = true;
    try {
      const r =
        mode === 'adopt' && plan
          ? await adopt(plan)
          : await destroyUnmanaged(
              dataset,
              chosen.map((s) => s.snapshot),
              typed,
            );
      if (r.result === 'success') {
        dialog?.close();
        // The notice outlives the dialog, and perhaps the mode and the language.
        const what = mode;
        onDone(() => doneText(r, what));
      } else {
        result = r;
        onDone();
        await tick();
        heading?.focus();
      }
    } catch (err) {
      // What is shown may be old: it has to be loaded again first.
      error = datasetFailure(err);
    } finally {
      busy = false;
    }
  }

  const doneText = (r: UnmanagedResult, what = mode) => t(`unmanaged.${what}.done`, { count: formatNumber(r.done.length) });
  const size = (n: number | null) => (n === null ? '–' : formatBytes(n));
</script>

{#snippet names(list: string[])}
  <ul class="list mono">
    {#each list as n (n)}<li>{shortName(n)}</li>{/each}
  </ul>
{/snippet}

<dialog bind:this={dialog} oncancel={(e) => busy && e.preventDefault()} aria-labelledby="{uid}-title">
  <h2 id="{uid}-title" bind:this={heading} tabindex="-1">{t(`unmanaged.${mode}.title`, { name: dataset })}</h2>
  {#if result}
    <p>
      <StatusIcon level={result.done.length > 0 ? 'good' : 'warning'} />
      {doneText(result)}
    </p>
    <p><strong>{t('unmanaged.left', { count: formatNumber(result.skipped.length + result.failed.length) })}</strong></p>
    <ul class="list">
      {#each [...result.failed, ...result.skipped] as b (b.snapshot)}<li>{skipText(b)}</li>{/each}
    </ul>
    <div class="dialog-buttons">
      <button type="button" onclick={() => dialog?.close()}>{t('unmanaged.close')}</button>
    </div>
  {:else}
    <form onsubmit={submit} novalidate>
      {#if mode === 'adopt' && plan}
        {#if plan.adopt.length > 0}
          <p>{t('unmanaged.adopt.text', { count: formatNumber(plan.adopt.length) })}</p>
          {@render names(plan.adopt)}
        {:else}
          <p>{t('unmanaged.adopt.none')}</p>
        {/if}
        {#if plan.refused.length > 0}
          <p>{t('unmanaged.adopt.refused', { count: formatNumber(plan.refused.length) })}</p>
          <ul class="list">
            {#each plan.refused as b (b.snapshot)}<li>{skipText(b)}</li>{/each}
          </ul>
        {/if}
        {#if plan.adopt.length > 0}
          {#if plan.delete.length > 0}
            <p><strong>{t('unmanaged.adopt.deletes', { count: formatNumber(plan.delete.length) })}</strong></p>
            {@render names(plan.delete)}
          {:else}
            <p>{t('unmanaged.adopt.deletesNone')}</p>
          {/if}
          {#if plan.blocked.length > 0}
            <p class="small">{t('unmanaged.adopt.blocked')}</p>
            <ul class="list">
              {#each plan.blocked as b (b.snapshot)}<li>{skipText(b)}</li>{/each}
            </ul>
          {/if}
        {/if}
      {:else if mode === 'destroy' && list}
        {#if list.length === 0}
          <p>{t('unmanaged.none')}</p>
        {:else}
          <p><strong>{t('unmanaged.destroy.text')}</strong></p>
          <div class="select">
            <span role="status">{t('unmanaged.selected', { count: formatNumber(chosen.length), total: formatNumber(list.length) })}</span>
            <button type="button" onclick={() => select(true)} disabled={busy}>{t('unmanaged.selectAll')}</button>
            <button type="button" onclick={() => select(false)} disabled={busy}>{t('unmanaged.selectNone')}</button>
          </div>
          <ul class="list choices">
            {#each list as s (s.snapshot)}
              <li>
                <label class:muted={!!s.code}>
                  <input type="checkbox" bind:checked={selected[s.snapshot]} disabled={busy || !!s.code} />
                  <span>
                    <span class="mono">{shortName(s.snapshot)}</span>
                    <span class="small">{formatDateTime(s.creation)} · {size(s.used)}</span>
                    {#if s.code}<span class="small">{skipText({ snapshot: s.snapshot, code: s.code })}</span>{/if}
                  </span>
                </label>
              </li>
            {/each}
          </ul>
        {/if}
      {:else if !error}
        <p class="muted" aria-busy="true">{t('app.loading')}</p>
      {/if}

      {#if commands.length > 0}
        <details>
          <summary class="small">{t('unmanaged.commands', { count: formatNumber(commands.length) })}</summary>
          <pre class="mono list">{commands.join('\n')}</pre>
        </details>
      {/if}
      {#if mode === 'destroy' && free.length > 0}
        <label class="typed">
          <span>{t('dataset.destroy.typeName', { name: dataset })}</span>
          <input type="text" class="mono" bind:value={typed} autocomplete="off" autocapitalize="off" spellcheck="false" disabled={busy || !!error} />
        </label>
      {/if}

      {#if error}
        <div class="box" role="alert">
          <StatusIcon level="critical" />
          <div>
            <p>{error.text}</p>
            {#if error.detail}<p class="mono small" lang="en">{error.detail}</p>{/if}
            <button type="button" onclick={() => void load()}>{t('unmanaged.reload')}</button>
          </div>
        </div>
      {/if}
      <div class="dialog-buttons">
        <button type="button" onclick={() => dialog?.close()} disabled={busy}>{t('action.cancel')}</button>
        <button type="submit" class="primary" class:danger={deletes} disabled={!ready} aria-busy={busy}>
          {#if busy}{t('action.running')}{:else if mode === 'adopt'}{t(deletes ? 'unmanaged.adopt.submitDelete' : 'unmanaged.adopt.submit')}{:else if loaded}{t(
              'unmanaged.destroy.submit',
              { count: formatNumber(chosen.length) },
            )}{:else}{t('snapshot.destroy.submit')}{/if}
        </button>
      </div>
    </form>
  {/if}
</dialog>

<style>
  dialog {
    width: min(40rem, calc(100vw - 1rem));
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

  .list {
    max-height: 12rem;
    margin: 0 0 0.75rem;
    padding: 0.6rem 0.8rem 0.6rem 1.6rem;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--bg);
    font-size: 0.85rem;
    overflow: auto;
    overflow-wrap: anywhere;
  }

  pre.list {
    margin-top: 0.4rem;
    padding-left: 0.8rem;
    white-space: pre-wrap;
  }

  .choices {
    max-height: 18rem;
    padding-left: 0.8rem;
    list-style: none;
  }

  .choices label {
    display: flex;
    gap: 0.6rem;
    align-items: flex-start;
    padding: 0.3rem 0;
  }

  .choices label > span {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }

  .select {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem;
    align-items: center;
    margin-bottom: 0.5rem;
  }

  .typed {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    margin-top: 0.75rem;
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

  .dialog-buttons {
    display: flex;
    flex-wrap: wrap;
    justify-content: flex-end;
    gap: 0.5rem;
    margin-top: 1rem;
  }

  button:not(.primary) {
    padding: 0.4rem 0.8rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
  }

  button:disabled {
    cursor: not-allowed;
  }

  .danger:not(:disabled) {
    background: var(--status-critical);
    color: #fff;
  }

  .mono {
    font-family: ui-monospace, monospace;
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
