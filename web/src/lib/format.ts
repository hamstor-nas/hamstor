// SPDX-License-Identifier: AGPL-3.0-only

// Formatting of sizes, rates, durations and times for the active language.

import { i18n, t } from './i18n.svelte';

const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB', 'EiB'];

/** Formats bytes in binary units, e.g. 3.64 TiB (de: 3,64 TiB). The number
 *  of decimals depends on the value unless fractionDigits is given. */
export function formatBytes(bytes: number, fractionDigits?: number): string {
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  const digits = fractionDigits ?? (unit === 0 ? 0 : value < 10 ? 2 : value < 100 ? 1 : 0);
  const num = new Intl.NumberFormat(i18n.locale, { maximumFractionDigits: digits }).format(value);
  return `${num} ${units[unit]}`;
}

export function formatRate(bytesPerSecond: number): string {
  return `${formatBytes(bytesPerSecond)}/s`;
}

export function formatNumber(value: number, fractionDigits = 0): string {
  return new Intl.NumberFormat(i18n.locale, { maximumFractionDigits: fractionDigits }).format(value);
}

export function formatPercent(value: number, fractionDigits = 0): string {
  return `${formatNumber(value, fractionDigits)} %`;
}

/** Translation key and values for a remaining time, see durationParts. */
export interface DurationParts {
  key: 'duration.s' | 'duration.ms' | 'duration.m' | 'duration.hm';
  params: { h?: number; m?: number; s?: number };
}

/**
 * Splits a remaining time for display, rounding (never truncating):
 * under 60 s "N s"; under 10 min "M min S s"; under 1 h "M min" (nearest
 * minute); from 1 h "H h M min" (nearest minute). A value that rounds up
 * to the next step (e.g. 3599 s -> 60 min) is shown in that step
 * ("1 h 0 min"). Pure, so it can be checked without the UI.
 */
export function durationParts(seconds: number): DurationParts {
  const secs = Math.max(0, Math.round(seconds));
  if (secs < 60) return { key: 'duration.s', params: { s: secs } };
  if (secs < 600) return { key: 'duration.ms', params: { m: Math.floor(secs / 60), s: secs % 60 } };
  const mins = Math.round(secs / 60);
  if (mins < 60) return { key: 'duration.m', params: { m: mins } };
  return { key: 'duration.hm', params: { h: Math.floor(mins / 60), m: mins % 60 } };
}

/** Formats a remaining time, e.g. "45 s", "2 min 45 s", "25 min", "1 h 30 min". */
export function formatDuration(seconds: number): string {
  const { key, params } = durationParts(seconds);
  return t(key, params as Record<string, number>);
}

/** Formats an uptime, from one day on as days and hours ("12 d 5 h"). */
export function formatUptime(seconds: number): string {
  const hours = Math.floor(seconds / 3600);
  if (hours < 24) return formatDuration(seconds);
  return t('duration.dh', { d: formatNumber(Math.floor(hours / 24)), h: hours % 24 });
}

export function formatDateTime(iso: string): string {
  return new Date(iso).toLocaleString(i18n.locale, { dateStyle: 'medium', timeStyle: 'short' });
}

/** Formats the time of day as HH:MM. */
export function formatTime(iso: string): string {
  return new Date(iso).toLocaleTimeString(i18n.locale, { hour: '2-digit', minute: '2-digit' });
}

/** Formats power-on hours, e.g. "1.027 h" (de) with days in parentheses. */
export function formatHours(hours: number): string {
  if (hours < 48) return t('hours.short', { h: formatNumber(hours) });
  return t('hours.long', { h: formatNumber(hours), d: formatNumber(Math.floor(hours / 24)) });
}

export function formatTemperature(celsius: number): string {
  return `${formatNumber(celsius)} °C`;
}
