<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { t } from '../lib/i18n.svelte';
  import { driveStatusLevel, type Drive } from '../lib/drives';
  import StatusIcon from './StatusIcon.svelte';

  // Health of a drive with icon and text; standby, no S.M.A.R.T. support
  // and unreadable data are shown instead of a health state. Unreadable data
  // gets the warning icon: the health is unknown, not good.
  let { drive }: { drive: Drive } = $props();
  const label = $derived(
    drive.smart.state === 'ok' ? t(`drive.health.${drive.health.state}`) : t(`drive.smart.${drive.smart.state}`),
  );
  const level = $derived(driveStatusLevel(drive));
</script>

<span class="badge" title={t(`drive.smartTip.${drive.smart.state}`)}>
  <StatusIcon {level} />
  <span>{label}</span>
</span>

<style>
  .badge {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    font-weight: 600;
    white-space: nowrap;
  }
</style>
