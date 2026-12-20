// SPDX-License-Identifier: AGPL-3.0-only

// Login state of the UI. The session itself is an HttpOnly cookie that the
// frontend cannot read; it only keeps the user name, expiry and CSRF token.

import { apiFetch, setCsrfToken, setUnauthorizedHandler } from './api';

/** Body of POST /api/auth/login and GET /api/auth/me. */
export interface SessionInfo {
  username: string;
  expires_at: string;
  csrf_token: string;
}

type SessionState = 'loading' | 'anonymous' | 'authenticated';

let state = $state<SessionState>('loading');
let info = $state<SessionInfo | null>(null);
let expiryTimer: ReturnType<typeof setTimeout> | undefined;

/** Current login state; reactive. */
export const session = {
  get state(): SessionState {
    return state;
  },
  get info(): SessionInfo | null {
    return info;
  },
};

function apply(next: SessionInfo | null): void {
  info = next;
  state = next ? 'authenticated' : 'anonymous';
  setCsrfToken(next?.csrf_token ?? null);

  clearTimeout(expiryTimer);
  if (next) {
    // When the idle timeout has passed, ask the server; it answers 401
    // unless another tab kept the session alive.
    const ms = new Date(next.expires_at).getTime() - Date.now() + 1000;
    expiryTimer = setTimeout(() => void loadSession(), Math.max(ms, 1000));
  }
}

setUnauthorizedHandler(() => apply(null));

/** Asks the server whether a session exists (e.g. after a reload). */
export async function loadSession(): Promise<void> {
  try {
    apply(await apiFetch<SessionInfo>('/api/auth/me'));
  } catch {
    apply(null);
  }
}

/** Logs in; throws ApiError on failure. */
export async function login(username: string, password: string): Promise<void> {
  apply(await apiFetch<SessionInfo>('/api/auth/login', { method: 'POST', body: { username, password } }));
}

/** Logs out; the UI returns to the login page even if the request fails. */
export async function logout(): Promise<void> {
  try {
    await apiFetch<void>('/api/auth/logout', { method: 'POST' });
  } catch {
    // Session may already be gone.
  } finally {
    location.hash = '#/dashboard'; // start page of the next login
    apply(null);
  }
}
