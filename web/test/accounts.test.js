// SPDX-License-Identifier: AGPL-3.0-only

// Users and groups: checks of the forms, texts, and the page's error codes.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import actions from '../../internal/accounts/actions.go?raw';
import state from '../../internal/accounts/state.go?raw';
import en from '../src/locales/en.json';

globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
const { i18n } = await import('../src/lib/i18n.svelte');
const { ApiError } = await import('../src/lib/api');
const { datasetFailure, errorText } = await import('../src/lib/datasetText');
const { accountNameProblem, filesText, lockText, memberChanges, parseNumber, possibleMembers, validDisplayName, warningText } = await import('../src/lib/accounts');

const list = {
  users: [
    { name: 'alice', kind: 'managed', editable: true, groups: [] },
    { name: 'admin1', kind: 'other', editable: false, reason: 'admin', groups: [] },
    { name: 'bob', kind: 'managed', editable: false, reason: 'system_group', groups: ['sudo'], foreign_groups: ['sudo'] },
  ],
  groups: [{ name: 'team', members: ['alice', 'admin1'] }],
};

test('names, display names and numbers', () => {
  for (const [name, want] of [['carol', null], ['_a-1', null], ['', 'empty'], ['Carol', 'chars'], ['a b', 'chars'], ['1a', 'start'], ['-a', 'start'],
    ['a'.repeat(33), 'long'], ['alice', 'exists'], ['team', 'exists']]) assert.equal(accountNameProblem(name, list), want, name);
  for (const [text, want] of [['', true], ['Älice B.', true], ['a,b', false], ['a:b', false], [' a', false], ['a\u0007', false], ['a‮b', false], ['ä'.repeat(64), true], ['a'.repeat(65), false]]) {
    assert.equal(validDisplayName(text), want, text);
  }
  for (const [text, want] of [['1000', 1000], [' 59999 ', 59999], ['999', null], ['60000', null], ['65534', null], ['1e4', null], ['-5000', null], ['', null]]) {
    assert.equal(parseNumber(text), want, text);
  }
});

test('every code of the server has a text in both languages', () => {
  const codes = (source, prefix) => [...source.matchAll(new RegExp(`\\b${prefix}\\w+\\s*= "([a-z_]+)"`, 'g'))].map((m) => m[1]);
  const all = codes(actions, 'Code');
  assert.ok(all.length > 20);
  for (const locale of ['en', 'de']) {
    i18n.locale = locale;
    for (const c of all) assert.ok(errorText(c) && errorText(c) !== `account.error.${c}`, c);
  }
  i18n.locale = 'en';
  for (const r of codes(state, 'Reason')) assert.ok(en[`account.reason.${r}`], r);
  for (const w of codes(actions, 'Warn')) assert.ok(en[`account.warning.${w}`], w);
});

test('why something cannot be changed', () => {
  assert.equal(lockText(list.users[0]), null);
  assert.equal(lockText(list.users[1]), null); // not from hamstor anyway
  assert.equal(lockText(list.users[2]), 'In groups that are not from hamstor: sudo');
  const err = new ApiError(409, 'account_not_managed', undefined, 'sudo', undefined, 'system_group');
  assert.equal(datasetFailure(err).text, 'hamstor does not change this user or group. In groups that are not from hamstor: sudo');
  assert.equal(warningText({ code: 'number_used_before', detail: 'alice' }).includes('"alice"'), true);
});

test('the files that stay', () => {
  const f = (files, complete, datasets = [], unknown = []) => filesText({ files, complete, datasets, unknown });
  assert.equal(f(0, true)[0], 'No files belong to it.');
  assert.equal(f(1, true)[0], '1 file or folder belongs to it.');
  assert.equal(f(0, false)[0], 'No files were found, but not everything could be checked.');
  const many = f(2005, false, [{ dataset: 'tank/a', files: 2000 }, { dataset: 'tank', files: 5 }], ['tank/locked']);
  assert.equal(many.length, 4);
  assert.match(many[0], /^At least 2.005 files/);
  assert.match(many[1], /tank\/a \(2.000\), tank \(5\)/);
  assert.match(many[2], /tank\/locked/);
});

test('members: only those that can be changed, and only the difference', () => {
  const offered = possibleMembers(list);
  assert.deepEqual(offered, ['alice']);
  assert.deepEqual(memberChanges(list.groups[0], offered, ['alice']), { add: [], remove: [] });
  assert.deepEqual(memberChanges(list.groups[0], offered, []), { add: [], remove: ['alice'] });
  assert.deepEqual(memberChanges({ name: 'x', members: [] }, ['a', 'b'], ['b']), { add: ['b'], remove: [] });
});
