<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { t } from '../lib/i18n.svelte';
  import type { DriveStatus } from '../lib/drives';
  import StatusIcon from './StatusIcon.svelte';

  // Notice when S.M.A.R.T. is not available or the drive list failed.
  let { status }: { status: DriveStatus } = $props();
</script>

{#if !status.available}
  <div id="notice-drives" tabindex="-1" class="notice" role="status">
    <StatusIcon level="unknown" />
    <div>
      <strong>{t('drives.unavailable')}</strong>
      <span>{t('drives.reason.smartctl_not_found')}</span>
    </div>
  </div>
{:else if status.error}
  <div id="notice-drives" tabindex="-1" class="notice critical" role="alert">
    <StatusIcon level="critical" />
    <span>{t('drives.listFailed')}</span>
  </div>
{/if}

<style>
  .notice {
    display: flex;
    align-items: flex-start;
    gap: 0.6rem;
    margin-bottom: 1rem;
    padding: 0.75rem 1rem;
    border: 1px solid var(--border);
    border-left: 4px solid var(--status-unknown);
    border-radius: 8px;
    background: var(--surface);
  }

  .notice div {
    display: flex;
    flex-direction: column;
  }

  .critical {
    border-left-color: var(--status-critical);
  }
</style>
