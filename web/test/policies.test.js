// SPDX-License-Identifier: AGPL-3.0-only

// Tests of the policies for automatic snapshots; the rules mirror
// internal/zfs/policies.go.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ApiError } from '../src/lib/api';
import { blockedReason, classes, defaultKeep, isManaged, isUnmanaged, keepProblem, noClass, policyLevel, runReason } from '../src/lib/policies';

globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
const { i18n, t } = await import('../src/lib/i18n.svelte');
const { reasonText } = await import('../src/lib/alertText');
const { datasetFailure } = await import('../src/lib/datasetText');

const keep = (more) => ({ hourly: 0, daily: 0, weekly: 0, monthly: 0, ...more });

test('the numbers to keep', () => {
  assert.equal(keepProblem(defaultKeep), null);
  assert.equal(keepProblem(keep({ hourly: 999 })), null);
  for (const bad of [-1, 1000, 1.5, null, NaN, undefined]) assert.equal(keepProblem(keep({ weekly: bad })), 'weekly', String(bad));
  assert.equal(noClass(true, keep()), true);
  assert.equal(noClass(false, keep()), false);
  assert.equal(noClass(true, keep({ daily: 1 })), false);
});

const policy = { id: '0123456789abcdef', dataset: 'tank/a', enabled: true, keep: defaultKeep, next: {}, last_run: null, missing: false, blocked: [], orphaned: false };

test('the state of a policy', () => {
  assert.equal(policyLevel(policy), 'good');
  assert.equal(policyLevel({ ...policy, enabled: false }), 'off');
  assert.equal(policyLevel({ ...policy, missing: true }), 'warning');
  assert.equal(policyLevel({ ...policy, blocked: [{ snapshot: 'x', code: 'y' }] }), 'warning');
  assert.equal(policyLevel({ ...policy, orphaned: true, enabled: false }), 'warning');
});

test('which automatic snapshots are managed', () => {
  const snap = { automatic: true, classes: ['hourly'], policy: policy.id, dataset: 'tank/a' };
  assert.equal(isManaged(snap, [policy]), true);
  assert.equal(isManaged(snap, []), false);
  assert.equal(isManaged(snap, [{ ...policy, enabled: false }]), false);
  assert.equal(isManaged({ ...snap, policy: 'ffffffffffffffff' }, [policy]), false);
  assert.equal(isManaged({ ...snap, dataset: 'tank/clone' }, [policy]), false);
  assert.equal(isManaged({ ...snap, classes: [] }, [policy]), false);
  assert.equal(isManaged({ ...snap, automatic: false }, [policy]), false);

  assert.equal(isUnmanaged(snap, [policy]), false);
  assert.equal(isUnmanaged(snap, []), true); // removed
  assert.equal(isUnmanaged(snap, [{ ...policy, id: 'ffffffffffffffff' }]), true); // replaced
  assert.equal(isUnmanaged(snap, [{ ...policy, enabled: false }]), true);
  assert.equal(isUnmanaged(snap, null), false); // not loaded yet
  assert.equal(isUnmanaged({ ...snap, automatic: false }, []), false);
});

test('every result has a text in both languages', () => {
  const run = (code, detail) => runReason({ time: '', result: 'failed', classes: [], code, detail });
  for (const locale of ['en', 'de']) {
    i18n.locale = locale;
    const reasons = [
      ...['low_space', 'pool_not_online', 'pool_read_only', 'pool_not_found', 'action_in_progress', 'zfs_unavailable', 'zfs_command_failed', 'other'].map((c) => run(c, '4')),
      ...['snapshot_has_holds', 'snapshot_has_clones', 'other'].map((code) => blockedReason({ snapshot: 'tank/a@x', code })),
      { code: 'snapshot_more_blocked', params: { count: '3' } }, { code: 'snapshot_dataset_missing' },
    ];
    for (const r of reasons) {
      const text = reasonText(r);
      assert.ok(!text.includes('.reason.') && !/[{}]/.test(text), `${locale} ${r.code}: ${text}`);
    }
    for (const c of classes) for (const key of [`policy.class.${c}`, `policy.slot.${c}`]) assert.notEqual(t(key), key);
    for (const type of ['missing', 'retention', 'orphaned']) for (const kind of ['', 'cleared.', 'gone.']) assert.ok(!t(`alert.headline.${kind}snapshot_${type}`).startsWith('alert.'));
    const f = datasetFailure(new ApiError(400, 'invalid_keep_count', undefined, undefined, undefined, undefined, undefined, 'weekly'));
    assert.ok(f.text.startsWith(`${t('policy.class.weekly')}: `) && f.text.includes('999'), f.text);
  }
  i18n.locale = 'en';
  assert.equal(reasonText(run('low_space', '4')), 'Skipped: only 4 % of the pool is free; at least 5 % are needed.');
  assert.equal(reasonText(run('no_space', 'cannot create snapshot')), 'Failed: cannot create snapshot');
  assert.equal(reasonText({ code: 'temperature_high', params: { value: '60', limit: '55' } }).includes('60'), true);
});
