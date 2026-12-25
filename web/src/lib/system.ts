// SPDX-License-Identifier: AGPL-3.0-only

// Type of GET /api/system and the "system" server-sent event.

import type { Level } from './pools';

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
  ecc: ECC;
}

/**
 * Memory error counters of EDAC (/sys/devices/system/edac/mc). Not detected
 * is not "no ECC": the EDAC driver may not be loaded. Counters start at 0
 * with every boot; null: could not be read.
 */
export interface ECC {
  detected: boolean;
  /** The list of memory controllers could not be read. */
  unreadable?: boolean;
  controllers: MemoryController[];
}

export interface MemoryController {
  /** mc0, mc1, ... */
  name: string;
  corrected: number | null;
  uncorrectable: number | null;
  /** Errors not assigned to a module; only if the driver reports them. */
  corrected_noinfo?: number | null;
  uncorrectable_noinfo?: number | null;
  modules: MemoryModule[];
}

export interface MemoryModule {
  /** dimm0, rank0 or csrow0 */
  name: string;
  /** Label from the firmware or the driver, e.g. "DIMM_A1"; may be empty. */
  label: string;
  corrected: number | null;
  uncorrectable: number | null;
}

/**
 * The status of a controller: uncorrectable errors are critical. Corrected
 * errors are only shown: ECC did its job.
 */
export function eccLevel(c: { corrected: number | null; uncorrectable: number | null }): Level {
  if (c.uncorrectable !== null && c.uncorrectable > 0) return 'critical';
  if (c.uncorrectable === null || c.corrected === null) return 'unknown';
  return 'good';
}

/** The modules worth naming: those with errors or a counter that could not be read. */
export function modulesToName(c: MemoryController): MemoryModule[] {
  return c.modules.filter((m) => m.corrected !== 0 || m.uncorrectable !== 0);
}
