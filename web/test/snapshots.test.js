// SPDX-License-Identifier: AGPL-3.0-only

// Tests of the snapshot list; the rules mirror
// internal/zfs/snapshotactions.go.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ApiError } from '../src/lib/api';
import { datasetLock, destroyBlock, shortName, snapshotKey, snapshotLock, snapshotNameProblem, snapshotRows } from '../src/lib/snapshots';

// The texts need a browser; these two are enough.
globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
const { i18n, t } = await import('../src/lib/i18n.svelte');
const { datasetFailure } = await import('../src/lib/datasetText');

test('snapshot names', () => {
  for (const ok of ['a', 'hamstor-20261213-101500', 'A_z.0:9-', '1', '.']) assert.equal(snapshotNameProblem('tank', ok, ['tank@x']), null, ok);
  assert.equal(snapshotNameProblem('tank', '', []), 'empty');
  for (const bad of ['-', '-r', '-f']) assert.equal(snapshotNameProblem('tank', bad, []), 'start', bad);
  for (const bad of ['a b', ' a', 'a@b', 'a#b', 'a/b', 'a\n', 'a\0', 'a;b', '$(id)', '`id`', 'a%b', 'a,b', 'ä', 'a|b', 'a&b', "a'"]) {
    assert.equal(snapshotNameProblem('tank', bad, []), 'chars', bad);
  }
  assert.equal(snapshotNameProblem('tank', 'a'.repeat(250), []), null);
  assert.equal(snapshotNameProblem('tank', 'a'.repeat(251), []), 'long');
  assert.equal(snapshotNameProblem('tank/a', 'x', ['tank@x', 'tank/a@x']), 'exists');
  assert.equal(shortName('tank/a@b'), 'b');
  // Kept for automatic snapshots.
  for (const bad of ['hamstor-auto-hourly-20261213-100000', 'hamstor-auto-']) assert.equal(snapshotNameProblem('tank', bad, []), 'reserved', bad);
  for (const ok of ['hamstor-automatic', 'manual-20261213-100000']) assert.equal(snapshotNameProblem('tank', ok, []), null, ok);
});

const snap = (name, createtxg, creation, more = {}) => ({
  name, dataset: name.split('@')[0], pool: name.split(/[/@]/)[0], createtxg, creation, used: 0, referenced: 0, holds: 0, clones: [], newest: false, automatic: false, classes: [], ...more,
});

test('newest first, by transaction within a pool', () => {
  const list = [
    // The clock was set back between a and b.
    snap('tank/d@a', 10, '2026-12-02T00:00:00Z'), snap('tank/d@b', 20, '2026-12-01T00:00:00Z'), snap('tank/e@c', 15, '2026-12-05T00:00:00Z'),
    snap('other@z', 5, '2026-12-03T00:00:00Z'),
  ];
  const names = (...f) => snapshotRows(list, ...f).map((s) => s.name);
  assert.deepEqual(names('tank', 'all', ''), ['tank/d@b', 'tank/e@c', 'tank/d@a']);
  assert.deepEqual(names('all', 'tank/d', ''), ['tank/d@b', 'tank/d@a']);
  assert.deepEqual(names('all', 'all', ''), ['tank/e@c', 'other@z', 'tank/d@a', 'tank/d@b']);
  assert.deepEqual(names('all', 'all', ' D@A '), ['tank/d@a']);
  assert.deepEqual(names('other', 'tank/d', ''), []);
  list[0].automatic = true;
  assert.deepEqual(names('tank', 'all', '', 'automatic'), ['tank/d@a']);
  assert.deepEqual(names('tank', 'all', '', 'manual'), ['tank/d@b', 'tank/e@c']);
  // Without an active policy: not the one of tank/d, but that of tank/e.
  Object.assign(list[0], { classes: ['daily'], policy: 'p1' });
  Object.assign(list[2], { automatic: true, classes: ['daily'], policy: 'old' });
  const policies = [{ id: 'p1', dataset: 'tank/d', enabled: true }, { id: 'p2', dataset: 'tank/e', enabled: true }];
  assert.deepEqual(names('tank', 'all', '', 'unmanaged', policies), ['tank/e@c']);
  assert.deepEqual(names('tank', 'all', '', 'automatic', policies), ['tank/e@c', 'tank/d@a']);
  assert.deepEqual(names('tank', 'all', '', 'unmanaged', null), []);
  assert.equal(list[0].name, 'tank/d@a'); // the list itself is not sorted
});

