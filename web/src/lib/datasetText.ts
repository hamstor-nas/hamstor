// SPDX-License-Identifier: AGPL-3.0-only

// Texts for datasets, snapshots, accounts and shares: property values, warnings and
// errors.

import { reasonText } from './accounts';
import { ApiError } from './api';
import { isSizeProp, type Property } from './datasets';
import { formatBytes } from './format';
import { t, type MessageKey } from './i18n.svelte';
import { clientText } from './nfs';
import { manualText, problemText, targetText, type SmbBlocked } from './shares';

/**
 * A value for display: sizes with a unit, everything else as zfs has it.
 * lz4 is onMeansLz4 for the pool; it names the algorithm of compression=on.
 */
export function propText(name: string, value: string, lz4: boolean): string {
  if (name === 'compression' && value === 'on' && lz4) return 'on (lz4)';
  if (isSizeProp(name) && value === 'none') return t('dataset.notSet');
  if ((isSizeProp(name) || name === 'recordsize') && /^[0-9]+$/.test(value)) return formatBytes(Number(value));
  return value;
}

export function sourceText(p: Property): string {
  return p.source === 'inherited' ? t('dataset.source.inherited', { name: p.from ?? '?' }) : t(`dataset.source.${p.source}`);
}

/** Codes with a text for datasets; the second list shares the pool texts. */
const ownErrors = [
  'invalid_dataset_name',
  'dataset_not_found',
  'parent_not_found',
  'dataset_exists',
  'volume_not_supported',
  'invalid_property',
  'invalid_property_value',
  'no_changes',
  'quota_below_used',
  'no_space',
  'key_not_loaded',
  'dataset_is_pool_root',
  'dataset_has_children',
  'dataset_has_snapshots',
  'dataset_protected',
  'dataset_busy',
  'protection_unknown',
  'confirmation_mismatch',
  'invalid_mountpoint',
  'mountpoint_not_empty',
  'mountpoint_in_use',
  'zfs_action_timeout',
  'zfs_command_failed',
  'dataset_shared',
  'shares_unknown',
];
const sharedErrors = [
  'csrf_token_invalid',
  'cross_origin_request',
  'pool_suspended',
  'pool_read_only',
  'pool_not_found',
  'action_in_progress',
  'zfs_unavailable',
  'zfs_action_failed',
  'confirmation_required',
];

const snapshotErrors = [
  'invalid_snapshot_name',
  'snapshot_exists',
  'snapshot_not_found',
  'snapshot_has_holds',
  'snapshot_has_clones',
  'snapshot_not_newest',
  'newer_bookmarks',
  'snapshot_name_reserved',
  'policy_not_found',
  'policy_save_failed',
  'policy_without_class',
  'policy_disabled',
  'policy_changed',
  'preview_outdated',
  'no_snapshots_selected',
  'invalid_keep_count',
];

const accountErrors = [
  'accounts_failed',
  'account_registry_unreadable',
  'account_registry_save_failed',
  'invalid_account_name',
  'account_name_reserved',
  'account_name_taken',
  'invalid_display_name',
  'invalid_number',
  'number_taken',
  'number_check_failed',
  'no_free_number',
  'number_not_confirmed',
  'account_preview_outdated',
  'user_not_found',
  'group_not_found',
  'account_not_managed',
  'account_not_adoptable',
  'account_no_changes',
  'user_busy',
  'private_group_in_use',
  'group_is_primary',
  'account_files_locked',
  'account_command_failed',
  'account_command_timeout',
];

const shareErrors = [
  'shares_failed',
  'share_datasets_unknown',
  'samba_not_installed',
  'samba_not_set_up',
  'shares_file_modified',
  'smb_conf_manual',
  'samba_config_invalid',
  'samba_config_conflict',
  'samba_already_set_up',
  'invalid_share_name',
  'share_name_reserved',
  'share_name_taken',
  'invalid_share_comment',
  'invalid_share_access',
  'share_access_unknown',
  'share_not_found',
  'dataset_not_shareable',
  'share_no_changes',
  'share_write_failed',
  'samba_restart_failed',
  'samba_not_running',
  'samba_reload_failed',
  'smb_state_unknown',
  'smb_password_not_set',
  'smb_password_too_short',
  'smb_password_too_long',
  'smb_password_invalid',
  'smb_command_failed',
  'smb_sessions_open',
  'smb_entry_untouched',
  'used_by_share',
  'nfs_not_installed',
  'nfs_not_set_up',
  'nfs_file_modified',
  'nfs_config_conflict',
  'nfs_already_set_up',
  'nfs_exports_unreadable',
  'export_not_found',
  'dataset_exported_elsewhere',
  'invalid_nfs_client',
  'export_no_changes',
  'nfs_export_failed',
  'nfs_restart_failed',
  'nfs_rollback_failed',
  'nfs_public_write_unconfirmed',
  'nfs_not_running',
  'nfs_mask_failed',
];

export interface Failure {
  code: string;
  text: string;
  /** Names that block the action, or a message of zfs. */
  detail?: string;
  /** Which properties were changed nevertheless. */
  applied?: string;
}

function propertyLabel(err: ApiError): string {
  return t(`${err.code === 'invalid_keep_count' ? 'policy.class' : 'dataset.prop'}.${err.property}` as MessageKey);
}

/** The text of an error code, or null. */
export function errorText(code: string): string | null {
  if (ownErrors.includes(code)) return t(`dataset.error.${code}` as MessageKey);
  if (snapshotErrors.includes(code)) return t(`snapshot.error.${code}` as MessageKey);
  if (accountErrors.includes(code)) return t(`account.error.${code}` as MessageKey);
  if (shareErrors.includes(code)) return t(`share.error.${code}` as MessageKey);
  return sharedErrors.includes(code) ? t(`action.error.${code}` as MessageKey) : null;
}

/** Why there are no passwords for network shares. */
export function blockedText(b: SmbBlocked): string {
  if (b.problems?.length) return b.problems.map(problemText).join(' ');
  if (b.code === 'samba_config_invalid') return problemText({ code: 'configuration_invalid', detail: b.message });
  return errorText(b.code) ?? b.code;
}

export function datasetFailure(err: unknown): Failure {
  if (!(err instanceof ApiError)) return { code: 'network', text: t('action.error.network') };
  const text = errorText(err.code) ?? t('action.error.generic');
  if (err.reason && (err.code === 'account_not_managed' || err.code === 'account_not_adoptable')) {
    return { code: err.code, text: `${text} ${reasonText(err.reason, err.detail)}` };
  }
  if (err.reason && err.code === 'dataset_not_shareable') return { code: err.code, text: `${text} ${targetText(err.reason)}` };
  if (err.reason && err.code === 'invalid_nfs_client') return { code: err.code, text: `${text} ${clientText(err.reason, err.detail)}` };
  if (err.reason && err.code === 'nfs_rollback_failed') return { code: err.code, text: `${text} ${errorText(err.reason) ?? err.reason}`, detail: err.detail };
  if (err.reason && err.code === 'smb_conf_manual') return { code: err.code, text: `${text} ${manualText(err.reason)}` };
  if (err.problems?.length) return { code: err.code, text: [text, ...err.problems.map(problemText)].join(' ') };
  return {
    code: err.code,
    text: err.property ? `${propertyLabel(err)}: ${text}` : text,
    detail: err.detail,
    applied: err.applied?.includes('smb_access')
      ? t('account.smb.alreadyRemoved')
      : err.applied?.length
        ? t('dataset.applied', { names: err.applied.join(', ') })
        : undefined,
  };
}
