<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { onMount } from 'svelte';
  import { formatBytes, formatDateTime, formatNumber } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { isUnmanaged } from '../lib/policies';
  import { links } from '../lib/router.svelte';
  import {
    datasetLock,
    destroyBlock,
    fetchSnapshots,
    previewSnapshot,
    runSnapshot,
    shortName,
    snapshotKey,
    snapshotLock,
    snapshotRows,
    type Snapshot,
    type SnapshotKind,
  } from '../lib/snapshots';
  import CreateSnapshotDialog from './CreateSnapshotDialog.svelte';
  import StaleLabel from './StaleLabel.svelte';
  import StatusIcon from './StatusIcon.svelte';
  import TypedConfirmDialog from './TypedConfirmDialog.svelte';

  // The table of snapshots with its actions: those of one dataset (of), or
  // all with the filters of the page.
  let {
    of,
    pool = 'all',
    dataset = 'all',
    kind = 'all',
    search = '',
    onLoaded,
  }: { of?: string; pool?: string; dataset?: string; kind?: SnapshotKind; search?: string; onLoaded?: (list: Snapshot[]) => void } = $props();

  const firstRows = 200; // more on request: a long table is slow

  let list = $state.raw<Snapshot[] | null>(null);
  let failed = $state(false);
  let showAll = $state(false);
  // Worked out where it is shown, to follow a change of the language.
  let notice = $state.raw<(() => string) | null>(null);
  let warning = $state<string | undefined>();
  let createDialog = $state<CreateSnapshotDialog | null>(null);
  let confirmDialog = $state<TypedConfirmDialog | null>(null);
  // After an action, the list is old until it was loaded again.
  let outdated = $state(false);
  let request = 0;

  const datasets = $derived(new Map((live.datasets?.datasets ?? []).map((d) => [d.name, d])));
  const policies = $derived(live.policies?.policies ?? null);
  const rows = $derived(snapshotRows(list ?? [], pool, dataset, search, kind, policies));
  const shown = $derived(showAll ? rows : rows.slice(0, firstRows));
  const stale = $derived(live.datasets?.stale_since);
  /** Where a snapshot can be created. */
  const targets = $derived(
    [...datasets.values()].filter((d) => (!of || d.name === of) && datasetLock(d, live.pools) === null).map((d) => d.name),
  );
  const existing = $derived((list ?? []).map((s) => s.name));

  async function load(): Promise<void> {
    const mine = ++request;
    try {
      const l = await fetchSnapshots(of);
      if (mine !== request) return;
      list = l;
      failed = false;
      outdated = false;
      onLoaded?.(l);
    } catch {
      if (mine === request) failed = true;
    }
  }

  onMount(() => {
    void load();
  });

  // Load again when the live data reports a change, or after a lost connection.
  const key = $derived(live.connection === 'open' ? snapshotKey(live.datasets, of) : '');
  let last = '';
  $effect(() => {
    if (key === '') {
      if (live.connection === 'lost') last = 'lost';
      return;
    }
    if (last !== '' && key !== last) void load();
    last = key;
  });

  function done(text: () => string, message?: string): void {
    notice = text;
    warning = message;
    reload();
  }

  export function reload(): void {
    outdated = true;
    void load();
  }

  export function canCreate(): boolean {
    return targets.length > 0;
  }

  export function create(): void {
    notice = null;
    void createDialog?.show(of ?? dataset);
  }

  function confirm(action: 'destroy' | 'rollback', s: Snapshot): void {
    notice = null;
    const name = s.name;
    void confirmDialog?.show({
      title: t(`snapshot.${action}.title`, { name }),
      name,
      typeName: t('dataset.destroy.typeName', { name }),
      submit: t(`snapshot.${action}.submit`),
      load: () => previewSnapshot(action, { snapshot: name }),
      onRefused: reload,
      warnings: (p) => {
        const time = formatDateTime(p.creation ?? s.creation);
        if (action === 'destroy') return [t('snapshot.destroy.dataLoss'), t('snapshot.created.at', { time })];
        return [t('snapshot.rollback.dataLoss', { dataset: s.dataset, time }), t('snapshot.rollback.programs'), t('snapshot.rollback.final')];
      },
      run: async (typed) => {
        const res = await runSnapshot(action, { snapshot: name }, typed);
        done(() => t(`snapshot.${action}.done`, { name }), res.warning);
      },
    });
  }

  const size = (n: number | null) => (n === null ? '–' : formatBytes(n));
</script>

