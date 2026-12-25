<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { tick } from 'svelte';
  import { datasetFailure, type Failure } from '../lib/datasetText';
  import { t } from '../lib/i18n.svelte';
  import { clientProblem, clientText, noticeText, overlapping, previewExport, runExport, type Client, type Export, type NfsList, type NfsPreview, type NfsRequest } from '../lib/nfs';
  import { targetText } from '../lib/shares';
  import StatusIcon from './StatusIcon.svelte';

  // Creates or changes an export. The preview from the server is the line that
  // the NFS server gets.
  let { onDone, onFailed }: { onDone: (text: () => string, warning?: string) => void; onFailed: () => void } = $props();

  const uid = $props.id();
  const typingPause = 300; // ms without a key before the server is asked
  const maxClients = 64;

  interface Row {
    id: number;
    address: string;
    write: boolean;
  }

  let dialog = $state<HTMLDialogElement | null>(null);
  let heading = $state<HTMLHeadingElement | null>(null);
  let list = $state.raw<NfsList | null>(null);
  let old = $state.raw<Export | null>(null);
  let dataset = $state('');
  let rows = $state<Row[]>([]);
  let next = 0;
  let preview = $state.raw<NfsPreview | null>(null);
  let busy = $state(false);
  // Write access outside of private networks, confirmed with its own box.
  let publicConfirmed = $state(false);
  let error = $state<Failure | null>(null);
  let request = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const targets = $derived(list?.targets ?? []);
  const clients = $derived<Client[]>(rows.map((r) => ({ address: r.address.trim(), write: r.write })));
  const problems = $derived(clients.map((c) => (c.address === '' ? null : clientProblem(c.address))));
  const overlap = $derived(problems.every((p) => p === null) ? overlapping(clients) : null);
  const publicWrite = $derived(preview?.public_write ?? []);
  const complete = $derived(dataset !== '' && clients.length > 0 && clients.every((c, i) => c.address !== '' && problems[i] === null) && !overlap);

  export async function show(l: NfsList, x?: Export): Promise<void> {
    list = l;
    old = x ?? null;
    dataset = x?.dataset ?? '';
    rows = (x?.clients ?? [{ address: '', write: false }]).map((c) => ({ id: next++, ...c }));
    busy = false;
    changed();
    dialog?.showModal();
    await tick();
    heading?.focus();
  }

  const body = (): NfsRequest => ({ dataset, clients });

  /** Something was entered: the preview no longer fits. */
  function changed(): void {
    const mine = ++request;
    clearTimeout(timer);
    preview = null;
    error = null;
    publicConfirmed = false;
    if (!complete) return;
    timer = setTimeout(async () => {
      try {
        const p = await previewExport(old ? 'update' : 'create', body());
        if (mine === request) preview = p;
      } catch (err) {
        // Nothing to save yet is no error.
        if (mine === request) error = err instanceof Error && 'code' in err && err.code === 'export_no_changes' ? null : datasetFailure(err);
      }
    }, typingPause);
  }

  function add(): void {
    rows.push({ id: next++, address: '', write: false });
    changed();
  }

  function remove(id: number): void {
    rows = rows.filter((r) => r.id !== id);
    changed();
  }

  async function submit(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (!preview || busy) return;
    busy = true;
    error = null;
    const action = old ? 'update' : 'create';
    try {
      const res = await runExport(action, { ...body(), confirm_public_write: publicWrite.length > 0 && publicConfirmed });
      dialog?.close();
      onDone(() => t(`nfs.${action}.done`, { name: res.name }), res.warning);
    } catch (err) {
      error = datasetFailure(err);
      onFailed();
    } finally {
      busy = false;
    }
  }
</script>

