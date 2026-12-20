<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { onMount } from 'svelte';
  import { errorText } from '../lib/datasetText';
  import { t } from '../lib/i18n.svelte';
  import { fetchExports, hintText, maskCommand, noticeText, previewExport, rightText, runExport, type Export, type NfsList } from '../lib/nfs';
  import { links } from '../lib/router.svelte';
  import { problemText } from '../lib/shares';
  import ExportDialog from './ExportDialog.svelte';
  import NfsSetupDialog from './NfsSetupDialog.svelte';
  import StatusIcon from './StatusIcon.svelte';
  import TypedConfirmDialog from './TypedConfirmDialog.svelte';

  // NFS exports, the second tab of the page Shares. Loaded when it opens and
  // after every change.
  let list = $state.raw<NfsList | null>(null);
  let failed = $state(false);
  let notice = $state.raw<(() => string) | null>(null);
  let warning = $state<string | undefined>();
  let setupDialog = $state<NfsSetupDialog | null>(null);
  let exportDialog = $state<ExportDialog | null>(null);
  let typedDialog = $state<TypedConfirmDialog | null>(null);
  let request = 0;

  const locked = $derived(failed || !list || !list.installed || list.setup !== 'ok' || !!list.error || list.problems.length > 0);

  async function load(): Promise<void> {
    const mine = ++request;
    try {
      const l = await fetchExports();
      if (mine !== request) return;
      list = l;
      failed = false;
    } catch {
      if (mine === request) failed = true;
    }
  }

  onMount(() => {
    void load();
  });

  function done(text: () => string, code?: string): void {
    notice = text;
    warning = code;
    void load();
  }

  function open(l: NfsList, x?: Export): void {
    notice = null;
    void exportDialog?.show(l, x);
  }

  function remove(x: Export): void {
    notice = null;
    const name = x.dataset;
    void typedDialog?.show({
      title: t('nfs.delete.title', { name }),
      name,
      typeName: t('nfs.delete.typeName', { name }),
      submit: t('share.delete.submit'),
      load: () => previewExport('delete', { dataset: name }),
      onRefused: () => void load(),
      warnings: () => [t('nfs.delete.text', { path: x.path })],
      run: async (typed) => {
        const res = await runExport('delete', { dataset: name }, typed);
        done(() => t('nfs.delete.done', { name }), res.warning);
      },
    });
  }
</script>

