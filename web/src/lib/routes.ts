// SPDX-License-Identifier: AGPL-3.0-only

// Which page belongs to a URL hash. Pure, tested in web/test/routes.test.js.

/** A part of the page of a dataset. */
export type DatasetSection = 'snapshots' | 'policy';

export type Route =
  | { page: 'dashboard' }
  | { page: 'pools' }
  | { page: 'pool'; name: string }
  | { page: 'datasets' }
  | { page: 'dataset'; name: string; section?: DatasetSection }
  | { page: 'snapshots' }
  | { page: 'drives' }
  | { page: 'drive'; id: string }
  | { page: 'shares'; protocol?: 'nfs' }
  | { page: 'users' }
  | { page: 'events' }
  | { page: 'settings' }
  | { page: 'notfound' };

/**
 * The path in a URL hash if it is a local path of this app, otherwise null:
 * it starts with a single "/" and has no "//", no backslash, no control
 * characters and no scheme, also not percent-encoded. The hash survives an
 * expired session and decides which page opens after the next login, and
 * anyone can put anything into a link.
 */
export function localPath(hash: string): string | null {
  const path = hash.replace(/^#/, '');
  let decoded: string;
  try {
    decoded = decodeURIComponent(path);
  } catch {
    return null;
  }
  for (const p of [path, decoded]) {
    // Without a leading "/" it could be a URL with a scheme.
    if (!p.startsWith('/') || p.includes('//') || /[\\\u0000-\u001f\u007f]/.test(p)) return null;
  }
  return path;
}

/** Pool names as ZFS allows them (see ValidPoolName in internal/zfs). */
const poolName = /^[A-Za-z][A-Za-z0-9_.: -]{0,254}$/;

/** A component of a dataset name below the pool (listedDatasetName there). */
const datasetComponent = /^[A-Za-z0-9_.: -]+$/;

/** After a dataset: opens its page at one of its parts. No name has a "?". */
export const sectionSuffix = (section: DatasetSection) => `?section=${section}`;

/** The dataset name in "/datasets/<pool>/<...>", or null. */
function datasetName(path: string): string | null {
  const [pool, ...rest] = path.split('/').slice(2).map(decodeURIComponent);
  if (!poolName.test(pool) || rest.some((c) => !datasetComponent.test(c) || c === '.' || c === '..')) return null;
  const name = [pool, ...rest].join('/');
  return name.length <= 255 ? name : null;
}

/** The page for a URL hash; anything unknown or not local is 'notfound'. */
export function parseRoute(hash: string): Route {
  if (hash === '' || hash === '#') return { page: 'dashboard' };
  const path = localPath(hash);
  if (path === null) return { page: 'notfound' };
  if (path === '/' || path === '/dashboard') return { page: 'dashboard' };
  if (path === '/pools') return { page: 'pools' };
  if (path === '/datasets') return { page: 'datasets' };
  if (path === '/snapshots') return { page: 'snapshots' };
  if (path.startsWith('/datasets/')) {
    const section = (['snapshots', 'policy'] as const).find((s) => path.endsWith(sectionSuffix(s)));
    const name = datasetName(section ? path.slice(0, -sectionSuffix(section).length) : path);
    if (name === null) return { page: 'notfound' };
    return section ? { page: 'dataset', name, section } : { page: 'dataset', name };
  }
  if (path === '/drives') return { page: 'drives' };
  if (path === '/shares') return { page: 'shares' };
  if (path === '/shares/nfs') return { page: 'shares', protocol: 'nfs' };
  if (path === '/users') return { page: 'users' };
  if (path === '/events') return { page: 'events' };
  if (path === '/settings' || path === '/settings/notifications') return { page: 'settings' };
  const d = /^\/drives\/([a-z][a-z0-9]{0,31})$/.exec(path);
  if (d) return { page: 'drive', id: d[1] };
  const m = /^\/pools\/([^/]+)$/.exec(path);
  if (m) {
    const name = decodeURIComponent(m[1]); // localPath checked that it decodes
    if (poolName.test(name)) return { page: 'pool', name };
  }
  return { page: 'notfound' };
}
