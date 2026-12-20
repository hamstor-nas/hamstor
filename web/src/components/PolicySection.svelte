<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { untrack } from 'svelte';
  import { reasonText } from '../lib/alertText';
  import { datasetFailure } from '../lib/datasetText';
  import { formatDateTime, formatNumber } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { blockedReason, classes, defaultKeep, keepProblem, maxKeep, noClass, previewPolicy, savePolicy, type Keep, type SnapshotClass } from '../lib/policies';
  import { removal } from '../lib/policyRemoval';
  import ConfirmDialog from './ConfirmDialog.svelte';
  import PolicyResult from './PolicyResult.svelte';
  import { leftovers } from '../lib/unmanaged';
  import type { Snapshot } from '../lib/snapshots';
  import StatusIcon from './StatusIcon.svelte';
  import UnmanagedDialog from './UnmanagedDialog.svelte';

  // The policy for automatic snapshots of one file system: its form, the next
  // slots and the last result. Automatic snapshots (of the list given) that are not
  // from this policy can be taken over or deleted.
  let { dataset, snapshots, onSnapshotsChanged }: { dataset: string; snapshots: Snapshot[]; onSnapshotsChanged: () => void } = $props();

  const uid = $props.id();
  const shownClasses = [...classes].reverse();

  const policy = $derived(live.policies?.policies.find((p) => p.dataset === dataset) ?? null);

  let enabled = $state(untrack(() => policy?.enabled ?? false));
  // An empty field has null.
  let keep = $state<Record<SnapshotClass, number | null>>({ ...defaultKeep });
  let busy = $state(false);
  // Worked out where they are shown, to follow a change of the language.
  let notice = $state.raw<(() => string) | null>(null);
  let failed = $state.raw<{ reason: unknown } | null>(null);
  const error = $derived(failed && datasetFailure(failed.reason));
  let dialog = $state<ConfirmDialog | null>(null);
  let unmanagedDialog = $state<UnmanagedDialog | null>(null);

  const saved = $derived(JSON.stringify([policy?.enabled ?? false, classes.map((c) => (policy?.keep ?? defaultKeep)[c])]));
  const form = $derived(JSON.stringify([enabled, classes.map((c) => keep[c])]));
  const dirty = $derived(form !== saved);
  const badClass = $derived(keepProblem(keep));
  const empty = $derived(noClass(enabled, keep));
  const unmanaged = $derived(leftovers(snapshots, dataset, policy).length);
  const paused = $derived(policy && !policy.enabled ? snapshots.filter((s) => s.automatic && s.policy === policy.id).length : 0);

  /** Why the button is off, unless the input is invalid. */
  const unchanged = $derived(!busy && !dirty && !badClass && !empty);

  // Follow the stored policy, but never overwrite what is being entered.
  let shown = '';
  $effect(() => {
    if (saved === shown || (shown !== '' && form !== shown)) return;
    shown = saved;
    enabled = policy?.enabled ?? false;
    keep = { ...(policy?.keep ?? defaultKeep) };
  });

  async function run(work: () => Promise<void>): Promise<void> {
    if (busy) return;
    busy = true;
    notice = null;
    failed = null;
    try {
      await work();
    } catch (err) {
      failed = { reason: err };
    } finally {
      busy = false;
    }
  }

  async function store(k: Keep, confirm: boolean): Promise<void> {
    await savePolicy(dataset, enabled, k, confirm);
    shown = form; // the live data follows
    notice = () => t('policy.saved');
  }

  function save(e: SubmitEvent): void {
    e.preventDefault();
    if (badClass || empty) return;
    const k = { ...keep } as Keep;
    void run(async () => {
      const preview = await previewPolicy(dataset, enabled, k);
      if (preview.delete.length === 0) return store(k, false);
      void dialog?.show({
        title: t('policy.delete.title', { name: dataset }),
        texts: [t('policy.delete.text', { count: formatNumber(preview.delete.length) })],
        names: preview.delete,
        notes: preview.blocked.length > 0 ? [t('policy.delete.blocked', { count: formatNumber(preview.blocked.length) })] : [],
        submit: t('policy.delete.submit'),
        danger: true,
        run: () => store(k, true),
      });
    });
  }

  function unmanagedDone(text?: () => string): void {
    failed = null;
    notice = text ?? null;
    onSnapshotsChanged();
  }

  function remove(): void {
    if (!policy) return;
    const p = policy;
    void run(async () => {
      const question = await removal(p, () => {
        shown = form;
        enabled = false;
        shown = form;
        notice = () => t('policy.removed');
      });
      void dialog?.show(question);
    });
  }
</script>

<p class="small muted">{t('policy.intro')}</p>

