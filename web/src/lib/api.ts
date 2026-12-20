// SPDX-License-Identifier: AGPL-3.0-only

/** An API error with the machine-readable code from the response body. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    readonly retryAfterSeconds?: number,
    /** A short English message from a system tool (e.g. zpool), if any. */
    readonly detail?: string,
    /** Problem per form field, if the request was refused because of them. */
    readonly fields?: Record<string, string>,
    /** A second code with the cause, e.g. why a test mail failed. */
    readonly reason?: string,
    /** Kernel name of the disk the error is about, if any. */
    readonly device?: string,
    /** The dataset property the error is about, if any. */
    readonly property?: string,
    /** Dataset properties that were changed before the error. */
    readonly applied?: string[],
    /** What is wrong with the configuration of Samba, if that is the reason. */
    readonly problems?: { code: string; detail?: string }[],
  ) {
    super(`HTTP ${status}: ${code}`);
  }
}

const csrfHeader = 'X-hamstor-CSRF';
const loginPath = '/api/auth/login';

let csrfToken: string | null = null;
let onUnauthorized: () => void = () => {};

/** Sets the CSRF token sent with every state-changing request. */
export function setCsrfToken(token: string | null): void {
  csrfToken = token;
}

/** Registers the callback for 401 responses (session missing or expired). */
export function setUnauthorizedHandler(handler: () => void): void {
  onUnauthorized = handler;
}

interface RequestOptions {
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
  body?: unknown;
  signal?: AbortSignal;
}

/**
 * Calls the API. Adds the CSRF header to state-changing requests, throws
 * ApiError for error responses and reports 401 to the unauthorized handler.
 * Returns undefined for 204 responses.
 */
export async function apiFetch<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const method = options.method ?? 'GET';
  const headers: Record<string, string> = {};
  if (options.body !== undefined) headers['Content-Type'] = 'application/json';
  if (method !== 'GET' && csrfToken) headers[csrfHeader] = csrfToken;

  const res = await fetch(path, {
    method,
    headers,
    body: options.body === undefined ? undefined : JSON.stringify(options.body),
    credentials: 'same-origin',
    cache: 'no-store',
    signal: options.signal,
  });

  if (!res.ok) {
    let code = 'unknown';
    let retryAfter: number | undefined;
    let detail: string | undefined;
    let fields: Record<string, string> | undefined;
    let reason: string | undefined;
    let device: string | undefined;
    let property: string | undefined;
    let applied: string[] | undefined;
    let problems: { code: string; detail?: string }[] | undefined;
    try {
      const body = (await res.json()) as {
        error?: string;
        retry_after_seconds?: number;
        message?: string;
        fields?: Record<string, string>;
        reason?: string;
        device?: string;
        property?: string;
        applied?: string[];
        problems?: { code: string; detail?: string }[];
      };
      code = body.error ?? code;
      retryAfter = body.retry_after_seconds;
      detail = body.message;
      fields = body.fields;
      reason = body.reason;
      device = body.device;
      property = body.property;
      applied = body.applied;
      problems = body.problems;
    } catch {
      // Not a JSON error body.
    }
    if (res.status === 401 && path !== loginPath) onUnauthorized();
    throw new ApiError(res.status, code, retryAfter, detail, fields, reason, device, property, applied, problems);
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}
