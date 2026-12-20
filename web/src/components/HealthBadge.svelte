<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { t } from '../lib/i18n.svelte';
  import { asKnownHealth, healthLevel } from '../lib/pools';
  import StatusIcon from './StatusIcon.svelte';

  // ZFS state with icon, text and a short explanation as tooltip.
  let { health }: { health: string } = $props();
  const known = $derived(asKnownHealth(health));
</script>

<span class="badge" title={t(`health.tip.${known}`)}>
  <StatusIcon level={healthLevel(health)} />
  <span>{known}</span>
</span>

<style>
  .badge {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    font-weight: 600;
    white-space: nowrap;
    cursor: help;
  }
</style>
