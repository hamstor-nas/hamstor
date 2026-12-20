// SPDX-License-Identifier: AGPL-3.0-only

// Network shares: checks of the forms, rights, and the codes of the server.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import accountCodes from '../../internal/accounts/smb.go?raw';
import samba from '../../internal/samba/samba.go?raw';
import actions from '../../internal/shares/actions.go?raw';
import list from '../../internal/shares/shares.go?raw';
import smbconf from '../../internal/shares/smbconf.go?raw';
import zfs from '../../internal/zfs/shares.go?raw';
import en from '../src/locales/en.json';

globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
const { i18n } = await import('../src/lib/i18n.svelte');
const { ApiError } = await import('../src/lib/api');
const { blockedText, datasetFailure, errorText } = await import('../src/lib/datasetText');
const { accessOf, accessText, passwordProblem, rightsOf, shareNameProblem, suggestName, validComment } = await import('../src/lib/shares');

const shares = { shares: [{ name: 'media' }], others: [{ name: 'Old' }] };

test('names and comments', () => {
  for (const [name, want] of [['a-b_1', null], ['', 'empty'], ['Media', 'chars'], ['a b', 'chars'], ['print$', 'chars'], ['-a', 'start'], ['a'.repeat(32), null],
    ['a'.repeat(33), 'long'], ['media', 'exists'], ['old', 'exists']]) assert.equal(shareNameProblem(name, shares), want, name);
  for (const [text, want] of [['', true], ["Anna's films & more (2026)", true], ['Größe', true], ['a%U', false], ['a\\', false], ['"a"', false], ['a\nb', false], [' a', false],
    ['a;b', false], ['ä'.repeat(64), true], ['ä'.repeat(65), false]]) assert.equal(validComment(text), want, text);
  for (const [dataset, want] of [['tank/Fotos 2026', 'fotos-2026'], ['tank/media', ''], ['tank', 'tank'], ['tank/ä', '']]) assert.equal(suggestName(dataset, shares), want, dataset);
});

test('the password rules are those of the server', () => {
  assert.ok(/MinPassword += 12\b/.test(samba) && /MaxPassword += 128\b/.test(samba) && /maxPasswordBytes += 250\b/.test(samba));
  for (const [p, want] of [['a'.repeat(11), 'short'], ['ä'.repeat(11), 'short'], ['a'.repeat(12), null], ['correct horse', null], ['a'.repeat(128), null], ['a'.repeat(129), 'long'],
    ['€'.repeat(84), 'long'], ['a'.repeat(12) + '\n', 'chars'], ['a'.repeat(12) + '\ud800', 'chars']]) assert.equal(passwordProblem(p), want);
});

test('rights', () => {
  const principals = [{ type: 'user', name: 'x' }, { type: 'group', name: 'x' }, { type: 'user', name: 'y' }];
  const access = [{ type: 'group', name: 'x', write: true }, { type: 'user', name: 'y', write: false }, { type: 'user', name: 'gone', write: true }];
  const rights = rightsOf(principals, access);
  assert.deepEqual(rights, { 'user:x': 'none', 'group:x': 'write', 'user:y': 'read' });
  assert.deepEqual(accessOf(principals, rights), access.slice(0, 2)); // not the missing one
  assert.equal(accessText(access[0]), 'Group x');
});

test('every code of the server has a text in both languages', () => {
  const codes = (source, prefix) => [...source.matchAll(new RegExp(`\\b${prefix}\\w+\\s*= "([a-z_]+)"`, 'g'))].map((m) => m[1]);
  const all = [...codes(actions, '(?:Code|Warn)'), ...codes(accountCodes, '(?:Code|Warn)'), ...codes(samba, 'Password'), ...codes(zfs, 'Code')];
  assert.ok(all.length > 30);
  for (const locale of ['en', 'de']) {
    i18n.locale = locale;
    for (const c of all) assert.ok(errorText(c) && !errorText(c).includes('.error.'), c);
  }
  i18n.locale = 'en';
  for (const [kind, found] of [['manual', codes(smbconf, 'Manual')], ['problem', codes(smbconf, 'Problem')], ['target', codes(list, 'Reason')]]) {
    assert.ok(found.length >= 5, kind);
    for (const c of found) assert.ok(en[`share.${kind}.${c}`], c);
  }
});

test('what is in the way', () => {
  const err = new ApiError(409, 'samba_config_conflict', undefined, undefined, undefined, undefined, undefined, undefined, undefined, [{ code: 'guest_share', detail: 'pub' }]);
  assert.ok(datasetFailure(err).text.includes('"pub"'));
  const target = new ApiError(409, 'dataset_not_shareable', undefined, undefined, undefined, 'not_mounted');
  assert.equal(datasetFailure(target).text, 'This dataset cannot be shared: not mounted');
  assert.equal(blockedText({ code: 'samba_not_set_up' }), 'Samba is not set up for hamstor yet.');
  assert.ok(blockedText({ code: 'samba_config_conflict', problems: [{ code: 'passdb_backend' }] }).includes('ldapsam'));
  assert.ok(blockedText({ code: 'samba_config_invalid', message: 'bad line' }).includes('bad line'));
  const half = new ApiError(500, 'user_busy', undefined, undefined, undefined, undefined, undefined, undefined, ['smb_access']);
  assert.ok(datasetFailure(half).applied.includes('already been removed'));
});
