// SPDX-License-Identifier: AGPL-3.0-only

// Tests of the texts: the same keys and placeholders in both languages, and
// the right form for one and for several.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import en from '../src/locales/en.json';
import de from '../src/locales/de.json';

globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
const { i18n, t } = await import('../src/lib/i18n.svelte');
const { reasonText } = await import('../src/lib/alertText');

const placeholders = (text) => [...new Set(text.match(/\{[a-zA-Z]+\}/g) ?? [])].sort();

test('both languages have the same texts and placeholders', () => {
  assert.deepEqual(Object.keys(de).sort(), Object.keys(en).sort());
  for (const key of Object.keys(en)) assert.deepEqual(placeholders(de[key]), placeholders(en[key]), key);
});

// What is the same word in both languages.
const sameWord = ['snapshot.name', 'snapshot.dataset', 'snapshot.holds', 'alert.reason.snapshot_not_deleted'];

test('the texts for snapshots are translated', () => {
  for (const key of Object.keys(en)) {
    if (/^(snapshot|policy|unmanaged|alert\.headline\.|alert\.reason\.snapshot_|(action|dataset)\.error\.)/.test(key) && !sameWord.includes(key)) assert.notEqual(de[key], en[key], key);
  }
});

test('a code instead of a message gets its text', () => {
  const reason = (message) => reasonText({ code: 'snapshot_not_deleted', params: { snapshot: 'x', message } });
  for (const locale of ['en', 'de']) {
    i18n.locale = locale;
    assert.equal(reason('zfs_action_timeout'), `x: ${t('dataset.error.zfs_action_timeout')}`);
    assert.equal(reasonText({ code: 'snapshot_failed', params: { message: 'zfs_action_failed' } }).includes('zfs_action_failed'), false);
    assert.equal(reason('cannot destroy: no reason'), 'x: cannot destroy: no reason');
  }
  i18n.locale = 'en';
});

// Texts with a number that fit a 1, too, e.g. "Active alerts: 1".
const neutral = [
  'alerts.count', 'alert.headline.drive_health', 'alert.headline.reason.temperature_high', 'alert.headline.reason.nvme_percentage_used', 'alert.headline.reason.nvme_spare_low',
  'event.mailCount', 'event.rejected', 'notify.testSent', 'create.needDisks', 'dataset.inheriting', 'dataset.snapshotsOf', 'snapshot.showAll',
  'policy.blockedCount', 'policy.delete.blocked', 'unmanaged.adopt.refused', 'unmanaged.selected', 'unmanaged.commands', 'unmanaged.left',
  'dataset.form.inheritValue', 'drive.reason.nvme_critical_warning', 'drive.reason.nvme_percentage_used', 'drive.reason.nvme_spare_low', 'drive.reason.temperature_high',
];

test('a text with a number has one for 1, or fits it', () => {
  for (const [key, text] of Object.entries(en)) {
    if (key.endsWith('.one')) {
      assert.ok(key.slice(0, -4) in en, key);
    } else if (/\{(count|value)\}/.test(text)) {
      assert.equal(`${key}.one` in en, !neutral.includes(key), key);
    } else {
      assert.ok(!/\{n\}/.test(text) || key === 'system.cpus', `${key}: only {count} and {value} get a singular`);
    }
  }
});

test('none, one and many', () => {
  const texts = {
    en: {
      'policy.delete.text': ['0 automatic snapshots are', '1 automatic snapshot is', '2 automatic snapshots are', '1,000 automatic snapshots are'],
      'unmanaged.notice': ['0 automatic snapshots of', '1 automatic snapshot of', '2 automatic snapshots of', '1,000 automatic snapshots of'],
      'unmanaged.adopt.done': ['0 snapshots taken', '1 snapshot taken', '2 snapshots taken', '1,000 snapshots taken'],
      'unmanaged.destroy.submit': ['Delete 0 snapshots', 'Delete 1 snapshot', 'Delete 2 snapshots', 'Delete 1,000 snapshots'],
      'pool.dataErrors': ['0 data errors', '1 data error', '2 data errors', '1,000 data errors'],
    },
    de: {
      'policy.delete.text': ['werden direkt nach dem Speichern 0 automatische Snapshots', 'wird direkt nach dem Speichern 1 automatischer Snapshot ', 'werden direkt nach dem Speichern 2 automatische Snapshots', '1.000 automatische Snapshots'],
      'unmanaged.notice': ['0 automatische Snapshots dieses', '1 automatischer Snapshot dieses', '2 automatische Snapshots dieses', '1.000 automatische Snapshots dieses'],
      'unmanaged.adopt.done': ['0 Snapshots', '1 Snapshot ', '2 Snapshots', '1.000 Snapshots'],
    },
  };
  for (const [locale, keys] of Object.entries(texts)) {
    i18n.locale = locale;
    for (const [key, wanted] of Object.entries(keys)) {
      [0, 1, 2, locale === 'en' ? '1,000' : '1.000'].forEach((count, i) => {
        for (const n of [count, String(count)]) assert.ok(`${t(key, { count: n })} `.includes(wanted[i]), `${locale} ${key} ${n}: ${t(key, { count: n })}`);
      });
    }
  }
  i18n.locale = 'en';
  assert.equal(reasonText({ code: 'pending_sectors', params: { value: '1' } }), '1 sector pending reallocation.');
  assert.equal(reasonText({ code: 'data_errors', params: { count: '2' } }), '2 known data errors: files are damaged.');
});
