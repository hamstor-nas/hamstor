// SPDX-License-Identifier: AGPL-3.0-only

// Live state via server-sent events (GET /api/events). The browser
// reconnects by itself after network errors; when the server refuses the
// stream (e.g. 401, 503) this module checks the session and retries.

import { apiFetch } from './api';
import type { DatasetStatus } from './datasets';
import type { DriveStatus } from './drives';
import type { AlertStatus } from './notifications';
import type { PolicyList } from './policies';
import type { PoolStatus } from './pools';
import type { SystemInfo } from './system';

export type Connection = 'connecting' | 'open' | 'lost';

const retryMs = 5000;

let connection = $state<Connection>('connecting');
let pools = $state<PoolStatus | null>(null);
let datasets = $state<DatasetStatus | null>(null);
let policies = $state<PolicyList | null>(null);
let drives = $state<DriveStatus | null>(null);
let alerts = $state<AlertStatus | null>(null);
let system = $state<SystemInfo | null>(null);
let source: EventSource | null = null;
let retryTimer: ReturnType<typeof setTimeout> | undefined;
let wasOpen = false;

/** Connection state and the last received values; reactive. */
export const live = {
  get connection(): Connection {
    return connection;
  },
  get pools(): PoolStatus | null {
    return pools;
  },
  get datasets(): DatasetStatus | null {
    return datasets;
  },
  get policies(): PolicyList | null {
    return policies;
  },
  get drives(): DriveStatus | null {
    return drives;
  },
  get alerts(): AlertStatus | null {
    return alerts;
  },
  get system(): SystemInfo | null {
    return system;
  },
};

/** Asks the server for the session; a 401 logs the UI out. */
async function checkSession(): Promise<boolean> {
  try {
    await apiFetch('/api/auth/me');
    return true;
  } catch {
    return false;
  }
}

function connect(): void {
  const es = new EventSource('/api/events');
  source = es;
  es.onopen = () => {
    connection = 'open';
    wasOpen = true;
  };
  es.addEventListener('pools', (e) => {
    pools = JSON.parse((e as MessageEvent<string>).data) as PoolStatus;
  });
  es.addEventListener('datasets', (e) => {
    datasets = JSON.parse((e as MessageEvent<string>).data) as DatasetStatus;
  });
  es.addEventListener('snapshot_policies', (e) => {
    policies = JSON.parse((e as MessageEvent<string>).data) as PolicyList;
  });
  es.addEventListener('drives', (e) => {
    drives = JSON.parse((e as MessageEvent<string>).data) as DriveStatus;
  });
  es.addEventListener('alerts', (e) => {
    alerts = JSON.parse((e as MessageEvent<string>).data) as AlertStatus;
  });
  es.addEventListener('system', (e) => {
    system = JSON.parse((e as MessageEvent<string>).data) as SystemInfo;
  });
  es.addEventListener('session_ended', async () => {
    stop();
    // A 401 logs the UI out; otherwise (unlikely) connect again.
    if (await checkSession()) connect();
  });
  es.onerror = () => {
    if (wasOpen || es.readyState === EventSource.CLOSED) connection = 'lost';
    if (es.readyState !== EventSource.CLOSED) return; // the browser retries
    es.close();
    source = null;
    clearTimeout(retryTimer);
    retryTimer = setTimeout(async () => {
      if (await checkSession()) connect();
    }, retryMs);
  };
}

/** Opens the event stream (after login). */
export function startLive(): void {
  if (source) return;
  connection = 'connecting';
  wasOpen = false;
  connect();
}

function stop(): void {
  clearTimeout(retryTimer);
  source?.close();
  source = null;
}

/** Closes the stream and forgets the state (logout). */
export function stopLive(): void {
  stop();
  pools = null;
  datasets = null;
  policies = null;
  drives = null;
  alerts = null;
  system = null;
  connection = 'connecting';
}
