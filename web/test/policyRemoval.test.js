// SPDX-License-Identifier: AGPL-3.0-only

// Tests of removing a policy for automatic snapshots, and of the hint while
// its form is switched off.

import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';
import { render } from 'svelte/server';

globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
const { i18n, t } = await import('../src/lib/i18n.svelte');
const { removal, removalText } = await import('../src/lib/policyRemoval');
const { startLive, stopLive } = await import('../src/lib/live.svelte');
const { default: PolicySection } = await import('../src/components/PolicySection.svelte');

const policy = { id: 'now', dataset: 'tank/a b', enabled: true, keep: { hourly: 1, daily: 0, weekly: 0, monthly: 0 }, next: {}, last_run: null, missing: false, blocked: [], orphaned: false };
const snap = (more) => ({ name: 'tank/a b@x', dataset: 'tank/a b', automatic: true, policy: 'now', classes: ['hourly'], ...more });

beforeEach(() => (i18n.locale = 'en'));

/** Answers requests from the list and returns what was asked. */
function server(t, snapshots) {
  const requests = [];
  t.mock.method(globalThis, 'fetch', async (path, { method, body }) => {
    requests.push(`${method} ${path}${body ? ` ${body}` : ''}`);
    return snapshots ? Response.json(method === 'GET' ? { snapshots } : {}) : Response.json({ error: 'zfs_unavailable' }, { status: 503 });
  });
  return requests;
}

test('removing a policy asks first, and only removes the policy', async (t) => {
  const requests = server(t, [snap(), snap(), snap({ policy: 'old' }), snap({ automatic: false })]);
  let removed = 0;
  const question = await removal(policy, () => removed++);
  assert.deepEqual(requests, ['GET /api/snapshots?dataset=tank%2Fa%20b']);
  assert.deepEqual(question.texts, ['Its 2 automatic snapshots stay. You can take them over later with a new policy or delete them.']);
  assert.equal(removed, 0);
  await question.run();
  assert.deepEqual(requests.slice(1), ['DELETE /api/snapshot-policies/tank/a%20b']);
  assert.equal(removed, 1);
});

test('the snapshots of a renamed dataset count, too', async (t) => {
  const requests = server(t, [snap({ name: 'tank/new@x', dataset: 'tank/new' })]);
  const { texts } = await removal({ ...policy, orphaned: true });
  assert.deepEqual(requests, ['GET /api/snapshots']);
  assert.match(texts[0], /^Its 1 automatic snapshot stays/);
});

test('the question works without the number', async (t) => {
  server(t, null);
  const question = await removal(policy);
  assert.deepEqual(question.texts, ['Its snapshots stay. You can take them over later with a new policy or delete them.']);
  await assert.rejects(question.run()); // an error is shown, not taken for done
});

test('none, one and many snapshots stay', () => {
  const texts = {
    en: ['It has no automatic snapshots.', 'Its 1 automatic snapshot stays.', 'Its 2 automatic snapshots stay.', 'Its 1,000 automatic', 'Its snapshots stay.'],
    de: ['Diese Richtlinie hat keine', '1 automatischer Snapshot dieser Richtlinie bleibt.', '2 automatische Snapshots dieser Richtlinie bleiben.', '1.000 automatische', 'Die Snapshots dieser Richtlinie bleiben.'],
  };
  for (const [locale, wanted] of Object.entries(texts)) {
    i18n.locale = locale;
    [0, 1, 2, 1000, null].forEach((n, i) => assert.ok(removalText(n).startsWith(wanted[i]), `${locale} ${n}: ${removalText(n)}`));
  }
});

test('the hint is only there while the policy is switched off', (context) => {
  let send;
  const before = globalThis.EventSource;
  globalThis.EventSource = class {
    addEventListener(name, f) {
      if (name === 'snapshot_policies') send = (policies) => f({ data: JSON.stringify({ policies }) });
    }
    close() {}
  };
  context.after(() => {
    stopLive();
    globalThis.EventSource = before;
  });
  startLive();
  const html = () => render(PolicySection, { props: { dataset: policy.dataset, snapshots: [], onSnapshotsChanged: () => {} } }).body;
  for (const locale of ['en', 'de']) {
    i18n.locale = locale;
    const hint = t('policy.offHint');
    for (const [policies, shown] of [[[], true], [[{ ...policy, enabled: false }], true], [[policy], false]]) {
      send(policies);
      const out = html();
      assert.ok(out.includes(t('policy.enabled')));
      assert.equal(out.includes(hint), shown, `${locale} ${JSON.stringify(policies)}`);
    }
  }
});
