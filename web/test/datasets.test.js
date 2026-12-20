// SPDX-License-Identifier: AGPL-3.0-only

// Tests of the dataset form and tree; the rules mirror
// internal/zfs/datasetplan.go.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ApiError } from '../src/lib/api';
import {
  changeableName, changedProps, datasetNameProblem, datasetWarnings, defaultMountpoint, editableProps, formValue, shownProps, initialForm, onMeansLz4, parseSize, sizeInput, treeRows, validValue,
} from '../src/lib/datasets';

// The texts need a browser; these two are enough.
globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
const { i18n, t } = await import('../src/lib/i18n.svelte');
const { datasetFailure, propText } = await import('../src/lib/datasetText');

test('names', () => {
  for (const ok of ['a', 'A_b-c.d:e', '-x', '1']) assert.equal(datasetNameProblem('tank', ok, ['tank']), null, ok);
  assert.equal(datasetNameProblem('tank', '', []), 'empty');
  for (const bad of ['.', '..', 'a/b', 'a b', 'a@s', 'a#b', 'ä', 'a\n', 'a;b', '$(id)', 'a%b', 'a=b']) {
    assert.equal(datasetNameProblem('tank', bad, []), 'chars', bad);
  }
  assert.equal(datasetNameProblem('tank', 'a'.repeat(250), []), null);
  assert.equal(datasetNameProblem('tank', 'a'.repeat(251), []), 'long');
  assert.equal(datasetNameProblem('tank/a', 'b', ['tank/a/b']), 'exists');
  assert.equal(changeableName('tank/a/b'), true);
  for (const bad of ['tank/with space', 'my pool', '', '-r', 'tank//a']) assert.equal(changeableName(bad), false, bad);
});

test('sizes', () => {
  assert.equal(parseSize('500M'), 500 * 2 ** 20);
  assert.equal(parseSize('8191P'), 8191 * 2 ** 50);
  for (const bad of ['', '0', '0G', '500', '1g', '1GB', '1.5G', '-1G', ' 1G', '1 G', '01G', '8192P', '1G\n', 'none']) {
    assert.equal(parseSize(bad), null, bad);
  }
  for (const [bytes, text] of [['10737418240', '10G'], ['1073741824', '1G'], ['1572864', '1536K'], ['1000', '1000'], ['none', 'none'], ['0', 'none']]) {
    assert.equal(sizeInput(bytes), text);
  }
});

test('values', () => {
  for (const [p, v] of [
    ['compression', 'zstd'], ['compression', 'inherit'], ['recordsize', '1M'], ['quota', 'none'], ['quota', '2G'], ['canmount', 'noauto'],
    ['mountpoint', 'none'], ['mountpoint', '/srv/a'], ['mountpoint', 'inherit'],
  ]) assert.equal(validValue(p, v), true, `${p}=${v}`);
  for (const [p, v] of [
    ['compression', 'gzip'], ['recordsize', '2M'], ['recordsize', '131072'], ['quota', 'inherit'], ['quota', '100'], ['canmount', 'inherit'],
    ['mountpoint', '/'], ['mountpoint', '/etc'], ['mountpoint', 'a'], ['mountpoint', '/srv/../etc'], ['mountpoint', 'legacy'], ['atime', ''],
  ]) assert.equal(validValue(p, v), false, `${p}=${v}`);
});

const prop = (name, value, source = 'default') => ({ name, value, source });

test('only changes are sent', () => {
  assert.deepEqual(changedProps(initialForm(null), initialForm(null)), {});
  const start = initialForm([
    prop('compression', 'zstd', 'local'), prop('atime', 'off', 'inherited'), prop('quota', '10737418240', 'local'), prop('recordsize', '16777216', 'local'),
    prop('xattr', 'on', 'local'), prop('canmount', 'on'), prop('reservation', 'none'), prop('mountpoint', '/srv/x', 'received'),
  ]);
  assert.equal(start.compression, 'zstd');
  assert.equal(start.atime, 'inherit');
  assert.equal(start.quota, '10G');
  assert.equal(start.recordsize, '16M'); // cannot be chosen, but stays as it is
  assert.equal(start.xattr, 'sa');
  assert.equal(start.canmount, 'on');
  assert.equal(start.mountpoint, '/srv/x');
  assert.deepEqual(changedProps(start, { ...start }), {});
  assert.deepEqual(changedProps(start, { ...start, quota: ' 20G ', compression: 'inherit', atime: 'on' }), {
    compression: 'inherit', quota: '20G', atime: 'on',
  });
  assert.equal(formValue(prop('recordsize', '131072')), '128K');
});

