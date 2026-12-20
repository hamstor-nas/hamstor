// SPDX-License-Identifier: AGPL-3.0-only

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { missingFeature, mountpointProblem, nameProblem, sizesRefused, sortDisks, trimReason } from '../src/lib/poolCreate';

test('pool name', () => {
  for (const n of ['tank', 'a', 'Tank_1', 'my-pool.2:x', 'cx1', 'logs', 'a'.repeat(64)]) {
    assert.equal(nameProblem(n, ['backup']), null, n);
  }
  const want = {
    '': 'empty', '-f': 'start', '1tank': 'start', ' tank': 'start', '/tank': 'start', 'ä': 'start',
    'my tank': 'chars', 'tank/data': 'chars', 'tank;id': 'chars', '$(id)': 'start', 'tank\n': 'chars', 'tänk': 'chars', "tank'": 'chars',
    ['a'.repeat(65)]: 'long', mirror: 'reserved', mirror1: 'reserved', raidz: 'reserved', raidz3: 'reserved', draid: 'reserved',
    spare: 'reserved', log: 'reserved', cache: 'reserved', special: 'reserved', dedup: 'reserved', c0: 'reserved', c1t0: 'reserved', backup: 'exists',
  };
  for (const [n, w] of Object.entries(want)) assert.equal(nameProblem(n, ['backup']), w, JSON.stringify(n));
});

test('mountpoint', () => {
  for (const p of ['/tank', '/mnt/tank', '/home/data', '/srv', '/usrdata', '/mnt/..a']) assert.equal(mountpointProblem(p), null, p);
  for (const p of ['', 'tank', '-o', '//etc', '/tank/', '/mnt/..', '/mnt/../etc', '/mnt/./x', '/mnt/a b', '/mnt/$(id)', '/mnt/a\n', '/mnt/ä', `/${'a'.repeat(255)}`]) {
    assert.equal(mountpointProblem(p), 'format', JSON.stringify(p));
  }
  for (const p of ['/', '/home', '/mnt', '/boot', '/boot/efi', '/etc', '/etc/x', '/usr', '/var/lib/x', '/proc', '/sys', '/dev', '/run/x', '/root', '/root/x', '/etc/hamstor', '/var/lib/hamstor']) {
    assert.equal(mountpointProblem(p), 'place', p);
  }
});

test('autotrim suggestion', () => {
  const ssd = { autotrim: true };
  const d = (autotrim_reason) => ({ autotrim: false, autotrim_reason });
  assert.equal(trimReason([ssd, ssd]), null);
  assert.equal(trimReason([ssd, d('unknown'), d('hdd'), d('usb')]), 'usb');
  assert.equal(trimReason([ssd, d('unknown'), d('hdd')]), 'hdd');
  assert.equal(trimReason([ssd, d('unknown')]), 'unknown');
  assert.equal(trimReason([]), 'unknown');
});

test('compatibility set', () => {
  const old = { name: 'zol-0.8', missing: ['zstd_compress'] };
  assert.equal(missingFeature(old, 'lz4'), null);
  assert.equal(missingFeature(old, 'zstd'), 'zstd_compress');
  assert.equal(missingFeature({ name: 'grub2', missing: ['zstd_compress', 'large_dnode'] }, 'off'), 'large_dnode');
});

test('disks', () => {
  const disks = [
    { device: 'sda', available: false, reason: 'system_disk' },
    { device: 'sdb', available: true },
    { device: 'sdc', available: false, reason: 'has_signature' },
    { device: 'sdd', available: true },
  ];
  assert.equal(sortDisks(disks).map((d) => d.device).join(), 'sdb,sdd,sda,sdc');
  assert.equal(sizesRefused({ warnings: ['no_redundancy', 'sizes_differ'] }), false);
  assert.equal(sizesRefused({ warnings: ['sizes_refused'] }), true);
});
