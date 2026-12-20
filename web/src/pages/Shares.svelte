<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { onMount } from 'svelte';
  import NfsExports from '../components/NfsExports.svelte';
  import SambaSetupDialog from '../components/SambaSetupDialog.svelte';
  import ShareDialog from '../components/ShareDialog.svelte';
  import StatusIcon from '../components/StatusIcon.svelte';
  import TypedConfirmDialog from '../components/TypedConfirmDialog.svelte';
  import { errorText } from '../lib/datasetText';
  import { formatNumber } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { links } from '../lib/router.svelte';
  import { accessText, fetchShares, manualText, previewShare, problemText, runShare, type Share, type ShareList } from '../lib/shares';

  // Network shares: SMB on this tab, NFS on the other (NfsExports). Loaded when
  // the page opens and after every change.
  let { protocol = 'smb' }: { protocol?: 'smb' | 'nfs' } = $props();

  let list = $state.raw<ShareList | null>(null);
  let failed = $state(false);
  // Worked out where it is shown, to follow a change of the language.
  let notice = $state.raw<(() => string) | null>(null);
  let warning = $state<string | undefined>();
  let setupDialog = $state<SambaSetupDialog | null>(null);
  let shareDialog = $state<ShareDialog | null>(null);
  let typedDialog = $state<TypedConfirmDialog | null>(null);
  let request = 0;

  // Accounts or file systems that could not be read make a new choice wrong.
  const locked = $derived(failed || !list || !list.installed || list.setup !== 'ok' || !!list.error);

  async function load(): Promise<void> {
    const mine = ++request;
    try {
      const l = await fetchShares();
      if (mine !== request) return;
      list = l;
      failed = false;
    } catch {
      if (mine === request) failed = true;
    }
  }

  onMount(() => {
    if (protocol === 'smb') void load();
  });

  function done(text: () => string, code?: string): void {
    notice = text;
    warning = code;
    void load();
  }

  function open(l: ShareList, share?: Share): void {
    notice = null;
    void shareDialog?.show(l, share);
  }

  function remove(share: Share): void {
    notice = null;
    const name = share.name;
    void typedDialog?.show({
      title: t('share.delete.title', { name }),
      name,
      typeName: t('share.delete.typeName', { name }),
      submit: t('share.delete.submit'),
      load: () => previewShare('delete', { name }),
      onRefused: () => void load(),
      warnings: (p) => [
        t('share.delete.text', { path: share.path }),
        ...(p.connections > 0 ? [t('share.delete.connections', { count: formatNumber(p.connections) })] : []),
      ],
      run: async (typed) => {
        const res = await runShare('delete', { name }, typed);
        done(() => t('share.delete.done', { name }), res.warning);
      },
    });
  }
</script>