{#snippet hint(text: string)}
  <p class="hint small"><StatusIcon level="warning" /> <span>{text}</span></p>
{/snippet}

<p class="muted intro">{t('nfs.intro')}</p>

{#if notice}
  <div class="notice" class:warning={!!warning} role="status">
    <StatusIcon level={warning ? 'warning' : 'good'} />
    <div>
      <span>{notice()}</span>
      {#if warning}<span class="small">{errorText(warning) ?? warning}</span>{/if}
    </div>
  </div>
{/if}
{#if failed}
  <p class="critical-text" role="alert">
    <StatusIcon level="critical" />
    {t('nfs.loadFailed')} <button type="button" class="plain" onclick={load}>{t('account.reload')}</button>
  </p>
{:else if list?.error}
  <p class="critical-text" role="alert"><StatusIcon level="critical" /> {errorText(list.error)}</p>
{/if}

{#if list === null}
  {#if !failed}<p class="muted" aria-busy="true">{t('app.loading')}</p>{/if}
{:else}
  {@const all = list}
  {#if !list.installed}
    <section class="panel" aria-labelledby="nfs-install-heading">
      <h2 id="nfs-install-heading">{t('nfs.install.title')}</h2>
      <p>{t('nfs.install.text')}</p>
      <pre class="mono">apt install nfs-kernel-server</pre>
      <p class="small muted">{t('nfs.install.note')}</p>
      <button type="button" class="plain" onclick={load}>{t('share.checkAgain')}</button>
    </section>
  {:else}
    {#if list.setup === 'needed'}
      <section class="panel" aria-labelledby="nfs-setup-heading">
        <h2 id="nfs-setup-heading">{t('nfs.setup.title')}</h2>
        <p>{t('nfs.setup.text')}</p>
        {#if list.problems.length > 0}<p>{t('share.setup.blocked')}</p>{/if}
        <button type="button" class="primary" disabled={failed || list.problems.length > 0} onclick={() => ((notice = null), setupDialog?.show())}>{t('share.setup.open')}</button>
      </section>
    {:else if list.setup === 'modified'}
      <p class="critical-text" role="alert"><StatusIcon level="critical" /> {errorText('nfs_file_modified')}</p>
    {/if}
    {#if list.problems.length > 0}
      <section class="panel" aria-labelledby="nfs-problems-heading">
        <h2 id="nfs-problems-heading">{t('nfs.problems')}</h2>
        {#each list.problems as p (p.code + (p.detail ?? ''))}<p>{problemText(p)}</p>{/each}
        <button type="button" class="plain" onclick={load}>{t('share.checkAgain')}</button>
      </section>
    {/if}
    <div class="service">
      <p>
        {#if list.service === null}
          {t('nfs.service.unknown')}
        {:else}
          <StatusIcon level={list.service.running ? 'good' : 'critical'} />
          {list.service.running ? t('nfs.service.running') : t('nfs.service.stopped')}
          {#if list.service.running && !list.service.enabled}<span class="small muted">{t('nfs.service.notEnabled')}</span>{/if}
        {/if}
      </p>
      {#if list.service?.running}
        <p class="small">
          {#if list.clients === null}
            {t('nfs.clientsUnknown')}
          {:else if list.clients.length === 0}
            {t('nfs.noClients')}
          {:else}
            {t('nfs.connected')}
            {#each list.clients as c, i (c.address + i)}{i > 0 ? ', ' : ' '}<span class="mono">{c.address}</span> (NFS 4.{c.minor || '?'}){/each}
          {/if}
        </p>
      {/if}
      {#if list.setup === 'ok' && list.helpers.length > 0}
        <details class="small">
          <summary>{t('nfs.helpers.summary', { names: list.helpers.join(', ') })}</summary>
          <p>{t('nfs.helpers.text')}</p>
          {#each list.helpers_used as u (u.code + u.detail)}<p>{noticeText(u)}</p>{/each}
          <p>{t('nfs.helpers.manual')}</p>
          <pre class="mono">{maskCommand}</pre>
        </details>
      {/if}
    </div>
  {/if}

  {#if list.installed || list.exports.length > 0}
    <section aria-labelledby="exports-heading">
      <div class="head">
        <h2 id="exports-heading">{t('nfs.exports')}</h2>
        <button type="button" class="primary" disabled={locked} onclick={() => open(all)}>{t('nfs.create.title')}</button>
      </div>
      <div class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>{t('share.dataset')}</th>
              <th>{t('nfs.clients')}</th>
              <th>{t('share.directory')}</th>
              <th>{t('account.actions')}</th>
            </tr>
          </thead>
          <tbody>
            {#each list.exports as x (x.dataset)}
              <tr>
                <td class="name">
                  <a href={links.dataset(x.dataset)}>{x.dataset}</a>
                  <div class="mono small">{x.path}</div>
                  {#if !x.mounted && !list.error}{@render hint(t('share.notMounted'))}{/if}
                  {#if x.smb.length > 0}{@render hint(t('nfs.alsoSmb', { names: x.smb.join(', ') }))}{/if}
                  {#if x.overlaps.length > 0}{@render hint(t('nfs.overlaps', { paths: x.overlaps.join(', ') }))}{/if}
                </td>
                <td class="name">
                  <ul class="access">
                    {#each x.clients as c (c.address)}
                      <li><span class="mono">{c.address}</span>: {rightText(c)}</li>
                    {/each}
                  </ul>
                  {#if x.public.length > 0}{@render hint(t('nfs.notice.nfs_client_public', { detail: x.public.join(', ') }))}{/if}
                </td>
                <td class="name">
                  {#if x.root}
                    <span class="mono small">{x.root.owner} ({x.root.uid}):{x.root.group} ({x.root.gid}) {x.root.mode}</span>
                    {#if x.root.acl}<div class="small muted">{t('share.root.acl')}</div>{/if}
                    {#each x.root.hints as h (h)}{@render hint(hintText(h))}{/each}
                  {:else}
                    –
                  {/if}
                </td>
                <td>
                  <div class="actions">
                    <button type="button" disabled={locked} aria-label={t('nfs.update.title', { name: x.dataset })} onclick={() => open(all, x)}>{t('share.update.button')}</button>
                    <button type="button" class="danger" disabled={failed || !list.installed || list.setup === 'modified'} aria-label={t('nfs.delete.title', { name: x.dataset })} onclick={() => remove(x)}>
                      {t('share.delete.submit')}
                    </button>
                  </div>
                </td>
              </tr>
            {:else}
              <tr><td colspan="4" class="muted">{t('nfs.none')}</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
      {#if list.exports.length > 0}
        <details class="small mount">
          <summary>{t('nfs.mount.summary')}</summary>
          <p>{t('nfs.mount.text')}</p>
          <pre class="mono">mount -t nfs4 {t('nfs.mount.server')}:{list.exports[0].path} /mnt</pre>
          <p>{t('nfs.mount.ids')}</p>
        </details>
      {/if}
    </section>
  {/if}

  {#if list.ids.length > 0}
    <section aria-labelledby="ids-heading">
      <div class="head"><h2 id="ids-heading">{t('nfs.ids.title')}</h2></div>
      <p class="small muted">{t('nfs.ids.text')}</p>
      <div class="table-wrap">
        <table>
          <thead>
            <tr><th>{t('nfs.ids.type')}</th><th>{t('share.name')}</th><th class="numeric">{t('nfs.ids.number')}</th></tr>
          </thead>
          <tbody>
            {#each list.ids as id (id.type + id.name)}
              <tr>
                <td>{id.type === 'group' ? t('nfs.ids.group') : t('nfs.ids.user')}</td>
                <td class="name"><span class="mono">{id.name}</span> {#if id.managed}<span class="badge">hamstor</span>{/if}</td>
                <td class="numeric mono">{id.number}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>
  {/if}

  {#if list.others.length > 0}
    <section aria-labelledby="nfs-others-heading">
      <div class="head"><h2 id="nfs-others-heading">{t('nfs.others')}</h2></div>
      <p class="small muted">{t('nfs.othersHint')}</p>
      <div class="table-wrap">
        <table>
          <thead>
            <tr><th>{t('share.path')}</th><th>{t('nfs.clients')}</th><th>{t('nfs.file')}</th></tr>
          </thead>
          <tbody>
            {#each list.others as o, i (o.file + o.path + i)}
              <tr>
                <td class="name mono">{o.path}</td>
                <td class="name mono small">{o.clients.join(' ') || '–'}</td>
                <td class="name mono small">{o.file}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>
  {/if}
{/if}

<NfsSetupDialog bind:this={setupDialog} onDone={(w) => done(() => t('nfs.setup.done'), w)} onFailed={load} />
<ExportDialog bind:this={exportDialog} onDone={done} onFailed={load} />
<TypedConfirmDialog bind:this={typedDialog} />

<style>
  .intro {
    max-width: 50rem;
  }

  .service {
    margin-bottom: 1.5rem;
  }

  .service p {
    margin: 0.25rem 0;
  }

  .service details,
  .mount {
    margin: 0.5rem 0 0;
    max-width: 50rem;
  }

  summary {
    cursor: pointer;
  }

  .numeric {
    text-align: right;
  }

  section + section {
    margin-top: 2rem;
  }

  .head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem 1rem;
    margin-bottom: 0.75rem;
  }

  h2 {
    margin: 0;
    font-size: 1.1rem;
  }

  .panel {
    margin: 0 0 1.5rem;
    padding: 1rem 1.25rem;
    border: 1px solid var(--border);
    border-left: 4px solid var(--status-warning);
    border-radius: 8px;
  }

  .panel h2 {
    margin-bottom: 0.5rem;
  }

  pre {
    margin: 0.5rem 0;
    padding: 0.6rem 0.8rem;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--bg);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }

  .hint {
    display: flex;
    gap: 0.4rem;
    align-items: flex-start;
    margin: 0.35rem 0 0;
    overflow-wrap: anywhere;
  }

  .access {
    margin: 0;
    padding: 0;
    list-style: none;
  }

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
    min-width: 8rem;
    overflow-wrap: anywhere;
  }

  .badge {
    display: inline-block;
    padding: 0.05rem 0.5rem;
    border: 1px solid var(--border);
    border-radius: 999px;
    font-size: 0.75rem;
    font-weight: 600;
    line-height: 1.5;
    white-space: nowrap;
  }


  .actions {
    display: flex;
    flex-wrap: wrap;
    gap: 0.4rem;
  }

  .actions button,
  .plain {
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

  button:disabled {
    cursor: not-allowed;
  }

  .mono {
    font-family: ui-monospace, monospace;
    font-size: 0.95em;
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
