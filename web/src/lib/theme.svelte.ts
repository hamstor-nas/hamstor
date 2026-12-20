// SPDX-License-Identifier: AGPL-3.0-only

// Light/dark color scheme. "system" follows the browser or operating system
// setting; "light" and "dark" override it via <html data-theme>. The choice
// is remembered in the browser.

export const themeChoices = ['system', 'light', 'dark'] as const;
export type ThemeChoice = (typeof themeChoices)[number];

const storageKey = 'hamstor.theme';

function isThemeChoice(value: unknown): value is ThemeChoice {
  return typeof value === 'string' && (themeChoices as readonly string[]).includes(value);
}

function loadChoice(): ThemeChoice {
  try {
    const stored = localStorage.getItem(storageKey);
    if (isThemeChoice(stored)) return stored;
  } catch {
    // Storage may be unavailable.
  }
  return 'system';
}

function applyChoice(choice: ThemeChoice): void {
  if (choice === 'system') {
    delete document.documentElement.dataset.theme;
  } else {
    document.documentElement.dataset.theme = choice;
  }
}

const initialChoice = loadChoice();
let current = $state<ThemeChoice>(initialChoice);
applyChoice(initialChoice);

/** The selected color scheme. Assigning to `choice` switches it. */
export const theme = {
  get choice(): ThemeChoice {
    return current;
  },
  set choice(value: ThemeChoice) {
    current = value;
    applyChoice(value);
    try {
      localStorage.setItem(storageKey, value);
    } catch {
      // Not persisted; applies until reload.
    }
  },
};
