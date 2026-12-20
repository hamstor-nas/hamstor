// SPDX-License-Identifier: AGPL-3.0-only

// A one-time message carried across a page change, e.g. "Pool exported"
// after leaving the pool page. The next page shows and clears it.

let message = $state<string | null>(null);

export const flash = {
  get message(): string | null {
    return message;
  },
  set(text: string): void {
    message = text;
  },
  /** Returns the message and clears it. */
  take(): string | null {
    const m = message;
    message = null;
    return m;
  },
};
