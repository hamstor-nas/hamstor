// SPDX-License-Identifier: AGPL-3.0-only

// Tests of the automatic snapshots without their policy; the rules mirror
// internal/zfs/unmanaged.go.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ApiError } from '../src/lib/api';

globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
const { i18n } = await import('../src/lib/i18n.svelte');
const { datasetFailure } = await import('../src/lib/datasetText');
const { leftovers, skipText } = await import('../src/lib/unmanaged');

const snap = (name, more) => ({ name, dataset: name.split('@')[0], automatic: true, policy: 'old', classes: ['hourly'], ...more });

test('which snapshots are not from the current policy', () => {
  const list = [
    snap('tank/a@hamstor-auto-1'),
    snap('tank/a@hamstor-auto-2', { classes: [] }),
    snap('tank/a@hamstor-auto-3', { policy: 'now' }),
    snap('tank/a@manual-1', { automatic: false, policy: undefined }),
    snap('tank/a@hamstor-auto-look-alike', { automatic: false, policy: undefined }),
    snap('tank/b@hamstor-auto-1'),
    snap('tank/a@hamstor-auto-a b'),
  ];
  const names = (policy) => leftovers(list, 'tank/a', policy).map((s) => s.name.split('-').at(-1));
  assert.deepEqual(names({ id: 'now', enabled: true }), ['1', '2']);
  assert.deepEqual(names({ id: 'now', enabled: false }), ['1', '2']); // switched off, it is still theirs
  assert.deepEqual(names(null), ['1', '2', '3']);
  assert.deepEqual(names({ id: 'old', enabled: true }), ['3']);
});

test('every reason and error has a text in both languages', () => {
  for (const locale of ['en', 'de']) {
    i18n.locale = locale;
    for (const code of ['policy_changed', 'snapshot_not_found', 'snapshot_not_unmanaged', 'snapshot_classes_invalid', 'snapshot_not_attempted', 'snapshot_has_holds', 'snapshot_has_clones', 'zfs_action_failed']) {
      const text = skipText({ snapshot: 'tank/a@x', code });
      assert.ok(text.startsWith('x') && !text.includes('tank/a') && !/unmanaged\.|reason\.|[{}]/.test(text), `${locale} ${code}: ${text}`);
    }
    const generic = datasetFailure(new ApiError(409, 'nope')).text;
    for (const code of ['policy_disabled', 'policy_changed', 'preview_outdated', 'no_snapshots_selected', 'policy_not_found', 'confirmation_mismatch']) {
      const { text } = datasetFailure(new ApiError(409, code));
      assert.ok(text !== generic && !text.includes('.error.'), `${locale} ${code}`);
    }
  }
});
