<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { onMount } from 'svelte';
  import AccountDialog from '../components/AccountDialog.svelte';
  import ConfirmDialog from '../components/ConfirmDialog.svelte';
  import MembersDialog from '../components/MembersDialog.svelte';
  import SmbPasswordDialog from '../components/SmbPasswordDialog.svelte';
  import StatusIcon from '../components/StatusIcon.svelte';
  import TypedConfirmDialog from '../components/TypedConfirmDialog.svelte';
  import { fetchAccounts, filesText, lockText, previewAccount, runAccount, type Account, type AccountList, type AccountObject, type Group } from '../lib/accounts';
  import { blockedText, errorText } from '../lib/datasetText';
  import { t } from '../lib/i18n.svelte';
  import { links } from '../lib/router.svelte';

  // Users and groups for the files of the NAS. Loaded when the page opens and
  // after every change.
  let list = $state.raw<AccountList | null>(null);
  let failed = $state(false);
  // Worked out where it is shown, to follow a change of the language.
  let notice = $state.raw<(() => string) | null>(null);
  let warning = $state<string | undefined>();
  let accountDialog = $state<AccountDialog | null>(null);
  let membersDialog = $state<MembersDialog | null>(null);
  let typedDialog = $state<TypedConfirmDialog | null>(null);
  let passwordDialog = $state<SmbPasswordDialog | null>(null);
  let confirmDialog = $state<ConfirmDialog | null>(null);
  let request = 0;

  // Why nobody can get a password for shares now.
  const smbReason = $derived(list?.smb_blocked ? blockedText(list.smb_blocked) : list?.smb_error ? errorText(list.smb_error) : null);
  const locked = $derived(failed || !list || !!list.error);

  async function load(): Promise<void> {
    const mine = ++request;
    try {
      const l = await fetchAccounts();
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

  function remove(object: AccountObject, a: Account | Group): void {
    notice = null;
    const name = a.name;
    const what = object === 'users' ? 'account' : 'account.group';
    void typedDialog?.show({
      title: t(`${what}.delete.title`, { name }),
      name,
      typeName: t('dataset.destroy.typeName', { name }),
      submit: t('account.delete.submit'),
      load: () => previewAccount(object, 'delete', { name }),
      onRefused: () => void load(),
      warnings: (p) => [
        t(`${what}.delete.files`, { number: p.number }),
        ...(p.smb ? [t('account.smb.deleteFirst')] : []),
        ...(p.smb_blocked ? [t('account.smb.deleteUntouched', { reason: blockedText(p.smb_blocked) })] : []),
        ...(p.files ? filesText(p.files) : []),
        ...(p.members?.length ? [t('account.group.delete.members', { names: p.members.join(', ') })] : []),
      ],
      run: async (typed) => {
        const res = await runAccount(object, 'delete', { name }, typed);
        done(() => t(`${what}.delete.done`, { name }), res.warning);
      },
    });
  }

  function setSmb(a: Account, enable: boolean): void {
    notice = null;
    const name = a.name;
    const what = enable ? 'enable' : 'disable';
    void confirmDialog?.show({
      title: t(`account.smb.${what}.title`, { name }),
      texts: [t(`account.smb.${what}.text`)],
      submit: t(`account.smb.${what}.submit`),
      run: async () => {
        const res = await runAccount('users', `smb-${what}`, { name });
        done(() => t(`account.smb.${what}.done`, { name }), res.warning);
      },
    });
  }

  function adopt(object: AccountObject, a: Account | Group): void {
    notice = null;
    const name = a.name;
    void confirmDialog?.show({
      title: t('account.adopt.title', { name }),
      texts: [t(object === 'users' ? 'account.adopt.text' : 'account.group.adopt.text')],
      submit: t('account.adopt.submit'),
      run: async () => {
        const res = await runAccount(object, 'adopt', { name });
        done(() => t('account.adopt.done', { name }), res.warning);
      },
    });
  }
</script>

{#snippet badge(a: Account | Group)}
  {#if a.kind === 'managed'}
    <span class="badge own" title={t('account.kind.managedTip')}>{t('account.kind.managed')}</span>
  {:else if a.kind === 'unconfirmed'}
    <span class="badge warn" title={t('account.kind.unconfirmedTip')}>{t('account.kind.unconfirmed')}</span>
  {:else}
    <span class="badge">{t('account.kind.other')}</span>
  {/if}
{/snippet}

{#snippet smb(u: Account)}
  {#if u.smb === 'enabled'}
    {t('account.smb.enabled')}
  {:else if u.smb === 'disabled'}
    <span class="badge warn">{t('account.smb.disabled')}</span>
  {:else if u.smb === 'none'}
    <span class="muted">{t('account.smb.none')}</span>
  {:else}
    –
  {/if}
{/snippet}

<h1>{t('nav.users')}</h1>
<p class="muted intro">{t('account.intro')}</p>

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
    {t('account.loadFailed')} <button type="button" class="plain" onclick={load}>{t('account.reload')}</button>
  </p>
{:else if list?.error}
  <p class="critical-text" role="alert"><StatusIcon level="critical" /> {errorText(list.error)}</p>
{/if}

{#if list === null}
  {#if !failed}<p class="muted" aria-busy="true">{t('app.loading')}</p>{/if}
{:else}
  <section aria-labelledby="users-heading">
    <div class="head">
      <h2 id="users-heading">{t('account.users')}</h2>
      <button type="button" class="primary" disabled={locked} onclick={() => ((notice = null), accountDialog?.show('user'))}>{t('account.create.title')}</button>
    </div>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>{t('account.name')}</th>
            <th>{t('account.displayName')}</th>
            <th class="numeric">UID</th>
            <th>{t('account.groups')}</th>
            <th>{t('account.smb')}</th>
            <th>{t('account.actions')}</th>
          </tr>
        </thead>
        <tbody>
          {#each list.users as u (u.name)}
            {@const lock = lockText(u)}
            <tr>
              <td class="name"><span class="mono">{u.name}</span> {@render badge(u)}</td>
              <td class="name">{u.display_name || '–'}</td>
              <td class="numeric">{u.uid}</td>
              <td class="names">{u.groups.join(', ') || '–'}</td>
              <td>{@render smb(u)}</td>
              <td>
                {#if u.editable}
                  <div class="actions">
                    <button type="button" disabled={locked} aria-label={t('account.rename.title', { name: u.name })} onclick={() => ((notice = null), accountDialog?.show('rename', u))}>
                      {t('account.rename.button')}
                    </button>
                    <button
                      type="button"
                      disabled={locked || !u.smb}
                      title={smbReason}
                      aria-describedby={smbReason ? 'smb-reason' : undefined}
                      aria-label={t('account.smb.password.title', { name: u.name })}
                      onclick={() => ((notice = null), passwordDialog?.show(u))}>
                      {t('account.smb.password.button')}
                    </button>
                    {#if !u.smb}
                      <button type="button" disabled title={smbReason} aria-describedby={smbReason ? 'smb-reason' : undefined} aria-label={t('account.smb.disable.title', { name: u.name })}>{t('account.smb.disable.submit')}</button>
                    {:else if u.smb === 'enabled'}
                      <button type="button" disabled={locked} aria-label={t('account.smb.disable.title', { name: u.name })} onclick={() => setSmb(u, false)}>{t('account.smb.disable.submit')}</button>
                    {:else if u.smb === 'disabled'}
                      <button type="button" disabled={locked} aria-label={t('account.smb.enable.title', { name: u.name })} onclick={() => setSmb(u, true)}>{t('account.smb.enable.submit')}</button>
                    {/if}
                    <button type="button" class="danger" disabled={locked} aria-label={t('account.delete.title', { name: u.name })} onclick={() => remove('users', u)}>
                      {t('account.delete.submit')}
                    </button>
                  </div>
                {:else if u.adoptable}
                  <div class="actions">
                    <button type="button" disabled={locked} aria-label={t('account.adopt.title', { name: u.name })} onclick={() => adopt('users', u)}>{t('account.adopt.submit')}</button>
                  </div>
                {:else}
                  <span class="small muted">{lock ?? t('account.readOnly')}</span>
                  {#if u.smb === 'enabled'}
                    <div class="actions">
                      <button type="button" disabled={locked} aria-label={t('account.smb.disable.title', { name: u.name })} onclick={() => setSmb(u, false)}>{t('account.smb.disable.submit')}</button>
                    </div>
                  {/if}
                {/if}
              </td>
            </tr>
          {:else}
            <tr><td colspan="6" class="muted">{t('account.none')}</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
    {#if list.smb_blocked}
      <p id="smb-reason" class="small">{t('account.smb.blocked', { reason: smbReason ?? '' })} <a href={links.shares}>{t('nav.shares')}</a></p>
    {:else if list.smb_error}
      <p id="smb-reason" class="critical-text" role="alert"><StatusIcon level="critical" /> {smbReason}</p>
    {/if}
  </section>

  <section aria-labelledby="groups-heading">
    <div class="head">
      <h2 id="groups-heading">{t('account.groups')}</h2>
      <button type="button" class="primary" disabled={locked} onclick={() => ((notice = null), accountDialog?.show('group'))}>{t('account.group.create.title')}</button>
    </div>
    <p class="small muted">{t('account.membersNote')}</p>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>{t('account.name')}</th>
            <th class="numeric">GID</th>
            <th>{t('account.members')}</th>
            <th>{t('account.actions')}</th>
          </tr>
        </thead>
        <tbody>
          {#each list.groups as g (g.name)}
            {@const all = list}
            <tr>
              <td class="name"><span class="mono">{g.name}</span> {@render badge(g)}</td>
              <td class="numeric">{g.gid}</td>
              <td class="names">{g.members.join(', ') || '–'}</td>
              <td>
                {#if g.editable}
                  <div class="actions">
                    <button type="button" disabled={locked} aria-label={t('account.members.title', { name: g.name })} onclick={() => ((notice = null), membersDialog?.show(g, all))}>
                      {t('account.members')}
                    </button>
                    <button type="button" class="danger" disabled={locked} aria-label={t('account.group.delete.title', { name: g.name })} onclick={() => remove('groups', g)}>
                      {t('account.delete.submit')}
                    </button>
                  </div>
                {:else if g.adoptable}
                  <div class="actions">
                    <button type="button" disabled={locked} aria-label={t('account.adopt.title', { name: g.name })} onclick={() => adopt('groups', g)}>{t('account.adopt.submit')}</button>
                  </div>
                {:else}
                  <span class="small muted">{t('account.readOnly')}</span>
                {/if}
              </td>
            </tr>
          {:else}
            <tr><td colspan="4" class="muted">{t('account.group.none')}</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
  </section>
{/if}

<AccountDialog bind:this={accountDialog} {list} onDone={done} />
<MembersDialog bind:this={membersDialog} onDone={done} onFailed={load} />
<SmbPasswordDialog bind:this={passwordDialog} onDone={done} />
<TypedConfirmDialog bind:this={typedDialog} />
<ConfirmDialog bind:this={confirmDialog} />

<style>
  .intro {
    max-width: 50rem;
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

  .name,
  .names {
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

  .badge.own {
    border-color: var(--green);
    color: var(--brand-text);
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
