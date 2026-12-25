# Notifications

hamstor checks pools, drives, [automatic snapshots](ZFS.md#automatic-snapshots) and memory errors in the background, shows active alerts and an event log on the page **Events**, and can send e-mail. The mail settings are on the page **Settings**, section Notifications.

The checks and the Events page always work, also while e-mail is off and no browser is open. The switches in the settings only decide what is mailed.

## What is watched

| Alert | Raised when | Severity | Group |
|---|---|---|---|
| Pool state | The pool is not `ONLINE` | `DEGRADED`: warning; every other state (`FAULTED`, `UNAVAIL`, `SUSPENDED`, ...): critical | Pools |
| Pool errors | A device has read, write or checksum errors, or ZFS reports data errors | Device errors: warning; data errors: critical | Pools |
| Drive health | The drive is rated warning or critical (rules in [`DRIVES.md`](DRIVES.md)) | As rated | Drives |
| Drive temperature | The temperature is at or above a limit of the drive type | As rated | Drives |
| S.M.A.R.T. not readable | "Unknown (no data)" or "Read error", but only for a drive whose data was readable before | Warning | S.M.A.R.T. unreadable |
| Automatic snapshot missing | A snapshot was skipped (less than 5 % free, pool not `ONLINE` or `DEGRADED`, read-only, not imported or busy) or failed (message of `zfs`) | Warning | Automatic snapshots |
| Old automatic snapshots cannot be deleted | A snapshot that is no longer to be kept has holds or clones, or `zfs` reported an error | Warning | Automatic snapshots |
| Dataset with a snapshot policy missing | The dataset was destroyed or renamed | Warning | Automatic snapshots |
| Uncorrectable memory errors | A memory controller has counted uncorrectable errors since the system started (EDAC, see [DASHBOARD.md](DASHBOARD.md#memory-errors-ecc)) | Critical | Memory |

- Pools are checked every 60 seconds, drives every `drive_check_interval_seconds` (default 10 minutes) with fresh S.M.A.R.T. data. While a problem waits to be confirmed, the check runs at least once a minute.
- **Memory errors** are checked once a minute; this only reads files in `/sys`. The counters start at 0 with every boot, so there is no stored baseline: an uncorrectable error counted since the start is an alert, also right after a reboot. A new error while the alert is active is mailed as "Worse". The alert is resolved when the counter is 0 again, which in practice means after a reboot: that does not mean that the memory is fine, and the mail says so. A memory controller that is no longer reported (driver unloaded) ends the alert as "No longer present". Corrected errors are only shown on the dashboard. A counter that cannot be read neither raises nor ends an alert.
- The results of the automatic snapshots are checked once a minute; this runs no command. A missing snapshot is resolved when the next one is created, the two others when nothing is left to delete or the dataset is back. The alerts also end when the policy is removed or switched off. The alerts name at most 10 snapshots.
- **Sleeping drives are not woken** (`smartctl -n standby`). Some drives restart their own idle timer when they are asked for S.M.A.R.T. data; if such a drive no longer falls asleep, choose a check interval that is longer than its standby time.
- A drive that sleeps, or that reports "no S.M.A.R.T. support", neither raises nor ends an alert. "Not readable" ends only when the data is read again.
- While the pool state or the drive list cannot be read (e.g. ZFS module not loaded), alerts stay as they are.
- Drives are recognized by their serial number, so alerts survive a change of the kernel name (`sda` to `sdb`).
- **USB drives:** their S.M.A.R.T. data can be unreliable, so mails about them are off by default ("Include USB drives"). The Events page shows their alerts in any case.

## When mails are sent

- **New:** a problem must last for some time before it becomes an alert: **10 minutes for temperatures**, 30 seconds for everything else. Shorter problems leave no trace, and a temperature that drops below the limit in between starts the 10 minutes again.
- **Worse:** another mail is sent when the severity rises to critical, or when a new kind of finding appears (e.g. pending sectors in addition to reallocated ones). This has to last as long as for a new alert. A counter that keeps rising only shows up in the next reminder; the exception are uncorrectable memory errors, where every new one is mailed as "Worse".
- **Reminder:** every `reminder_hours` (default 24) while the alert is active. Old snapshots that cannot be deleted and missing datasets are reported **once**, without reminders.
- **Resolved:** when the problem is gone.
- **No longer present:** when the pool is no longer imported or the drive is no longer detected for 30 seconds. The alert ends, but the problem may still exist.
- Alerts that were already active when mail was switched on are mailed then.

Notifications within 60 seconds go into one mail. At most 20 mails are sent in any 60 minutes. All kinds listed above count; only test mails do not. Beyond that notifications are dropped from mail, not from the event log. The next mail that is allowed says "N more suppressed"; if nothing else is waiting, it is a mail of its own.

A mail that cannot be delivered is tried three times within about 10 minutes. Then it is given up: this is logged and shown in the event log, but never mailed. The alert is mailed again with the next reminder, or when the settings are saved.

Mails are plain text in English or German. The subject names the problem, e.g. `[hamstor nas] Warning: Pool tank is DEGRADED`; a mail about several alerts only gives their number. They contain the host name; for automatic snapshots also the names of dataset and snapshots.

### How a mail names a drive

hamstor never sends the full serial number. A mail names a drive by

- its kernel name, e.g. `sda`,
- its position: the pool and the vdev, e.g. "pool tank, mirror-0"; in a mail about a pool also the number of the device, e.g. "device 1 of mirror-0",
- the model (only in mails about a drive) and
- the **last 4 characters of the serial number**, e.g. `...A1B2`. If the serial number has fewer than 8 letters and digits, nothing of it is shown.

The names under `/dev/disk/by-id` and WWNs never appear in a mail, because they can contain the serial number; in messages of commands they are replaced by `[device]`. If hamstor does not know which drive is behind a device of a pool, the mail says "Unknown drive" and its position. That happens if the drive was already missing when hamstor started, or if `smartctl` is not installed. The full serial number is on the Drives pages, after login.

The logs, the audit log and the event log name a drive by its kernel name only.

## Mail server settings

| Setting | Default | Allowed values |
|---|---|---|
| `enabled` | `false` | Needs server, sender and at least one recipient |
| `host`, `port` | empty, `587` | Host name or IP address; 1–65535 |
| `security` | `starttls` | `starttls`, `smtps` (TLS from the start, usually port 465), `none` (usually port 25, only without a login) |
| `user`, `password` | empty | Login with PLAIN or LOGIN; both empty if the server needs none |
| `from`, `recipients` | empty | Plain addresses without a display name; at most 20 recipients |
| `language` | `en` | `en`, `de` |
| `groups.pools`, `groups.drives`, `groups.smart_unreadable`, `groups.snapshots`, `groups.memory` | `true` | Which groups are mailed |
| `include_usb` | `false` | Also mail about USB drives |
| `reminder_hours` | `24` | 1–720 |
| `drive_check_interval_seconds` | `600` | 60–86400 |

Changes take effect at once, without a restart.

**Send test mail** uses the saved settings, also while notifications are off, at most once every 10 seconds. If it fails, the page shows the reason and the answer of the mail server.

### Encryption

- The certificate of the mail server is always checked, and TLS 1.2 is the minimum. There is no option to skip the check.
- With `starttls`, hamstor stops if the server does not offer STARTTLS. It never falls back to an unencrypted connection.
- Certificates are checked against the system's list (package `ca-certificates`). For a mail server with a certificate of your own CA, add the CA to the system and restart hamstor:

  ```sh
  cp my-ca.crt /usr/local/share/ca-certificates/
  update-ca-certificates
  systemctl restart hamstor
  ```

- The name in the settings must match the certificate.

### Password

- The password is stored encrypted (AES-256-GCM, see [`CONFIG.md`](CONFIG.md#secrets-and-the-key-file)). It is write-only: the API only tells whether one is stored, and it never appears in logs or the audit log. If a mail server repeats it in an error message, it is replaced by `***`.
- It is only used with the server name, port and encryption it was entered for. After changing one of them it has to be entered again.
- Removing the user name removes the password.

## smartd

smartmontools installs and starts its own monitoring service, `smartd`. **hamstor does not use, configure or switch it off.** With Debian's default configuration, `smartd` sends its own mails to the local user `root` if the system can deliver mail (it needs `/usr/bin/mail`, e.g. from `bsd-mailx`, and a mail server). You can then get two messages about the same drive, one from `smartd` and one from hamstor. The mails and log messages of `smartd` are its own and can contain the full serial number.

If you do not want that, change it by hand:

- **No mails from `smartd`, but keep it running** (it still logs to the journal): in `/etc/smartd.conf`, remove `-m root -M exec /usr/share/smartmontools/smartd-runner` from the `DEVICESCAN` line, then run `systemctl restart smartmontools`.
- **Switch `smartd` off:** `systemctl disable --now smartmontools`. The drives are then watched by hamstor only. To switch it on again: `systemctl enable --now smartmontools`.

## Files

| File (in the state directory `/var/lib/hamstor`) | Content |
|---|---|
| `notifications.json` | The settings above, with the encrypted password |
| `notifications/state.json` | Active alerts, waiting mails, and which drives were readable before. Contains the last 4 characters of serial numbers, not the full ones |
| `notifications/events.json` | The last 200 events |

The files have mode 0600, the directory `notifications` 0700. Alerts, waiting mails, reminders and the hourly limit survive a restart. A file that cannot be read is renamed to `<name>.invalid` and logged as an error; hamstor then starts with the defaults, which means **e-mail is off** until the settings are saved again.

## API

All endpoints need a session; `PUT` and `POST` also need the CSRF header (see [`AUTH.md`](AUTH.md)).

| Endpoint | Purpose |
|---|---|
| `GET /api/alerts/active` | Active alerts, critical first |
| `GET /api/event-log` | Last 200 events, newest first (`GET /api/events` is the live stream) |
| `GET /api/notifications/settings` | Settings; `password_set` instead of the password |
| `PUT /api/notifications/settings` | Changes settings. Missing fields keep their value; an empty `password` removes it. `400 invalid_settings` lists the problem per field |
| `POST /api/notifications/test` | Sends a test mail. `409 settings_incomplete`, `429 rate_limited`, `502 test_failed` with `reason` and `message` |

The live stream sends the active alerts as the event `alerts`.

Audit actions: `notifications.settings.update` (old and new value of the changed settings; `login_data` says whether the password was `set`, `removed` or `unchanged`) and `notifications.test`.

## Limits

- hamstor cannot report its own failure: if the system or the service is down, no mail is sent.
- If `zpool` hangs in the kernel, the pool check waits for it and pool alerts stay as they are. Drive checks and mails go on.
- Not covered yet: pool capacity, scrub and resilver results, self-tests.
