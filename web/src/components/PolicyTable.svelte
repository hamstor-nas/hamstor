<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { reasonText } from '../lib/alertText';
  import { formatNumber } from '../lib/format';
  import { t } from '../lib/i18n.svelte';
  import { live } from '../lib/live.svelte';
  import { classes, policyLevel, type Policy } from '../lib/policies';
  import { removal } from '../lib/policyRemoval';
  import { links } from '../lib/router.svelte';
  import ConfirmDialog from './ConfirmDialog.svelte';
  import PolicyResult from './PolicyResult.svelte';
  import StatusIcon from './StatusIcon.svelte';

  // All policies for automatic snapshots. They are changed on the page of
  // their dataset; one whose dataset is gone can be removed here.
  let dialog = $state<ConfirmDialog | null>(null);

  const policies = $derived(live.policies?.policies ?? []);
  const shownClasses = [...classes].reverse();

  async function remove(p: Policy): Promise<void> {
    const question = await removal(p);
    void dialog?.show(question);
  }
</script>

{#if policies.length > 0}
  <details open>
    <summary><h2>{t('policy.title')} ({formatNumber(policies.length)})</h2></summary>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>{t('snapshot.dataset')}</th>
            {#each shownClasses as c (c)}<th class="numeric">{t(`policy.class.${c}`)}</th>{/each}
            <th>{t('policy.lastRun')}</th>
          </tr>
        </thead>
        <tbody>
          {#each policies as p (p.id)}
            {@const level = policyLevel(p)}
            <tr class:off={level === 'off'}>
              <td class="name">
                {#if p.orphaned}{p.dataset}{:else}<a href={links.dataset(p.dataset)}>{p.dataset}</a>{/if}
                {#if !p.enabled}<span class="badge">{t('policy.off')}</span>{/if}
                {#if p.orphaned}<span class="badge warning">{t('policy.orphaned')}</span>{/if}
              </td>
              {#each shownClasses as c (c)}<td class="numeric">{p.keep[c] > 0 ? formatNumber(p.keep[c]) : '–'}</td>{/each}
              <td class="result">
                {#if p.orphaned}
                  <StatusIcon level="warning" />
                  {reasonText({ code: 'snapshot_dataset_missing' })}
                  <button type="button" onclick={() => void remove(p)} aria-label={t('policy.remove.title', { name: p.dataset })}>
                    {t('policy.remove.button')}
                  </button>
                {:else}
                  {#if level !== 'off'}<StatusIcon {level} />{/if}
                  <PolicyResult policy={p} />
                  {#if p.blocked.length > 0}<div>{t('policy.blockedCount', { count: formatNumber(p.blocked.length) })}</div>{/if}
                {/if}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  </details>
{/if}

<ConfirmDialog bind:this={dialog} />

<style>
  details {
    margin-bottom: 1.25rem;
  }

  summary {
    margin-bottom: 0.5rem;
    cursor: pointer;
  }

  h2 {
    display: inline;
    font-size: 1.1rem;
  }

  .name {
    min-width: 9rem;
    overflow-wrap: anywhere;
  }

  .result {
    min-width: 16rem;
    overflow-wrap: anywhere;
  }

  .result button {
    display: block;
    margin-top: 0.4rem;
    padding: 0.25rem 0.6rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
  }

  .off td {
    color: var(--muted);
  }

  .badge {
    display: inline-block;
    padding: 0.05rem 0.5rem;
    border: 1px solid var(--border);
    border-radius: 999px;
    color: var(--text);
    font-size: 0.75rem;
    font-weight: 600;
    line-height: 1.5;
    white-space: nowrap;
  }

  .badge.warning {
    border-color: var(--status-warning);
  }
</style>