test('what has no actions, and why', () => {
  const fs = { name: 'tank/d', type: 'filesystem', pool: 'tank' };
  const pools = (read_only) => ({ pools: [{ name: 'tank', read_only }] });
  assert.equal(datasetLock(fs, pools(false)), null);
  assert.equal(datasetLock(fs, null), null);
  assert.equal(datasetLock(fs, pools(true)), 'pool_read_only');
  assert.equal(datasetLock({ ...fs, type: 'volume' }, pools(false)), 'volume');
  assert.equal(datasetLock({ ...fs, name: 'tank/a b' }, pools(false)), 'name');
  assert.equal(snapshotLock(snap('tank/d@x y', 1, ''), fs, pools(false)), 'name');
  assert.equal(snapshotLock(snap('tank/d@x', 1, ''), fs, pools(false)), null);
  assert.equal(snapshotLock(snap('tank/d@hamstor-auto-x', 1, ''), fs, pools(false)), null); // an automatic one can be destroyed
  assert.equal(destroyBlock(snap('a@b', 1, '')), null);
  assert.equal(destroyBlock(snap('a@b', 1, '', { holds: 1, clones: ['c'] })), 'holds');
  assert.equal(destroyBlock(snap('a@b', 1, '', { clones: ['c'] })), 'clones');
});

test('the list is loaded again when a revision changes', () => {
  const status = (rev, used = 1, more = {}) => ({
    available: true, datasets: [{ name: 'a', snapshots: 1, snapshot_rev: rev, used }, { name: 'b', snapshots: 0, snapshot_rev: 'x' }], ...more,
  });
  assert.equal(snapshotKey(null), '');
  assert.equal(snapshotKey(status('1')), snapshotKey(status('1', 2)));
  assert.notEqual(snapshotKey(status('1')), snapshotKey(status('2')));
  assert.equal(snapshotKey(status('1'), 'b'), snapshotKey(status('2'), 'b'));
  assert.notEqual(snapshotKey(status('1'), 'b'), snapshotKey(status('1', 1, { error: 'command_failed' }), 'b'));
});

test('every error and note has a text in both languages', () => {
  for (const locale of ['en', 'de']) {
    i18n.locale = locale;
    for (const code of [
      'invalid_snapshot_name', 'snapshot_exists', 'snapshot_not_found', 'snapshot_has_holds', 'snapshot_has_clones', 'snapshot_not_newest', 'newer_bookmarks',
      'snapshot_name_reserved', 'policy_not_found', 'policy_save_failed', 'policy_without_class',
    ]) {
      const f = datasetFailure(new ApiError(409, code, undefined, 'tank/x'));
      assert.ok(f.text !== t('action.error.generic') && !f.text.includes('.error.'), `${locale} ${code}`);
      assert.equal(f.code, code);
      assert.equal(f.detail, 'tank/x');
    }
    for (const key of [
      'lock.volume', 'lock.name', 'lock.pool_read_only', 'block.holds', 'block.clones',
      'nameProblem.empty', 'nameProblem.start', 'nameProblem.chars', 'nameProblem.long', 'nameProblem.exists', 'nameProblem.reserved',
      'destroy.title', 'destroy.submit', 'destroy.done', 'rollback.title', 'rollback.submit', 'rollback.done',
    ]) {
      assert.notEqual(t(`snapshot.${key}`), `snapshot.${key}`);
    }
    // The way out is the list, no longer the zfs command.
    const { text } = datasetFailure(new ApiError(409, 'dataset_has_snapshots'));
    assert.ok(text.includes('Snapshots') && !text.includes('zfs'), text);
  }
  i18n.locale = 'en';
});