{#if notice}
  <div class="notice" class:warning={!!warning} role="status">
    <StatusIcon level={warning ? 'warning' : 'good'} />
    <div>
      <span>{notice()}</span>
      {#if warning}<span class="mono" lang="en">{warning}</span>{/if}
    </div>
  </div>
{/if}

{#if failed}
  <p class="critical-text" role="alert"><StatusIcon level="critical" /> {t('dataset.snapshotsUnknown')}</p>
{/if}

{#if list === null}
  {#if !failed}<p class="muted" aria-busy="true">{t('app.loading')}</p>{/if}
{:else if list.length === 0}
  {#if !failed}<p class="muted">{t('snapshot.none')}</p>{/if}
{:else}
  <StaleLabel time={stale} />
  <p class="small muted">{t('snapshot.newestOnly')}</p>
  <div class="table-wrap" class:stale={!!stale || failed}>
    <table>
      <thead>
        <tr>
          <th>{t('snapshot.name')}</th>
          <th>{t('snapshot.created')}</th>
          <th class="numeric" title={t('snapshot.tip.used')}>{t('dataset.used')}</th>
          <th class="numeric" title={t('snapshot.tip.referenced')}>{t('dataset.referenced')}</th>
          <th class="numeric" title={t('snapshot.tip.holds')}>{t('snapshot.holds')}</th>
          <th title={t('snapshot.tip.clones')}>{t('snapshot.clones')}</th>
          <th>{t('snapshot.actions')}</th>
        </tr>
      </thead>
      <tbody>
        {#each shown as s (s.name)}
          {@const lock = snapshotLock(s, datasets.get(s.dataset), live.pools)}
          {@const block = destroyBlock(s)}
          <tr>
            <td class="name">
              {#if of}{shortName(s.name)}{:else}<a href={links.datasetSnapshots(s.dataset)}>{s.dataset}</a><wbr />@{shortName(s.name)}{/if}
              {#if s.automatic}
                {@const unmanaged = isUnmanaged(s, policies)}
                {@const text = t(unmanaged ? 'snapshot.unmanaged' : 'snapshot.automatic') + (s.classes.length > 0 ? `: ${s.classes.map((c) => t(`policy.class.${c}`)).join(', ')}` : '')}
                {#if unmanaged && !of && datasets.get(s.dataset)?.type !== 'volume'}
                  <a class="badge unmanaged" href={links.datasetPolicy(s.dataset)} title={t('snapshot.tip.unmanagedLink')}>{text}</a>
                {:else}
                  <span class="badge" class:unmanaged title={t(unmanaged ? 'snapshot.tip.unmanaged' : 'snapshot.tip.automatic')}>{text}</span>
                {/if}
              {/if}
            </td>
            <td class="nowrap">{formatDateTime(s.creation)}</td>
            <td class="numeric">{size(s.used)}</td>
            <td class="numeric">{size(s.referenced)}</td>
            <td class="numeric">{s.holds > 0 ? formatNumber(s.holds) : '–'}</td>
            <td class="clones">{s.clones.join(', ') || '–'}</td>
            <td>
              {#if lock}
                <span class="small muted">{t(`snapshot.lock.${lock}`)}</span>
              {:else}
                <div class="actions">
                  <button
                    type="button"
                    class="danger"
                    disabled={!!block || failed || outdated}
                    aria-label={t('snapshot.destroy.title', { name: s.name })}
                    aria-describedby={block ? `block-${s.name}` : undefined}
                    onclick={() => confirm('destroy', s)}>{t('snapshot.destroy.submit')}</button
                  >
                  {#if s.newest}
                    <button
                      type="button"
                      disabled={failed || outdated}
                      aria-label={t('snapshot.rollback.title', { name: s.name })}
                      onclick={() => confirm('rollback', s)}>{t('snapshot.rollback.submit')}</button
                    >
                  {/if}
                </div>
                {#if block}<span id="block-{s.name}" class="small muted">{t(`snapshot.block.${block}`)}</span>{/if}
              {/if}
            </td>
          </tr>
        {:else}
          <tr><td colspan="7" class="muted">{t('list.noMatch')}</td></tr>
        {/each}
      </tbody>
    </table>
  </div>
  {#if shown.length < rows.length}
    <p>
      <button type="button" class="more" onclick={() => (showAll = true)}>{t('snapshot.showAll', { count: formatNumber(rows.length) })}</button>
    </p>
  {/if}
{/if}

<CreateSnapshotDialog bind:this={createDialog} datasets={targets} {existing} onDone={done} />
<TypedConfirmDialog bind:this={confirmDialog} />

<style>
  .notice {
    display: flex;
    gap: 0.5rem;
    align-items: center;
    margin-bottom: 1rem;
    padding: 0.75rem 1rem;
    border: 1px solid var(--border);
    border-left: 4px solid var(--status-good);
    border-radius: 8px;
  }

  .notice.warning {
    border-left-color: var(--status-warning);
  }

  .notice div {
    display: flex;
    flex-direction: column;
    overflow-wrap: anywhere;
  }

  .name {
    min-width: 10rem;
    overflow-wrap: anywhere;
  }

  .badge {
    display: inline-block;
    padding: 0.05rem 0.5rem;
    border: 1px solid var(--border);
    border-radius: 0.75rem; /* several lines on a phone */
    font-size: 0.75rem;
    font-weight: 600;
    line-height: 1.5;
  }

  .unmanaged {
    border: 1px dashed var(--text);
    color: var(--text);
  }

  .clones {
    min-width: 6rem;
    overflow-wrap: anywhere;
  }

  .nowrap {
    white-space: nowrap;
  }

  .actions {
    display: flex;
    gap: 0.4rem;
  }

  .actions button,
  .more {
    padding: 0.25rem 0.6rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
    white-space: nowrap;
  }

  .actions button.danger {
    border-color: var(--status-critical);
    color: var(--status-critical-text);
  }

  .actions button:disabled {
    cursor: not-allowed;
  }

  .mono {
    font-family: ui-monospace, monospace;
    font-size: 0.85rem;
  }

  .small {
    font-size: 0.85rem;
  }

  .muted {
    color: var(--muted);
  }

  .critical-text {
    color: var(--status-critical-text);
  }
</style>