test('compression values that cannot be chosen are shown and kept', () => {
  for (const v of ['zstd-3', 'zstd-fast-10', 'gzip-6', 'gzip', 'zle', 'lzjb', 'on', 'future-9']) {
    if (v !== 'on') for (const lz4 of [true, false]) assert.equal(propText('compression', v, lz4), v);
    for (const source of ['local', 'received', 'inherited', 'default']) {
      const start = initialForm([prop('compression', v, source), prop('atime', 'on', 'local')]);
      assert.equal(start.compression, source === 'local' || source === 'received' ? v : 'inherit');
      assert.deepEqual(changedProps(start, { ...start, atime: 'off' }), { atime: 'off' });
    }
    assert.equal(validValue('compression', v), false, v);
  }
});

test('on names lz4 only if the feature is known', () => {
  const status = (lz4_compress, more = {}) => ({ available: true, pools: [{ name: 'tank', lz4_compress }], ...more });
  for (const s of ['enabled', 'active']) assert.equal(onMeansLz4(status(s), 'tank/a/b'), true, s);
  for (const s of ['disabled', 'unknown', undefined, '']) assert.equal(onMeansLz4(status(s), 'tank'), false, String(s));
  assert.equal(onMeansLz4(null, 'tank'), false);
  assert.equal(onMeansLz4(status('active'), 'tank2/a'), false);
  assert.equal(onMeansLz4(status('active', { error: 'command_failed' }), 'tank'), false);
  assert.equal(onMeansLz4(status('active', { stale_since: '2026-01-01T00:00:00Z' }), 'tank'), false);
  assert.equal(onMeansLz4({ available: false, pools: [] }, 'tank'), false);
  assert.equal(propText('compression', 'on', true), 'on (lz4)');
  assert.equal(propText('compression', 'on', false), 'on');
  assert.equal(propText('atime', 'on', true), 'on');
});

test('the tree keeps what is above a match', () => {
  const ds = (name, mountpoint = `/${name}`) => ({ name, mountpoint, pool: name.split('/')[0] });
  const all = [ds('tank'), ds('tank/docs'), ds('tank/media'), ds('tank/media/video'), ds('tank-b'), ds('tank-b/x', '/srv/VIDEO')];
  const names = (rows) => rows.map((r) => (r.context ? `(${r.dataset.name})` : r.dataset.name));
  assert.equal(treeRows(all, 'all', '').length, 6);
  assert.deepEqual(names(treeRows(all, 'tank', '')), ['tank', 'tank/docs', 'tank/media', 'tank/media/video']);
  assert.deepEqual(names(treeRows(all, 'all', ' video ')), ['(tank)', '(tank/media)', 'tank/media/video', '(tank-b)', 'tank-b/x']);
  assert.deepEqual(names(treeRows(all, 'tank', 'nothing')), []);
});

test('default mountpoint', () => {
  assert.equal(defaultMountpoint('/srv', 'a'), '/srv/a');
  assert.equal(defaultMountpoint('/', 'a'), '/a');
  assert.equal(defaultMountpoint('none', 'a'), null);
  assert.equal(defaultMountpoint('legacy', 'a'), null);
});

test('every error, warning and property has a text in both languages', () => {
  const errors = [
    'invalid_dataset_name', 'dataset_not_found', 'parent_not_found', 'dataset_exists', 'volume_not_supported', 'invalid_property',
    'invalid_property_value', 'no_changes', 'quota_below_used', 'no_space', 'key_not_loaded', 'dataset_is_pool_root', 'dataset_has_children',
    'dataset_has_snapshots', 'dataset_protected', 'dataset_busy', 'protection_unknown', 'confirmation_mismatch', 'confirmation_required',
    'invalid_mountpoint', 'mountpoint_not_empty', 'mountpoint_in_use', 'zfs_action_timeout', 'zfs_action_failed', 'zfs_command_failed',
    'zfs_unavailable', 'pool_suspended', 'pool_read_only', 'pool_not_found', 'action_in_progress', 'csrf_token_invalid', 'cross_origin_request',
  ];
  for (const locale of ['en', 'de']) {
    i18n.locale = locale;
    const generic = t('action.error.generic');
    for (const code of errors) {
      const { text } = datasetFailure(new ApiError(409, code));
      assert.ok(text !== generic && !text.includes('.error.'), `${locale} ${code}: ${text}`);
    }
    for (const w of datasetWarnings) assert.notEqual(t(`dataset.warning.${w}`), `dataset.warning.${w}`);
    for (const p of shownProps) assert.notEqual(t(`dataset.prop.${p}`), `dataset.prop.${p}`);
    for (const p of editableProps) assert.notEqual(t(`dataset.help.${p}`), `dataset.help.${p}`);
  }
  i18n.locale = 'en';
  const failure = datasetFailure(new ApiError(409, 'quota_below_used', undefined, 'zfs says', undefined, undefined, undefined, 'quota', ['atime']));
  assert.match(failure.text, /^Quota: /);
  assert.equal(failure.detail, 'zfs says');
  assert.match(failure.applied, /atime/);
});
