// SPDX-License-Identifier: AGPL-3.0-only

// NFS exports: the checks of the addresses, and the codes of the server.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import config from '../../internal/shares/nfsconfig.go?raw';
import list from '../../internal/shares/nfs.go?raw';
import actions from '../../internal/shares/nfsactions.go?raw';
import server from '../../internal/nfs/nfs.go?raw';
import en from '../src/locales/en.json';
import de from '../src/locales/de.json';

globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
const { i18n } = await import('../src/lib/i18n.svelte');
const { ApiError } = await import('../src/lib/api');
const { datasetFailure, errorText } = await import('../src/lib/datasetText');
const { clientProblem, clientText, helpersKept, hintText, maskCommand, noticeText, overlapping } = await import('../src/lib/nfs');
const { parseRoute } = await import('../src/lib/routes');

test('addresses and networks as the server reads them', () => {
  for (const ok of ['192.0.2.10', '192.0.2.10/32', '192.0.2.0/24', '10.0.0.0/8', '2001:DB8::1', '2001:db8::/32', 'fd00::/8', '::1', '127.0.0.1', '0.0.0.0/1',
    '2001:db8:0:0:0:0:0:1', '64:ff9b::192.0.2.1']) assert.equal(clientProblem(ok), null, ok);
  for (const [s, want] of [
    ['', 'nfs_client_invalid'], ['*', 'nfs_client_invalid'], ['0.0.0.0/0', 'nfs_client_everybody'], ['::/0', 'nfs_client_everybody'],
    ['10.0.0.1/24', 'nfs_client_not_network'], ['2001:db8::1/32', 'nfs_client_not_network'], ['::ffff:192.0.2.1', 'nfs_client_mapped'],
    ['host.example', 'nfs_client_invalid'], ['nas', 'nfs_client_invalid'], ['@trusted', 'nfs_client_invalid'], ['192.0.2.*', 'nfs_client_invalid'],
    ['10.0.0.1(rw,no_root_squash)', 'nfs_client_invalid'], ['192.0.2.1 *(rw)', 'nfs_client_invalid'], ['192.0.2.1\n/ *(rw)', 'nfs_client_invalid'],
    [' 192.0.2.1', 'nfs_client_invalid'], ['-o', 'nfs_client_invalid'], ['192.0.2.1,192.0.2.2', 'nfs_client_invalid'], ['192.0.2.0/24/24', 'nfs_client_invalid'],
    ['010.0.0.1', 'nfs_client_invalid'], ['192.0.2.256', 'nfs_client_invalid'], ['192.0.2', 'nfs_client_invalid'], ['192.0.2.0/33', 'nfs_client_invalid'],
    ['192.0.2.0/-1', 'nfs_client_invalid'], ['fe80::1%eth0', 'nfs_client_invalid'], ['[2001:db8::1]', 'nfs_client_invalid'], ['0.0.0.0', 'nfs_client_invalid'],
    ['::', 'nfs_client_invalid'], ['224.0.0.1', 'nfs_client_invalid'], ['ff02::1', 'nfs_client_invalid'], ['255.255.255.255', 'nfs_client_invalid'],
    ['１９２.0.2.1', 'nfs_client_invalid'], ['1'.repeat(65), 'nfs_client_invalid'], ['2001:db8:0:0:0:0:0:1:2', 'nfs_client_invalid'], ['1::2::3', 'nfs_client_invalid'],
    ['12345::1', 'nfs_client_invalid'], ['192.0.2.1/024', 'nfs_client_invalid'],
  ]) assert.equal(clientProblem(s), want, JSON.stringify(s));
});

test('entries that cover the same machines', () => {
  const c = (address) => ({ address, write: false });
  assert.deepEqual(overlapping([c('192.168.1.0/24'), c('10.0.0.1'), c('192.168.1.7')]), ['192.168.1.0/24', '192.168.1.7']);
  assert.deepEqual(overlapping([c('fd00::/8'), c('fd12::1')]), ['fd00::/8', 'fd12::1']);
  assert.equal(overlapping([c('192.168.1.0/24'), c('192.168.2.0/24'), c('::1'), c('127.0.0.1')]), null);
});

test('the limits are those of the server', () => {
  assert.ok(/maxClients = 64\b/.test(config));
});

test('every code of NFS has a text in both languages', () => {
  const codes = (source, prefix) => [...source.matchAll(new RegExp(`\\b${prefix}\\w*\\s*= "([a-z0-9_]+)"`, 'g'))].map((m) => m[1]);
  const errors = [...codes(list, 'Code'), ...codes(actions, 'Warn')];
  const clients = codes(config, 'Client');
  const hints = codes(list, 'Hint');
  const notices = [...codes(actions, 'Notice'), ...codes(actions, 'Helper')];
  const problems = codes(list, 'ProblemNFS');
  assert.ok(errors.length >= 14 && clients.length >= 7 && hints.length === 2 && notices.length === 7 && problems.length === 7);
  for (const locale of ['en', 'de']) {
    i18n.locale = locale;
    for (const c of errors) assert.ok(errorText(c) && !errorText(c).includes('.error.'), c);
    for (const c of clients) assert.notEqual(clientText(c), c, c);
    for (const c of hints) assert.notEqual(hintText(c), c, c);
    for (const c of notices) assert.notEqual(noticeText({ code: c }), c, c);
  }
  i18n.locale = 'en';
  for (const c of problems) assert.ok(en[`share.problem.${c}`] && de[`share.problem.${c}`], c);
  assert.ok(en['share.target.already_exported'] && de['share.target.already_exported']);
});

test('errors with a reason', () => {
  const f = datasetFailure(new ApiError(400, 'invalid_nfs_client', undefined, '10.0.0.0/8', undefined, 'nfs_client_not_network'));
  assert.ok(f.text.startsWith('A client is not allowed.') && f.text.includes('10.0.0.0/8'), f.text);
  const r = datasetFailure(new ApiError(500, 'nfs_rollback_failed', undefined, 'exportfs: x', undefined, 'nfs_export_failed'));
  assert.ok(r.text.includes('The NFS server did not accept') && r.detail === 'exportfs: x', r.text);
});

test('the tab of NFS has its own address', () => {
  assert.deepEqual(parseRoute('#/shares'), { page: 'shares' });
  assert.deepEqual(parseRoute('#/shares/nfs'), { page: 'shares', protocol: 'nfs' });
  assert.deepEqual(parseRoute('#/shares/smb2'), { page: 'notfound' });
});

test('the command to mask the helpers is the one of the server', () => {
  const helpers = [...server.match(/var Helpers = \[\]string\{([^}]*)\}/)[1].matchAll(/"([^"]+)"/g)].map((m) => m[1]);
  assert.equal(maskCommand, `systemctl mask --now ${helpers.join(' ')}`);
  assert.ok(helpersKept({ code: 'nfs_helpers_unit', detail: 'ypbind.service' }) && helpersKept({ code: 'nfs_helpers_unknown' }));
  assert.ok(!helpersKept({ code: 'nfs_helpers_mask' }) && !helpersKept({ code: 'nfs_restart' }));
  assert.ok(noticeText({ code: 'nfs_helpers_unit', detail: 'ypbind.service' }).includes('ypbind.service'));
});
