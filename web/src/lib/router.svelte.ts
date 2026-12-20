// SPDX-License-Identifier: AGPL-3.0-only

// Hash-based routing: #/dashboard, #/pools, #/pools/<name>, #/datasets,
// #/datasets/<pool>/<...>[?section=snapshots|policy], #/snapshots, #/drives,
// #/drives/<id>, #/shares[/nfs], #/users, #/events, #/settings/notifications. The server never sees the
// hash, so no server routes are needed. The hash stays when a session expires, so
// the same page opens after the next login; see localPath in routes.ts.

import { parseRoute, sectionSuffix, type Route } from './routes';

export type { Route };

let current = $state<Route>(parseRoute(location.hash));
window.addEventListener('hashchange', () => {
  current = parseRoute(location.hash);
});

/** The current route; reactive. */
export const router = {
  get route(): Route {
    return current;
  },
};

const dataset = (name: string) => `#/datasets/${name.split('/').map(encodeURIComponent).join('/')}`;

/** Link targets for href attributes. */
export const links = {
  dashboard: '#/dashboard',
  pools: '#/pools',
  pool: (name: string) => `#/pools/${encodeURIComponent(name)}`,
  datasets: '#/datasets',
  dataset,
  datasetSnapshots: (name: string) => dataset(name) + sectionSuffix('snapshots'),
  datasetPolicy: (name: string) => dataset(name) + sectionSuffix('policy'),
  snapshots: '#/snapshots',
  drives: '#/drives',
  drive: (id: string) => `#/drives/${encodeURIComponent(id)}`,
  shares: '#/shares',
  sharesNfs: '#/shares/nfs',
  users: '#/users',
  events: '#/events',
  notificationSettings: '#/settings/notifications',
};

export function navigate(href: string): void {
  location.hash = href;
}