{#snippet hint(text: string)}
  <p class="hint small"><StatusIcon level="warning" /> <span>{text}</span></p>
{/snippet}

<h1>{t('nav.shares')}</h1>
<nav class="tabs" aria-label={t('share.tabs')}>
  <a href={links.shares} aria-current={protocol === 'smb' ? 'page' : undefined}>{t('share.tab.smb')}</a>
  <a href={links.sharesNfs} aria-current={protocol === 'nfs' ? 'page' : undefined}>{t('share.tab.nfs')}</a>
</nav>
{#if protocol === 'nfs'}
  <NfsExports />
{:else}
<p class="muted intro">{t('share.intro')}</p>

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
    {t('share.loadFailed')} <button type="button" class="plain" onclick={load}>{t('account.reload')}</button>
  </p>
{:else if list?.error}
  <p class="critical-text" role="alert"><StatusIcon level="critical" /> {errorText(list.error)}</p>
{/if}

{#if list === null}
  {#if !failed}<p class="muted" aria-busy="true">{t('app.loading')}</p>{/if}
{:else}
  {@const all = list}
  {#if !list.installed}
    <section class="panel" aria-labelledby="install-heading">
      <h2 id="install-heading">{t('share.install.title')}</h2>
      <p>{t('share.install.text')}</p>
      <pre class="mono">apt install samba</pre>
      <p class="small muted">{t('share.install.note')}</p>
      <button type="button" class="plain" onclick={load}>{t('share.checkAgain')}</button>
    </section>
  {:else}
    {#if list.setup === 'needed'}
      <section class="panel" aria-labelledby="setup-heading">
        <h2 id="setup-heading">{t('share.setup.title')}</h2>
        <p>{t('share.setup.text')}</p>
        {#if list.problems.length > 0}<p>{t('share.setup.blocked')}</p>{/if}
        <button type="button" class="primary" disabled={failed || list.problems.length > 0} onclick={() => ((notice = null), setupDialog?.show())}>{t('share.setup.open')}</button>
      </section>
    {:else if list.setup === 'manual'}
      <section class="panel" aria-labelledby="manual-heading">
        <h2 id="manual-heading">{t('share.manual.title')}</h2>
        <p>{list.reason ? manualText(list.reason) : ''} {t('share.manual.text')}</p>
        <pre class="mono">{list.include_line.trim()}</pre>
        <button type="button" class="plain" onclick={load}>{t('share.checkAgain')}</button>
      </section>
    {:else if list.setup === 'modified'}
      <p class="critical-text" role="alert"><StatusIcon level="critical" /> {errorText('shares_file_modified')}</p>
    {/if}
    {#if list.problems.length > 0}
      <section class="panel" aria-labelledby="problems-heading">
        <h2 id="problems-heading">{t('share.problems')}</h2>
        {#each list.problems as p (p.code + (p.detail ?? ''))}<p>{problemText(p)}</p>{/each}
        <button type="button" class="plain" onclick={load}>{t('share.checkAgain')}</button>
      </section>
    {/if}
    <p class="service">
      {#if list.service === null}
        {t('share.service.unknown')}
      {:else}
        <StatusIcon level={list.service.running ? 'good' : 'critical'} />
        {list.service.running ? t('share.service.running') : t('share.service.stopped')}
        {#if list.service.running && !list.service.enabled}<span class="small muted">{t('share.service.notEnabled')}</span>{/if}
      {/if}
    </p>
  {/if}

  {#if list.installed || list.shares.length > 0}
    <section aria-labelledby="shares-heading">
      <div class="head">
        <h2 id="shares-heading">{t('nav.shares')}</h2>
        <button type="button" class="primary" disabled={locked} onclick={() => open(all)}>{t('share.create.title')}</button>
      </div>
      <div class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>{t('share.name')}</th>
              <th>{t('share.dataset')}</th>
              <th>{t('share.access')}</th>
              <th>{t('share.directory')}</th>
              <th class="numeric">{t('share.connections')}</th>
              <th>{t('account.actions')}</th>
            </tr>
          </thead>
          <tbody>
            {#each list.shares as s (s.name)}
              <tr>
                <td class="name">
                  <span class="mono">{s.name}</span>
                  {#if s.read_only}<span class="badge">{t('share.readOnlyBadge')}</span>{/if}
                  {#if s.comment}<div class="small muted">{s.comment}</div>{/if}
                </td>
                <td class="name">
                  <a href={links.dataset(s.dataset)}>{s.dataset}</a>
                  <div class="mono small">{s.path}</div>
                  {#if !s.mounted && !list.error}{@render hint(t('share.notMounted'))}{/if}
                </td>
                <td class="name">
                  <ul class="access">
                    {#each s.access as a (a.type + a.name)}
                      <li>{accessText(a)}: {a.write && !s.read_only ? t('share.right.write') : t('share.right.read')}</li>
                    {/each}
                  </ul>
                  {#if s.missing.length > 0}{@render hint(t('share.missing', { names: s.missing.map(accessText).join(', ') }))}{/if}
                </td>
                <td class="name">
                  {#if s.root}
                    <span class="mono small">{s.root.owner}:{s.root.group} {s.root.mode}</span>
                    {#if s.root.acl}<div class="small muted">{t('share.root.acl')}</div>{/if}
                    {#if s.root.blocked.length > 0}
                      {@render hint(t('share.root.blocked', { names: s.root.blocked.map(accessText).join(', ') }))}
                      {#if s.root.commands.length > 0}
                        <details class="small">
                          <summary>{t('share.root.help')}</summary>
                          <p>{t('share.root.commands')}</p>
                          <pre class="mono">{s.root.commands.join('\n')}</pre>
                        </details>
                      {/if}
                    {/if}
                  {:else}
                    –
                  {/if}
                </td>
                <td class="numeric">{formatNumber(s.connections)}</td>
                <td>
                  <div class="actions">
                    <button type="button" disabled={locked} aria-label={t('share.update.title', { name: s.name })} onclick={() => open(all, s)}>{t('share.update.button')}</button>
                    <button type="button" class="danger" disabled={failed || !list.installed || list.setup !== 'ok'} aria-label={t('share.delete.title', { name: s.name })} onclick={() => remove(s)}>
                      {t('share.delete.submit')}
                    </button>
                  </div>
                </td>
              </tr>
            {:else}
              <tr><td colspan="6" class="muted">{t('share.none')}</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>
  {/if}

  {#if list.others.length > 0}
    <section aria-labelledby="others-heading">
      <div class="head"><h2 id="others-heading">{t('share.others')}</h2></div>
      <p class="small muted">{t('share.othersHint')}</p>
      <div class="table-wrap">
        <table>
          <thead>
            <tr><th>{t('share.name')}</th><th>{t('share.path')}</th></tr>
          </thead>
          <tbody>
            {#each list.others as o (o.name)}
              <tr>
                <td class="name"><span class="mono">{o.name}</span> {#if o.guest}<span class="badge warn">{t('share.guest')}</span>{/if}</td>
                <td class="name mono">{o.path || '–'}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>
  {/if}
{/if}

{/if}

<SambaSetupDialog bind:this={setupDialog} onDone={() => done(() => t('share.setup.done'))} onFailed={load} />
<ShareDialog bind:this={shareDialog} onDone={done} onFailed={load} />
<TypedConfirmDialog bind:this={typedDialog} />

<style>
  .intro {
    max-width: 50rem;
  }

  .tabs {
    display: flex;
    flex-wrap: wrap;
    gap: 0.25rem;
    margin: 0 0 1rem;
    border-bottom: 1px solid var(--border);
  }

  .tabs a {
    padding: 0.45rem 0.9rem;
    border: 1px solid transparent;
    border-bottom: none;
    border-radius: 6px 6px 0 0;
    color: var(--text);
    text-decoration: none;
  }

  .tabs a[aria-current='page'] {
    margin-bottom: -1px;
    border-color: var(--border);
    background: var(--surface);
    font-weight: 600;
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

  .badge.warn {
    border-color: var(--status-warning);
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
