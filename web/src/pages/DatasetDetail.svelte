<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { onMount, tick } from 'svelte';
  import DatasetBadges from '../components/DatasetBadges.svelte';
  import DatasetDialog from '../components/DatasetDialog.svelte';
  import PolicySection from '../components/PolicySection.svelte';
  import SnapshotPanel from '../components/SnapshotPanel.svelte';
  import StatusIcon from '../components/StatusIcon.svelte';
  import TypedConfirmDialog from '../components/TypedConfirmDialog.svelte';
  import { ApiError } from '../lib/api';
  import { changeableName, fetchDataset, onMeansLz4, previewDataset, runDataset, shownProps, type DatasetDetail } from '../lib/datasets';
  import { propText, sourceText } from '../lib/datasetText';
  import { flash } from '../lib/flash.svelte';
  import { formatBytes, formatNumber } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { links, navigate } from '../lib/router.svelte';
  import type { DatasetSection } from '../lib/routes';
  import type { Snapshot } from '../lib/snapshots';

  let { name, section }: { name: string; section?: DatasetSection } = $props();

  let detail = $state<DatasetDetail | null>(null);
  let error = $state<string | null>(null);
  let notice = $state<string | null>(null);
  let warning = $state<string | undefined>();
  let dialog = $state<DatasetDialog | null>(null);
  let destroyDialog = $state<TypedConfirmDialog | null>(null);
  let snapshots = $state<SnapshotPanel | null>(null);
  let snapshotSection = $state<HTMLElement | null>(null);
  let policySection = $state<HTMLElement | null>(null);
  let snapshotList = $state.raw<Snapshot[]>([]);
  let gone = false; // destroyed here; the page changes

  async function load(): Promise<void> {
    try {
      detail = await fetchDataset(name);
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.code : 'network';
    }
  }

  onMount(() => {
    void load();
  });

  // Reload when the live list reports a change of this dataset.
  const liveKey = $derived(live.datasets ? JSON.stringify(live.datasets.datasets.find((d) => d.name === name) ?? null) : '');
  let last = '';
  $effect(() => {
    if (last !== '' && liveKey !== '' && liveKey !== last && !gone) void load();
    if (liveKey !== '') last = liveKey;
  });

  // A link to a section: go there, and again once the list of snapshots has
  // made the page longer.
  const toSnapshots = () => snapshotSection?.scrollIntoView();
  const toSection = () => (section === 'policy' ? policySection : section === 'snapshots' ? snapshotSection : null)?.scrollIntoView();
  $effect(toSection);
  let listed = false;
  function loaded(list: Snapshot[]): void {
    snapshotList = list;
    if (!listed) void tick().then(toSection);
    listed = true;
  }

  function destroy(): void {
    void destroyDialog?.show({
      title: t('dataset.destroy.title', { name }),
      name,
      typeName: t('dataset.destroy.typeName', { name }),
      submit: t('dataset.destroy.submit'),
      load: () => previewDataset('destroy', { dataset: name }),
      warnings: () => [t('dataset.destroy.dataLoss')],
      run: async (typed) => {
        await runDataset('destroy', { dataset: name }, typed);
        gone = true;
        flash.set(t('dataset.destroy.done', { name }));
        navigate(links.datasets);
      },
      help: { code: 'dataset_has_snapshots', label: t('dataset.destroy.toSnapshots'), open: toSnapshots },
    });
  }

  const size = (n: number | null | undefined) => (n === null || n === undefined ? t('value.notAvailable') : formatBytes(n));
  const parts = $derived(name.split('/'));
  const lz4 = $derived(onMeansLz4(live.pools, name));
  const readOnlyPool = $derived(live.pools?.pools.find((p) => p.name === parts[0])?.read_only ?? false);

  /** Why this dataset cannot be changed here, or null. */
  const locked = $derived.by(() => {
    if (!detail) return null;
    if (detail.type === 'volume') return t('dataset.volumeNote');
    if (!changeableName(name)) return t('dataset.nameNotSupported');
    return readOnlyPool ? t('action.error.pool_read_only') : null;
  });

  function done(text: string, message?: string): void {
    notice = text;
    warning = message;
    void load();
  }

  function start(open: () => void): void {
    notice = null;
    warning = undefined;
    open();
  }
</script>