{#if live.policies === null}
  <p class="muted" aria-busy="true">{t('app.loading')}</p>
{:else}
  {#if unmanaged > 0}
    <div class="box warning">
      <StatusIcon level="warning" />
      <div>
        <p>{t('unmanaged.notice', { count: formatNumber(unmanaged) })}</p>
        {#if !policy?.enabled}<p class="small">{t('unmanaged.needPolicy')}</p>{/if}
        <div class="buttons">
          {#if policy?.enabled}
            <button type="button" class="secondary" onclick={() => unmanagedDialog?.show('adopt')} disabled={busy}>{t('unmanaged.adopt.button')}</button>
          {/if}
          <button type="button" class="secondary" onclick={() => unmanagedDialog?.show('destroy')} disabled={busy}>{t('unmanaged.destroy.button')}</button>
        </div>
      </div>
    </div>
  {/if}
  {#if paused > 0}<p class="small">{t('policy.paused', { count: formatNumber(paused) })}</p>{/if}

  <form onsubmit={save} novalidate>
    <div class="switch">
      <label>
        <input type="checkbox" role="switch" bind:checked={enabled} disabled={busy} aria-describedby={enabled ? undefined : `${uid}-off`} />
        <span>{t('policy.enabled')}</span>
      </label>
      {#if !enabled}<span id="{uid}-off" class="small muted">{t('policy.offHint')}</span>{/if}
    </div>

    <div class="classes">
      {#each shownClasses as c (c)}
        <div class="class">
          <label for="{uid}-{c}">{t(`policy.class.${c}`)}</label>
          <span class="keep">
            <input
              id="{uid}-{c}"
              type="number"
              min="0"
              max={maxKeep}
              step="1"
              inputmode="numeric"
              bind:value={keep[c]}
              disabled={busy}
              aria-invalid={badClass === c}
              aria-describedby="{uid}-{c}-note"
            />
            <span class="small">{t('policy.keep')}</span>
          </span>
          <span id="{uid}-{c}-note" class="small muted">
            {#if policy?.next[c]}{t('policy.next', { time: formatDateTime(policy.next[c]) })}{:else}{t(`policy.slot.${c}`)}{/if}
          </span>
        </div>
      {/each}
    </div>

    {#if badClass}
      <p class="critical-text small" role="alert">{t('snapshot.error.invalid_keep_count')}</p>
    {:else if empty}
      <p class="critical-text small" role="alert">{t('snapshot.error.policy_without_class')}</p>
    {/if}

    {#if policy}
      <p class="result">
        <strong>{t('policy.lastRun')}:</strong>
        {#if policy.enabled && policy.missing}<StatusIcon level="warning" />{/if}
        <PolicyResult {policy} />
      </p>
      {#if policy.blocked.length > 0}
        <div class="box warning">
          <StatusIcon level="warning" />
          <div>
            <p>{t('policy.blocked')}</p>
            <ul>
              {#each policy.blocked.slice(0, 10) as b (b.snapshot)}<li>{reasonText(blockedReason(b))}</li>{/each}
              {#if policy.blocked.length > 10}
                <li>{reasonText({ code: 'snapshot_more_blocked', params: { count: String(policy.blocked.length - 10) } })}</li>
              {/if}
            </ul>
          </div>
        </div>
      {/if}
    {/if}

    {#if error}
      <div class="box" role="alert">
        <StatusIcon level="critical" />
        <div>
          <p>{error.text}</p>
          {#if error.detail}<p class="small" lang="en">{error.detail}</p>{/if}
        </div>
      </div>
    {/if}

    <div class="buttons">
      <button type="submit" class="primary" disabled={busy || !dirty || !!badClass || empty} aria-busy={busy} aria-describedby={unchanged ? `${uid}-unchanged` : undefined}>
        {busy ? t('action.running') : t('policy.save')}
      </button>
      {#if unchanged}<span id="{uid}-unchanged" class="small muted">{t('policy.noChanges')}</span>{/if}
      {#if policy}
        <button type="button" class="secondary" onclick={remove} disabled={busy}>{t('policy.remove.button')}</button>
      {/if}
      {#if notice}<span role="status"><StatusIcon level="good" /> {notice()}</span>{/if}
    </div>
  </form>
{/if}

<ConfirmDialog bind:this={dialog} />
<UnmanagedDialog bind:this={unmanagedDialog} {dataset} onDone={unmanagedDone} />

<style>
  p {
    margin: 0 0 0.75rem;
  }

  .switch {
    display: flex;
    flex-wrap: wrap;
    gap: 0.25rem 0.75rem;
    align-items: center;
    margin-bottom: 0.75rem;
  }

  .switch label {
    display: inline-flex;
    gap: 0.5rem;
    align-items: center;
    font-weight: 600;
  }

  .classes {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(12rem, 1fr));
    gap: 0.75rem;
    margin-bottom: 0.75rem;
  }

  .class {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    padding: 0.6rem 0.8rem;
    border: 1px solid var(--border);
    border-radius: 8px;
  }

  .class label {
    font-weight: 600;
  }

  .keep {
    display: flex;
    gap: 0.5rem;
    align-items: center;
  }

  .keep input {
    width: 5rem;
  }

  .keep input[aria-invalid='true'] {
    border-color: var(--status-critical);
  }

  .result {
    overflow-wrap: anywhere;
  }

  .box {
    display: flex;
    gap: 0.5rem;
    align-items: flex-start;
    margin: 0 0 0.75rem;
    padding: 0.6rem 0.9rem;
    border: 1px solid var(--border);
    border-left: 4px solid var(--status-critical);
    border-radius: 8px;
    overflow-wrap: anywhere;
  }

  .box.warning {
    border-left-color: var(--status-warning);
  }

  .box .buttons {
    margin-top: 0.5rem;
  }

  .box p,
  .box ul {
    margin: 0;
  }

  .box ul {
    padding-left: 1.2rem;
  }

  .buttons {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem 0.75rem;
    align-items: center;
  }

  .secondary {
    padding: 0.55rem 1rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
  }

  button:disabled {
    cursor: not-allowed;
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
</style>
