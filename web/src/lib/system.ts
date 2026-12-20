// SPDX-License-Identifier: AGPL-3.0-only

// Type of GET /api/system and the "system" server-sent event.

/** A value that could not be read is null (hostname: empty). */
export interface SystemInfo {
  hostname: string;
  /** Version of hamstor. */
  version: string;
  uptime_seconds: number | null;
  /** Load average over 1, 5 and 15 minutes. */
  load: [number, number, number] | null;
  cpus: number;
  memory: { total: number; used: number } | null;
}