<dialog bind:this={dialog} oncancel={(e) => busy && e.preventDefault()} aria-labelledby="{uid}-title">
  <h2 id="{uid}-title" bind:this={heading} tabindex="-1">{old ? t('nfs.update.title', { name: old.dataset }) : t('nfs.create.title')}</h2>
  <form onsubmit={submit} novalidate>
    {#if old}
      <p>{t('share.dataset')}: <span class="mono">{old.dataset}</span> (<span class="mono">{old.path}</span>)</p>
    {:else}
      <label class="field">
        <span>{t('share.dataset')}</span>
        <select bind:value={dataset} onchange={changed} disabled={busy} aria-describedby="{uid}-dataset">
          <option value="" disabled>{t('share.chooseDataset')}</option>
          {#each targets as x (x.dataset)}
            <option value={x.dataset} disabled={!!x.reason}>{x.dataset}{x.reason ? ` – ${targetText(x.reason)}` : ` (${x.path})`}</option>
          {/each}
        </select>
      </label>
      <p id="{uid}-dataset" class="small muted">{t('nfs.datasetHint')}</p>
    {/if}
    <fieldset disabled={busy}>
      <legend>{t('nfs.clients')}</legend>
      <div class="rows">
        {#each rows as r, i (r.id)}
          <input
            type="text"
            class="mono"
            bind:value={r.address}
            oninput={changed}
            maxlength="64"
            autocomplete="off"
            autocapitalize="off"
            spellcheck="false"
            placeholder={t('nfs.clientPlaceholder')}
            aria-label={t('nfs.clientLabel', { index: String(i + 1) })}
            aria-invalid={!!problems[i]}
            aria-describedby={problems[i] ? `${uid}-p${r.id}` : `${uid}-clients`}
          />
          <select bind:value={r.write} onchange={changed} aria-label={t('nfs.rightLabel', { index: String(i + 1) })}>
            <option value={false}>{t('share.right.read')}</option>
            <option value={true}>{t('share.right.write')}</option>
          </select>
          <button type="button" class="plain" onclick={() => remove(r.id)} disabled={rows.length === 1} aria-label={t('nfs.removeLabel', { index: String(i + 1) })}>{t('nfs.remove')}</button>
          {#if problems[i]}<p id="{uid}-p{r.id}" class="small critical-text problem">{clientText(problems[i])}</p>{/if}
        {/each}
      </div>
      {#if overlap}<p class="small critical-text">{clientText('nfs_client_overlap', overlap.join(', '))}</p>{/if}
      <button type="button" class="plain" onclick={add} disabled={rows.length >= maxClients}>{t('nfs.addClient')}</button>
      <p id="{uid}-clients" class="small muted">{t('nfs.clientsHint')}</p>
    </fieldset>
    {#if preview}
      {#each preview.warnings as w (w.code)}
        <p class="small notice"><StatusIcon level="warning" /> <span>{noticeText(w)}</span></p>
      {/each}
      {#if publicWrite.length > 0}
        <div class="box warning">
          <StatusIcon level="warning" />
          <div>
            <p>{t('nfs.publicWrite.text', { detail: publicWrite.join(', ') })}</p>
            <label><input type="checkbox" bind:checked={publicConfirmed} disabled={busy} /> {t('nfs.publicWrite.accept')}</label>
          </div>
        </div>
      {/if}
      <details>
        <summary>{t('nfs.preview')}</summary>
        <pre class="mono commands">{preview.exports}</pre>
      </details>
      <p class="small">{t('action.command')}</p>
      <pre class="mono commands" aria-live="polite">{preview.commands.join('\n')}</pre>
    {/if}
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
      <button type="submit" class="primary" disabled={busy || !preview || (publicWrite.length > 0 && !publicConfirmed)} aria-busy={busy}>
        {busy ? t('action.running') : old ? t('account.save') : t('account.create.submit')}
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

  .field {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    margin-top: 0.5rem;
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

  .box.warning {
    border-left-color: var(--status-warning);
    color: var(--text);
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

  .critical-text {
    color: var(--status-critical-text);
  }

  .small {
    font-size: 0.85rem;
  }

  select {
    max-width: 100%;
  }

  fieldset {
    min-width: 0;
    margin: 0.75rem 0;
    padding: 0.6rem 0.9rem;
    border: 1px solid var(--border);
    border-radius: 8px;
  }




  summary {
    margin-bottom: 0.5rem;
    cursor: pointer;
  }

  .rows {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto auto;
    gap: 0.4rem 0.5rem;
    align-items: center;
  }

  .rows input {
    min-width: 0;
  }

  .rows .problem {
    grid-column: 1 / -1;
    margin: -0.2rem 0 0.2rem;
  }

  .plain {
    padding: 0.25rem 0.6rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
    white-space: nowrap;
  }

  .notice {
    display: flex;
    gap: 0.4rem;
    align-items: flex-start;
  }

  @media (max-width: 600px) {
    dialog {
      padding: 1rem;
    }
  }
</style>
