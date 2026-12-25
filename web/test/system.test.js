// SPDX-License-Identifier: AGPL-3.0-only

// The memory errors (ECC) in the System section of the dashboard.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { render } from 'svelte/server';

globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
const { i18n } = await import('../src/lib/i18n.svelte');
const { eccLevel, modulesToName } = await import('../src/lib/system');
const { default: SystemInfo } = await import('../src/components/SystemInfo.svelte');

const system = (ecc) => ({ hostname: 'nas', version: '0.1.0', uptime_seconds: 60, load: [0, 0, 0], cpus: 2, memory: null, ecc });
const shown = (ecc) => render(SystemInfo, { props: { system: system(ecc) } }).body.replace(/<[^>]*>/g, ' ').replace(/\s+/g, ' ');
const mc = (name, corrected, uncorrectable, modules = []) => ({ name, corrected, uncorrectable, modules });
const dimm = (name, label, corrected, uncorrectable) => ({ name, label, corrected, uncorrectable });

test('no memory controller: ECC not detected, not "no ECC"', () => {
  for (const [locale, text] of [['en', 'ECC not detected'], ['de', 'ECC nicht erkannt']]) {
    i18n.locale = locale;
    const s = shown({ detected: false, controllers: [] });
    assert.ok(s.includes(text), s);
    assert.ok(!/no ECC|kein ECC|not supported|nicht unterstützt/i.test(s), s);
  }
  i18n.locale = 'en';
});

test('counters per controller, unknown for what could not be read', () => {
  const s = shown({ detected: true, controllers: [
    mc('mc0', 0, 0, [dimm('dimm0', 'DIMM_A1', 0, 0)]),
    mc('mc1', 1234, 2, [dimm('dimm0', 'DIMM_B1', 0, 2), dimm('dimm1', '', null, 0)]),
    mc('mc2', 3, null),
  ] });
  assert.ok(s.includes('mc0: corrected: 0, uncorrectable: 0'), s);
  assert.ok(!s.includes('DIMM_A1'), s);
  assert.ok(s.includes('mc1: corrected: 1,234, uncorrectable: 2 DIMM_B1: corrected: 0, uncorrectable: 2 dimm1: corrected: unknown, uncorrectable: 0'), s);
  assert.ok(s.includes('mc2: corrected: 3, uncorrectable: unknown'), s);
  assert.ok(shown({ detected: false, unreadable: true, controllers: [] }).includes('Unknown: the EDAC files could not be read.'));
});

test('only uncorrectable errors are critical', () => {
  assert.equal(eccLevel(mc('mc0', 0, 0)), 'good');
  assert.equal(eccLevel(mc('mc0', 50, 0)), 'good');
  assert.equal(eccLevel(mc('mc0', 0, 1)), 'critical');
  assert.equal(eccLevel(mc('mc0', null, 1)), 'critical');
  assert.equal(eccLevel(mc('mc0', 0, null)), 'unknown');
  assert.equal(eccLevel(mc('mc0', null, 0)), 'unknown');
  assert.deepEqual(modulesToName(mc('mc0', 1, 0, [dimm('a', '', 0, 0), dimm('b', '', 1, 0), dimm('c', '', 0, null)])).map((m) => m.name), ['b', 'c']);
});
