// SPDX-License-Identifier: AGPL-3.0-only

// Tests of how the state of a scrub is shown and which actions it allows.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { render } from 'svelte/server';

globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
const { i18n } = await import('../src/lib/i18n.svelte');
const { actionEnabled } = await import('../src/lib/poolActions');
const { default: ScanSummary } = await import('../src/components/ScanSummary.svelte');

const scan = (state, paused, percent = null) => ({
  function: 'scrub', state, paused, percent, start_time: null, end_time: null, examined: 0, issued: 0, total: 0, repaired: 0, errors: 0, rate: null, eta_seconds: null,
});
const shown = (s) => render(ScanSummary, { props: { scan: s } }).body.replace(/<[^>]*>/g, '').replace(/\s+/g, ' ').trim();
const actions = (s) => ['scrub-start', 'scrub-pause', 'scrub-stop'].filter((a) => actionEnabled({ read_only: false, scan: s }, a));

test('running, paused and canceled scrubs are shown as such', () => {
  for (const [locale, running, paused, canceled] of [
    ['en', 'Scrub: in progress (48.7 %)', 'Scrub: paused (6.1 %)', 'Scrub: canceled'],
    ['de', 'Scrub: läuft (48,7 %)', 'Scrub: pausiert (6,1 %)', 'Scrub: abgebrochen'],
  ]) {
    i18n.locale = locale;
    assert.equal(shown(scan('scanning', false, 48.73)).replace(/ /g, ' '), running);
    assert.equal(shown(scan('scanning', true, 6.14)).replace(/ /g, ' '), paused);
    // A scrub canceled while it was paused: the state counts, not "paused".
    assert.equal(shown(scan('canceled', true)), canceled);
    assert.equal(shown(scan('canceled', false)), canceled);
  }
  i18n.locale = 'en';
});

test('a canceled scrub can be started, not paused or stopped', () => {
  assert.deepEqual(actions(scan('scanning', false)), ['scrub-pause', 'scrub-stop']);
  assert.deepEqual(actions(scan('scanning', true)), ['scrub-start', 'scrub-stop']);
  assert.deepEqual(actions(scan('canceled', true)), ['scrub-start']);
});
