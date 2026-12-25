// SPDX-License-Identifier: AGPL-3.0-only

import assert from 'node:assert/strict';
import { test } from 'node:test';

// The language module reads the browser's settings when it is loaded.
globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
const { i18n } = await import('../src/lib/i18n.svelte');
const { ApiError } = await import('../src/lib/api');
const { signatureText, wipeFailure, wipeReason } = await import('../src/lib/wipe');

const sig = (type, pool) => ({ device: 'sdb1', type, pool });
const complete = (text) => text.length > 3 && !/[{}]|wipe\.|undefined/.test(text);

test('what a wipe removes', () => {
  i18n.locale = 'en';
  for (const [s, want] of [
    [sig('zfs_member', 'tank'), 'ZFS pool label (tank)'],
    [sig('zfs_member'), 'ZFS pool label'],
    [sig('gpt'), 'partition table (GPT)'],
    [sig('dos'), 'partition table (MBR)'],
    [sig('ext4'), 'file system (ext4)'],
    [sig('crypto_LUKS'), 'encryption (LUKS)'],
    [sig('LVM2_member'), 'LVM volume'],
    [sig('linux_raid_member'), 'RAID member (md)'],
    [sig('isw_raid_member'), 'RAID member (isw)'],
    [sig('partition'), 'partition without a known file system'],
  ]) assert.equal(signatureText(s), want);
});

test('every reason and error has a text in both languages', () => {
  const reasons = ['system_disk', 'swap', 'in_pool', 'mounted', 'in_use', 'efi_partition', 'efi_unknown', 'state_unknown',
    'read_only', 'no_medium', 'too_small_to_wipe', 'no_by_id'];
  const codes = ['drive_not_found', 'drive_list_failed', 'action_in_progress', 'confirmation_required', 'confirmation_mismatch',
    'usb_not_confirmed', 'wipe_failed', 'wipe_incomplete', 'wipe_timeout', 'csrf_token_invalid'];
  for (const locale of ['en', 'de']) {
    i18n.locale = locale;
    const fallback = wipeReason('something_new');
    for (const r of reasons) {
      const text = wipeReason(r);
      assert.ok(complete(text) && text !== fallback, `${locale} ${r}: ${text}`);
    }
    const generic = wipeFailure(new ApiError(500, 'something_new')).text;
    for (const c of codes) {
      const { text, detail } = wipeFailure(new ApiError(500, c, undefined, 'from the program'));
      assert.ok(complete(text) && text !== generic, `${locale} ${c}: ${text}`);
      if (c !== 'csrf_token_invalid') assert.equal(detail, 'from the program');
    }
  }
});

test('a refused wipe names the drive and the reason', () => {
  i18n.locale = 'en';
  const err = new ApiError(409, 'drive_not_wipeable', undefined, 'tank', undefined, 'in_pool', 'sdf');
  assert.equal(wipeFailure(err).text, 'This drive cannot be wiped. sdf: Already in a pool (tank)');
});

test('an empty drive gets a hint, but the same confirmation', async () => {
  const { looksEmpty, wipeReady } = await import('../src/lib/wipe');
  const preview = (extra) => ({ id: 'x', device: 'sdb', model: '', size: 1, usb: false, found: [], commands: [], ...extra });
  assert.equal(looksEmpty(true, preview()), true);
  assert.equal(looksEmpty(false, preview()), false);
  // wipefs found something that lsblk did not show: no hint.
  assert.equal(looksEmpty(true, preview({ found: [sig('gpt')] })), false);
  assert.equal(looksEmpty(true, null), false);
  for (const empty of [true, false]) {
    const p = preview({ found: empty ? [] : [sig('gpt')] });
    assert.equal(wipeReady(p, '', false), false);
    assert.equal(wipeReady(p, 'sda', false), false);
    assert.equal(wipeReady(p, 'sdb', false), true);
    const usb = { ...p, usb: true };
    assert.equal(wipeReady(usb, 'sdb', false), false);
    assert.equal(wipeReady(usb, 'sdb', true), true);
  }
  for (const locale of ['en', 'de']) {
    i18n.locale = locale;
    const { t } = await import('../src/lib/i18n.svelte');
    assert.ok(complete(t('wipe.alreadyEmpty')));
  }
  i18n.locale = 'en';
});
