// SPDX-License-Identifier: AGPL-3.0-only

import { errorText } from './datasetText';
import { messages, t, type MessageKey } from './i18n.svelte';
import type { Alert, AlertReason, LogEvent } from './notifications';

/**
 * The text of a finding. Those of a drive use the texts of the drive pages.
 * Without a message of zfs, "message" is a code (messageOr in observe.go).
 */
export function reasonText(r: AlertReason): string {
  const own = r.code.startsWith('snapshot_') || r.code.startsWith('memory_') || ['pool_state', 'device_errors', 'data_errors', 'smart_no_data', 'smart_error'].includes(r.code);
  const message = r.params?.message;
  const params = message ? { ...r.params, message: errorText(message) ?? message } : r.params;
  return t(`${own ? 'alert' : 'drive'}.reason.${r.code}` as MessageKey, params);
}

/**
 * The phrase for an alert as in the mails (headline in
 * internal/notify/text.go), split at the name of the object, which is shown
 * as a link. An event of the log passes its type: what was resolved or is no
 * longer present has a phrase of its own.
 */
export function headlineParts(alert: Alert, event?: LogEvent['type']): [string, string] {
  const single = alert.reasons.length === 1 ? alert.reasons[0] : undefined;
  let key = `alert.headline.${alert.type}`;
  if (event === 'cleared' || event === 'gone') {
    key = `alert.headline.${event}.${alert.type}`;
  } else if (single && `alert.headline.reason.${single.code}` in messages.en) {
    key = `alert.headline.reason.${single.code}`;
  }
  // Without the object, its placeholder stays in the text.
  const text = t(key as MessageKey, single ? single.params : { count: alert.reasons.length });
  const [before, ...after] = text.split('{object}');
  return [before, after.join('{object}')];
}
