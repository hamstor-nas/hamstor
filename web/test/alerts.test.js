// SPDX-License-Identifier: AGPL-3.0-only

// Alerts on the Events page and the dashboard use the words of the mails.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { render } from 'svelte/server';
import mailDe from '../../internal/notify/locales/de.json';
import mailEn from '../../internal/notify/locales/en.json';
import de from '../src/locales/de.json';
import en from '../src/locales/en.json';

globalThis.document ??= { documentElement: {} };
globalThis.navigator ??= { languages: ['en'] };
// The links of an alert come from the router, which reads the address.
globalThis.location ??= { hash: '' };
globalThis.window ??= { addEventListener() {} };
const { i18n } = await import('../src/lib/i18n.svelte');
const { default: AlertText } = await import('../src/components/AlertText.svelte');

test('the texts of alerts are those of the mails', () => {
  for (const [page, mail] of [[en, mailEn], [de, mailDe]]) {
    const headlines = (texts, prefix) => Object.fromEntries(Object.entries(texts).filter(([k]) => k.startsWith(prefix)).map(([k, v]) => [k.slice(prefix.length), v]));
    assert.deepEqual(headlines(page, 'alert.headline.'), headlines(mail, 'headline.'));
    for (const [key, text] of Object.entries(mail)) {
      if (key.startsWith('reason.')) assert.equal(page[`alert.${key}`] ?? page[`drive.${key}`], text, key);
    }
  }
});

const html = (alert, event) => render(AlertText, { props: { alert: { severity: 'warning', since: '', ...alert }, event } }).body;
const shown = (alert, event) => html(alert, event).replace(/<\/div>/g, ' ').replace(/<[^>]*>/g, '').replace(/\s+/g, ' ').trim();

const pool = { type: 'pool_state', object: 'tank', reasons: [{ code: 'pool_state', params: { state: 'DEGRADED' } }] };
const drive = (...reasons) => ({ type: 'drive_health', object: 'sda', model: 'Model X', reasons });
const sectors = (value) => ({ code: 'reallocated_sectors', params: { value } });
const memory = (count) => ({ type: 'memory_errors', object: 'mc0', reasons: [{ code: 'memory_uncorrectable', params: { count } }] });
const snapshot = { type: 'snapshot_missing', object: 'tank/a', reasons: [{ code: 'snapshot_failed', params: { message: 'out of space' } }] };

test('an alert reads as in the mail', () => {
  for (const [alert, event, wantEn, wantDe] of [
    [pool, undefined, 'Pool tank is DEGRADED The pool state is DEGRADED.', 'Pool tank ist DEGRADED Der Zustand des Pools ist DEGRADED.'],
    [pool, 'raised', 'Pool tank is DEGRADED The pool state is DEGRADED.', 'Pool tank ist DEGRADED Der Zustand des Pools ist DEGRADED.'],
    [pool, 'cleared', 'Pool tank is ONLINE again', 'Pool tank ist wieder ONLINE'],
    [pool, 'gone', 'Pool tank (was DEGRADED)', 'Pool tank (war DEGRADED)'],
    [drive(sectors('1')), undefined, 'Drive sda has 1 reallocated sector (Model X) 1 reallocated sector.', 'Laufwerk sda hat 1 umgelagerten Sektor (Model X) 1 umgelagerter Sektor.'],
    [drive(sectors('8'), { code: 'smart_failed' }), 'worsened', "Drive sda has 2 S.M.A.R.T. problems (Model X) 8 reallocated sectors. The drive's overall S.M.A.R.T. assessment is FAILED.",
      'Laufwerk sda hat 2 S.M.A.R.T.-Probleme (Model X) 8 umgelagerte Sektoren. Die S.M.A.R.T.-Gesamtbewertung des Laufwerks ist FEHLGESCHLAGEN.'],
    [snapshot, undefined, 'Automatic snapshot of tank/a failed Failed: out of space', 'Automatischer Snapshot von tank/a fehlgeschlagen Fehlgeschlagen: out of space'],
    [snapshot, 'cleared', 'Automatic snapshots of tank/a work again', 'Automatische Snapshots von tank/a funktionieren wieder'],
    [memory('1'), undefined, 'Memory controller mc0 reports 1 uncorrectable error 1 uncorrectable memory error since the system started. Data in memory may have been damaged: check the memory modules, then run a scrub of the pools.',
      'Speichercontroller mc0 meldet 1 nicht korrigierbaren Fehler 1 nicht korrigierbarer Speicherfehler seit dem Start des Systems. Daten im Speicher können beschädigt sein: Speichermodule prüfen, danach einen Scrub der Pools starten.'],
    [memory('3'), 'cleared', 'Memory controller mc0 reports no uncorrectable errors any more', 'Speichercontroller mc0 meldet keine nicht korrigierbaren Fehler mehr'],
  ]) {
    i18n.locale = 'en';
    assert.equal(shown(alert, event), wantEn);
    i18n.locale = 'de';
    assert.equal(shown(alert, event), wantDe);
  }
  i18n.locale = 'en';
});

test('the name in the phrase is the link', () => {
  assert.match(html(pool), /Pool <a href="[^"]*tank">tank<\/a> is DEGRADED/);
  assert.match(html(memory('2')), /Memory controller <a href="#\/dashboard">mc0<\/a> reports 2 uncorrectable errors/);
});