<nav class="back" aria-label={t('dataset.pathLabel')}>
  <a href={links.datasets}>← {t('nav.datasets')}</a>
  {#each parts.slice(0, -1) as part, i (i)}
    <span class="muted" aria-hidden="true">/</span>
    <a href={links.dataset(parts.slice(0, i + 1).join('/'))}>{part}</a>
  {/each}
</nav>

<h1>
  <span>{name}</span>
  {#if detail}<DatasetBadges dataset={detail} />{/if}
</h1>

{#if notice}
  <div class="note" class:good={!warning} role="status">
    <StatusIcon level={warning ? 'warning' : 'good'} />
    <div>
      <span>{notice}</span>
      {#if warning}<span class="mono" lang="en">{warning}</span>{/if}
    </div>
  </div>
{/if}

{#if error === 'dataset_not_found'}
  <p>{t('dataset.error.dataset_not_found')}</p>
{:else if error}
  <p class="critical-text">{t('dataset.error.zfs_command_failed')}</p>
{/if}

{#if detail && error !== 'dataset_not_found'}
  {@const d = detail}
  {#if locked}
    <div class="note" role="note">
      <StatusIcon level="warning" />
      <span>{locked}</span>
    </div>
  {:else}
    <div class="buttons">
      <button type="button" class="primary" onclick={() => start(() => dialog?.edit(d))}>{t('dataset.edit.button')}</button>
      <button type="button" class="secondary" onclick={() => start(() => dialog?.create(name))}>
        {t('dataset.create.below')}
      </button>
      <button type="button" class="secondary danger" onclick={() => start(destroy)}>
        {t('dataset.destroy.button')}
      </button>
    </div>
  {/if}

  <section class="card">
    <h2>{t('dataset.space')}</h2>
    <dl>
      <dt title={t('dataset.tip.used')}>{t('dataset.used')}</dt>
      <dd>{size(d.used)}</dd>
      <dt title={t('dataset.tip.available')}>{t('dataset.available')}</dt>
      <dd>{size(d.available)}</dd>
      <dt title={t('dataset.tip.referenced')}>{t('dataset.referenced')}</dt>
      <dd>{size(d.referenced)}</dd>
      <dt title={t('dataset.tip.snapshots')}>{t('dataset.usedBySnapshots')}</dt>
      <dd>{size(d.used_by_snapshots)}</dd>
      <dt>{t('dataset.snapshotCount')}</dt>
      <dd>{d.snapshots === null ? t('dataset.snapshotsUnknown') : formatNumber(d.snapshots)}</dd>
      {#if d.type === 'volume'}
        <dt>{t('dataset.volsize')}</dt>
        <dd>{size(d.volsize)}</dd>
      {:else}
        <dt>{t('dataset.mounted')}</dt>
        <dd>{d.mounted ? t('value.yes') : t('value.no')}</dd>
      {/if}
    </dl>
  </section>

  <section class="card" bind:this={snapshotSection}>
    <div class="section-head">
      <h2>{t('dataset.snapshots')}</h2>
      {#if !locked}
        <button type="button" class="secondary" disabled={!snapshots?.canCreate()} onclick={() => start(() => snapshots?.create())}>
          {t('snapshot.create.button')}
        </button>
      {/if}
    </div>
    <SnapshotPanel bind:this={snapshots} of={name} onLoaded={loaded} />
  </section>

  {#if d.type !== 'volume' && changeableName(name)}
    <section class="card" bind:this={policySection}>
      <h2>{t('policy.title')}</h2>
      <PolicySection dataset={name} snapshots={snapshotList} onSnapshotsChanged={() => snapshots?.reload()} />
    </section>
  {/if}

  <section class="card">
    <h2>{t('dataset.properties')}</h2>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>{t('dataset.property')}</th>
            <th>{t('dataset.value')}</th>
            <th>{t('dataset.source')}</th>
          </tr>
        </thead>
        <tbody>
          {#each shownProps as key (key)}
            {@const p = d.properties.find((x) => x.name === key)}
            {#if p}
              <tr>
                <td>{t(`dataset.prop.${key}`)} <span class="muted mono">{key}</span></td>
                <td class="value">{propText(key, p.value, lz4)}</td>
                <td class:own={p.source === 'local'}>{sourceText(p)}</td>
              </tr>
            {/if}
          {/each}
        </tbody>
      </table>
    </div>
  </section>
{:else if !error}
  <p class="muted" aria-busy="true">{t('app.loading')}</p>
{/if}

<DatasetDialog bind:this={dialog} onDone={done} />
<TypedConfirmDialog bind:this={destroyDialog} />

<style>
  .back {
    display: flex;
    flex-wrap: wrap;
    gap: 0.35rem;
    margin: 0 0 0.5rem;
  }

  h1 {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.25rem 0.75rem;
    overflow-wrap: anywhere;
  }

  h1 span {
    min-width: 0;
  }

  h2 {
    margin: 0 0 0.75rem;
    font-size: 1.1rem;
  }

  .card {
    margin-bottom: 1rem;
    padding: 1.25rem;
  }

  .buttons {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem;
    margin-bottom: 1rem;
  }

  .section-head {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.5rem 1rem;
  }

  .secondary {
    padding: 0.55rem 1rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
  }

  .secondary.danger {
    border-color: var(--status-critical);
    color: var(--status-critical-text);
  }

  dl {
    display: grid;
    grid-template-columns: max-content 1fr;
    gap: 0.5rem 1.25rem;
    margin: 0;
  }

  dt {
    font-weight: 600;
  }

  dd {
    margin: 0;
  }

  .value {
    overflow-wrap: anywhere;
  }

  .own {
    font-weight: 600;
  }

  .note {
    display: flex;
    gap: 0.6rem;
    align-items: flex-start;
    margin-bottom: 1rem;
    padding: 0.75rem 1rem;
    border: 1px solid var(--border);
    border-left: 4px solid var(--status-warning);
    border-radius: 8px;
    background: var(--surface);
  }

  .note.good {
    border-left-color: var(--status-good);
  }

  .note div {
    display: flex;
    flex-direction: column;
    overflow-wrap: anywhere;
  }

  .mono {
    font-family: ui-monospace, monospace;
    font-size: 0.85rem;
  }

  .muted {
    color: var(--muted);
  }

  .critical-text {
    color: var(--status-critical-text);
  }
</style>
