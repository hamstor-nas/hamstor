<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { tick } from 'svelte';
  import { memberChanges, possibleMembers, previewAccount, runAccount, type AccountList, type AccountPreview, type Group } from '../lib/accounts';
  import { datasetFailure, type Failure } from '../lib/datasetText';
  import { t } from '../lib/i18n.svelte';
  import StatusIcon from './StatusIcon.svelte';

  // Chooses the members of a group among the users of hamstor. Other members
  // are shown, but stay.
  let { onDone, onFailed }: { onDone: (text: () => string, warning?: string) => void; onFailed: () => void } = $props();

  const uid = $props.id();

  let dialog = $state<HTMLDialogElement | null>(null);
  let heading = $state<HTMLHeadingElement | null>(null);
  let group = $state.raw<Group | null>(null);
  let offered = $state.raw<string[]>([]);
  let chosen = $state<string[]>([]);
  let preview = $state.raw<AccountPreview | null>(null);
  let busy = $state(false);
  let error = $state<Failure | null>(null);
  let outdated = $state(false);
  let request = 0;

  const changes = $derived(group ? memberChanges(group, offered, chosen) : { add: [], remove: [] });
  const none = $derived(changes.add.length + changes.remove.length === 0);
  const others = $derived((group?.members ?? []).filter((m) => !offered.includes(m)));

  export async function show(g: Group, list: AccountList): Promise<void> {
    group = g;
    offered = possibleMembers(list);
    chosen = offered.filter((n) => g.members.includes(n));
    outdated = false;
    void load();
    dialog?.showModal();
    await tick();
    heading?.focus();
  }

  async function load(): Promise<void> {
    const mine = ++request;
    preview = null;
    error = null;
    if (!group || none) return;
    try {
      const p = await previewAccount('groups', 'members', { name: group.name, ...changes });
      if (mine === request) preview = p;
    } catch (err) {
      if (mine === request) error = datasetFailure(err);
    }
  }

  async function submit(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (!group || !preview || busy || outdated) return;
    busy = true;
    error = null;
    const name = group.name;
    try {
      const res = await runAccount('groups', 'members', { name, ...changes });
      dialog?.close();
      onDone(() => t('account.members.done', { name }), res.warning);
    } catch (err) {
      error = datasetFailure(err);
      outdated = true; // some of the changes can have been made
      onFailed();
    } finally {
      busy = false;
    }
  }
</script>

<dialog bind:this={dialog} oncancel={(e) => busy && e.preventDefault()} aria-labelledby="{uid}-title">
  <h2 id="{uid}-title" bind:this={heading} tabindex="-1">{t('account.members.title', { name: group?.name ?? '' })}</h2>
  <form onsubmit={submit}>
    {#if offered.length === 0}
      <p>{t('account.members.nobody')}</p>
    {:else}
      <fieldset disabled={busy || outdated}>
        <legend class="visually-hidden">{t('account.members')}</legend>
        {#each offered as n (n)}
          <label><input type="checkbox" bind:group={chosen} value={n} onchange={load} /> <span class="mono">{n}</span></label>
        {/each}
      </fieldset>
    {/if}
    {#if others.length > 0}<p class="small muted">{t('account.members.others', { names: others.join(', ') })}</p>{/if}
    {#if !none}
      <p class="small">{t('action.command')}</p>
      <pre class="mono commands" aria-live="polite">{preview?.commands.join('\n') ?? '…'}</pre>
    {/if}
    {#if error}
      <div class="box" role="alert">
        <StatusIcon level="critical" />
        <div>
          <p>{error.text}</p>
          {#if error.detail}<p class="mono small" lang="en">{error.detail}</p>{/if}
          {#if error.applied}<p class="small">{error.applied}</p>{/if}
          {#if outdated}<p class="small">{t('snapshot.refusedHint')}</p>{/if}
        </div>
      </div>
    {/if}
    <div class="dialog-buttons">
      <button type="button" onclick={() => dialog?.close()} disabled={busy}>{t('action.cancel')}</button>
      <button type="submit" class="primary" disabled={busy || outdated || none || !preview} aria-busy={busy}>
        {busy ? t('action.running') : t('account.save')}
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

  fieldset {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    min-width: 0;
    max-height: 18rem;
    margin: 0 0 0.75rem;
    padding: 0.6rem 0.9rem;
    border: 1px solid var(--border);
    border-radius: 8px;
    overflow: auto;
  }

  .commands {
    max-height: 12rem;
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

  .small {
    font-size: 0.85rem;
  }

  @media (max-width: 600px) {
    dialog {
      padding: 1rem;
    }
  }
</style>
