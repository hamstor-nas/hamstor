// SPDX-License-Identifier: AGPL-3.0-only

// Tests of the routing: the hash decides which page opens after a login.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { localPath, parseRoute } from '../src/lib/routes';

test('pages of the app', () => {
  for (const [hash, page] of [
    ['', 'dashboard'], ['#', 'dashboard'], ['#/', 'dashboard'], ['#/dashboard', 'dashboard'], ['#/pools', 'pools'],
    ['#/datasets', 'datasets'], ['#/snapshots', 'snapshots'], ['#/drives', 'drives'], ['#/events', 'events'], ['#/settings/notifications', 'settings'],
  ]) {
    assert.equal(parseRoute(hash).page, page, hash);
  }
  assert.deepEqual(parseRoute('#/drives/nvme0n1'), { page: 'drive', id: 'nvme0n1' });
  for (const name of ['tank', 'my pool', 'a.b:c_d-1']) {
    assert.deepEqual(parseRoute(`#/pools/${encodeURIComponent(name)}`), { page: 'pool', name });
  }
  for (const name of ['tank', 'tank/a/b', 'tank/with space', 'tank/-x']) {
    assert.deepEqual(parseRoute(`#/datasets/${name.split('/').map(encodeURIComponent).join('/')}`), { page: 'dataset', name });
    for (const section of ['snapshots', 'policy']) {
      assert.deepEqual(parseRoute(`#/datasets/${name.split('/').map(encodeURIComponent).join('/')}?section=${section}`), { page: 'dataset', name, section });
    }
  }
});

test('hostile targets open no page', () => {
  for (const target of [
    '//evil.example', '///evil.example', '/\\evil.example', '\\\\evil.example', '\\evil.example', '/pools\\..\\x',
    'https://evil.example', 'https:evil.example', 'HTTPS://evil.example/pools', 'javascript:alert(1)', 'data:text/html,x', 'evil.example', ' /pools',
    '/pools//evil.example', '/%2Fevil.example', '%2F%2Fevil.example', '/%5Cevil.example', '/%5cevil.example', '/pools/%2F%2Fevil.example',
    '/\t/evil.example', '/%09/evil.example', '/pools/%0d%0aX: y', '/pools/%00', '/pools/%', '/pools/%ff',
  ]) {
    assert.equal(localPath(`#${target}`), null, target);
    assert.deepEqual(parseRoute(`#${target}`), { page: 'notfound' }, target);
  }
});

test('local paths that are no page or no valid name', () => {
  for (const target of [
    '/unknown', '/pools/', '/pools/..', '/pools/%2e%2e', '/pools/a%2Fb', '/pools/a/b', '/pools/-o', '/pools/<b>', '/pools/%3Cimg%20src%3Dx%3E',
    '/pools/https:%2Fx', '/drives/..', '/drives/SDA', '/drives/%2e%2e', '/dashboard?next=x', '/pools/a%252F%252Fb',
    '/datasets/', '/datasets/tank/', '/datasets/tank/..', '/datasets/tank/%2e%2e/x', '/datasets/tank%2Fa', '/datasets/-r', '/datasets/tank/a@s',
    '/datasets/tank?section=x', '/datasets/tank?section=policy?section=snapshots', '/datasets/?section=snapshots', '/datasets/tank/..?section=snapshots', '/datasets/tank?section=snapshots?section=snapshots',
    '/snapshots/', '/snapshots/tank@a', '/snapshots?section=snapshots', '/datasets/tank/<b>', `/datasets/tank/${'a'.repeat(260)}`,
  ]) {
    assert.deepEqual(parseRoute(`#${target}`), { page: 'notfound' }, target);
  }
});
