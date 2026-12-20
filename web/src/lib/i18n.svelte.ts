// SPDX-License-Identifier: AGPL-3.0-only

// Minimal i18n: flat message keys, one JSON file per language. English is
// the reference; the type below makes the build fail if a German key is
// missing. The selected language is remembered in the browser.

import en from '../locales/en.json';
import de from '../locales/de.json';

export type Messages = typeof en;
export type MessageKey = keyof Messages;

export const messages = { de, en } satisfies Record<string, Messages>;
export type Locale = keyof typeof messages;
export const supportedLocales = Object.keys(messages) as Locale[];

const fallbackLocale: Locale = 'en';
const storageKey = 'hamstor.locale';

function isLocale(value: unknown): value is Locale {
  return typeof value === 'string' && value in messages;
}

function detectLocale(): Locale {
  try {
    const stored = localStorage.getItem(storageKey);
    if (isLocale(stored)) return stored;
  } catch {
    // Storage may be unavailable (private mode, blocked site data).
  }
  for (const lang of navigator.languages ?? [navigator.language]) {
    const base = lang.toLowerCase().split('-')[0];
    if (isLocale(base)) return base;
  }
  return fallbackLocale;
}

const initialLocale = detectLocale();
let current = $state<Locale>(initialLocale);
document.documentElement.lang = initialLocale;

/** The active language. Assigning to `locale` switches the UI language. */
export const i18n = {
  get locale(): Locale {
    return current;
  },
  set locale(value: Locale) {
    current = value;
    document.documentElement.lang = value;
    try {
      localStorage.setItem(storageKey, value);
    } catch {
      // Not persisted; the choice still applies until reload.
    }
  },
};

/**
 * Returns the message for key in the active language. Placeholders like
 * {name} are replaced from params. If "count" or "value" is 1 and there is a
 * text for that (key.one), it is used; a 0 takes the plural in both languages.
 * The mails do the same (internal/notify/text.go). Reactive when used in markup.
 */
export function t(key: MessageKey, params?: Record<string, string | number>): string {
  const one = `${key}.one` as MessageKey;
  if (String(params?.count ?? params?.value) === '1' && one in messages[fallbackLocale]) key = one;
  let text: string = messages[current][key] ?? messages[fallbackLocale][key] ?? key;
  if (params) {
    for (const [name, value] of Object.entries(params)) {
      text = text.replaceAll(`{${name}}`, String(value));
    }
  }
  return text;
}
