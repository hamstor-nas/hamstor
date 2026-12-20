// SPDX-License-Identifier: AGPL-3.0-only

import assert from 'node:assert/strict';
import { test } from 'node:test';

// The language module reads the browser's settings when it is loaded.
globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
const { i18n } = await import('../src/lib/i18n.svelte');
const { warningText } = await import('../src/lib/poolCreateText');

const gib = 1024 ** 3;
const disk = (device, size) => ({ device, size });
const inLanguage = (locale, warning, disks) => {
  i18n.locale = locale;
  return warningText(warning, disks);
};

test('size warning names the disks and the difference', () => {
  // A 480 GB and a 500 GB SSD, the larger one first.
  const disks = [disk('sdb', 500107862016), disk('sda', 480103981056)];
  assert.equal(
    inLanguage('en', 'sizes_refused', disks),
    'sda is 447.1 GiB, sdb is 465.8 GiB: they differ by 18.6 GiB. OpenZFS refuses this without -f, and hamstor never uses -f.',
  );
  assert.equal(
    inLanguage('de', 'sizes_refused', disks),
    'sda hat 447,1 GiB, sdb hat 465,8 GiB: Der Unterschied beträgt 18,6 GiB. OpenZFS lehnt das ohne -f ab, und hamstor verwendet -f nie.',
  );
});

test('size warning with more than two disks: smallest and largest', () => {
  const text = inLanguage('en', 'sizes_refused', [disk('sda', 2 * gib), disk('sdb', 4 * gib), disk('sdc', gib)]);
  assert.match(text, /^sdc is 1 GiB, sdb is 4 GiB: they differ by 3 GiB\./);
});

test('size warning: more decimals if the sizes would read the same', () => {
  const text = inLanguage('en', 'sizes_refused', [disk('sda', 3725 * gib), disk('sdb', 3730 * gib)]);
  assert.match(text, /^sda is 3\.638 TiB, sdb is 3\.643 TiB: they differ by 5 GiB\./);
});

test('every warning has a complete text in both languages', () => {
  for (const locale of ['en', 'de']) {
    for (const w of ['no_redundancy', 'sizes_differ', 'sizes_refused', 'sector_sizes_differ']) {
      const text = inLanguage(locale, w, [disk('sda', gib), disk('sdb', 2 * gib)]);
      assert.ok(text.length > 20 && !/[{}]|create\.|undefined|NaN/.test(text), `${locale} ${w}: ${text}`);
    }
  }
});
