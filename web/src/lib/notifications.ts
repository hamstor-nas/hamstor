// SPDX-License-Identifier: AGPL-3.0-only

// Types and calls of the notification API: active alerts (also the "alerts"
// server-sent event), the event log and the mail settings.

import { apiFetch } from './api';

export type Severity = 'warning' | 'critical';

export interface AlertReason {
  code: string;
  params?: Record<string, string>;
}

export interface Alert {
  type: 'pool_state' | 'pool_errors' | 'drive_health' | 'drive_temperature' | 'drive_unreadable' | 'snapshot_missing' | 'snapshot_retention' | 'snapshot_orphaned' | 'memory_errors';
  severity: Severity;
  object: string;
  model?: string;
  usb?: boolean;
  reasons: AlertReason[];
  since: string;
}

export interface AlertStatus {
  alerts: Alert[];
  /** Changes with every new entry of the event log. */
  last_event: number;
}

export interface LogEvent {
  id: number;
  time: string;
  type: 'raised' | 'worsened' | 'cleared' | 'gone' | 'mail_sent' | 'mail_failed' | 'mail_suppressed';
  alert?: Alert;
  count?: number;
  rejected?: number;
  error?: string;
  message?: string;
}

export interface NotificationSettings {
  enabled: boolean;
  host: string;
  port: number;
  security: 'starttls' | 'smtps' | 'none';
  user: string;
  from: string;
  recipients: string[];
  language: 'en' | 'de';
  groups: { pools: boolean; drives: boolean; smart_unreadable: boolean; snapshots: boolean; memory: boolean };
  include_usb: boolean;
  reminder_hours: number;
  drive_check_interval_seconds: number;
  password_set: boolean;
}

export function fetchActiveAlerts(signal?: AbortSignal): Promise<AlertStatus> {
  return apiFetch<AlertStatus>('/api/alerts/active', { signal });
}

export async function fetchEvents(signal?: AbortSignal): Promise<LogEvent[]> {
  return (await apiFetch<{ events: LogEvent[] }>('/api/event-log', { signal })).events;
}

export function fetchSettings(signal?: AbortSignal): Promise<NotificationSettings> {
  return apiFetch<NotificationSettings>('/api/notifications/settings', { signal });
}

/** Saves the settings. password: undefined keeps the stored one, '' removes it. */
export function saveSettings(s: NotificationSettings, password?: string): Promise<NotificationSettings> {
  const { password_set: _, ...settings } = s;
  return apiFetch<NotificationSettings>('/api/notifications/settings', {
    method: 'PUT',
    body: password === undefined ? settings : { ...settings, password },
  });
}

/** Sends a test mail with the saved settings. */
export function sendTestMail(): Promise<{ recipients: number; rejected: number }> {
  return apiFetch('/api/notifications/test', { method: 'POST' });
}
