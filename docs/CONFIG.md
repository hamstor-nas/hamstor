# Configuration

hamstor keeps its files in two directories, both owned by root with mode 0700. The service creates them and the files below when they are missing; the package creates the directories on installation and deletes them on `apt purge` (see [INSTALL.md](INSTALL.md#uninstalling)). The system state (ZFS, users) is never stored in them; `accounts.json` only notes which accounts hamstor may change.

**Configuration directory** `/etc/hamstor/` (flag `--config-dir`): the files an administrator may edit or replace.

| File | Content | Mode |
|---|---|---|
| `config.json` | Settings (this document) | 0600 |
| `config.json.bak-v<N>-<timestamp>` | Backup made before migrating an older `config.json` | 0600 |
| `tls-cert.pem`, `tls-key.pem` | TLS certificate and key, self-signed on first start; replace them with your own (see [INSTALL.md](INSTALL.md#certificate)) | 0644, 0600 |

**State directory** `/var/lib/hamstor/` (flag `--state-dir`): what the service writes by itself. Change these files only through the UI.

| File | Content | Mode |
|---|---|---|
| `notifications.json` | Notification settings, changed in the UI (see [`NOTIFICATIONS.md`](NOTIFICATIONS.md)) | 0600 |
| `snapshot-policies.json`, `snapshot-policies-state.json` | Policies for automatic snapshots, changed in the UI, and their last runs (see [`ZFS.md`](ZFS.md#automatic-snapshots)) | 0600 |
| `accounts.json` | Which users and groups hamstor created, and numbers used before (see [`USERS.md`](USERS.md#how-hamstor-recognizes-its-users)) | 0600 |
| `notifications/` | Active alerts, waiting mails and the event log | 0700 (files 0600) |
| `secret.key` | Key for encrypted secrets, created on first use | 0600 |

All files are written atomically: temporary file in the same directory, fsync, rename. **Back up both directories**; see [Secrets and the key file](#secrets-and-the-key-file) for `secret.key`.

## config.json

Created with the default values on first start. Keys that are missing from an existing file take their default value; unknown keys are rejected so that typos do not go unnoticed. The file is validated at startup; if a value is invalid, hamstor does not start and names every invalid key in the error message (see `journalctl -u hamstor`).

Changes take effect after a restart (`systemctl restart hamstor`).

```json
{
  "config_version": 1,
  "server": {
    "bind_address": "",
    "port": 8443
  },
  "logging": {
    "level": "info"
  },
  "auth": {
    "admin_group": "hamstor-admin",
    "session_timeout_minutes": 30,
    "max_failed_logins": 5,
    "lockout_minutes": 15
  },
  "zfs": {
    "poll_interval_seconds": 5,
    "import_search_paths": ["/dev/disk/by-id"]
  },
  "drives": {
    "smart_cache_seconds": 60
  }
}
```

| Key | Default | Allowed values | Meaning |
|---|---|---|---|
| `config_version` | `1` | set by hamstor | Version of the file format, see Migration |
| `server.bind_address` | `""` | empty or an IPv4/IPv6 address | Address to listen on; empty means all interfaces |
| `server.port` | `8443` | 1–65535 | HTTPS port |
| `logging.level` | `"info"` | `"info"`, `"debug"` | Minimum level of the application and audit log |
| `auth.admin_group` | `"hamstor-admin"` | group name: lowercase letters, digits, `_`, `-`, starting with a letter or `_`, at most 32 characters | Members of this group may log in |
| `auth.session_timeout_minutes` | `30` | 1–1440 | Session ends after this many minutes without an authenticated request |
| `auth.max_failed_logins` | `5` | 1–100 | Failed logins from one source IP (within `lockout_minutes`) before it is blocked |
| `auth.lockout_minutes` | `15` | 1–1440 | How long a source IP stays blocked; also the window for counting failures |
| `zfs.poll_interval_seconds` | `5` | 2–300 | How often the pool state is read while at least one browser has the live view open |
| `zfs.import_search_paths` | `["/dev/disk/by-id"]` | 1–16 distinct absolute, clean directory paths (no trailing `/`, no `.` or `..`, no control characters, at most 1024 bytes each) | Directories searched for importable pools (`zpool import -d <dir>` for each) |
| `drives.smart_cache_seconds` | `60` | 30–3600 | How long S.M.A.R.T. data of a drive is reused before smartctl runs again; also the poll interval of the drives live view |

The `auth` values control the login; see [`AUTH.md`](AUTH.md). Failed logins are counted within a window of `lockout_minutes` (there is no separate window setting). Sessions are kept in memory: changing these values and restarting ends all sessions.

`zfs.poll_interval_seconds` controls the live view of the pools (see [`ZFS.md`](ZFS.md)). The datasets are read every 10 seconds, or at this interval if it is longer. hamstor runs `zpool` only while a browser is connected to the event stream; with no browser open, only the notification check runs, every 60 seconds. Lower values update the UI faster but run `zpool` more often. A file written before this key existed takes the default.

`zfs.import_search_paths` is used by "Import pool" (see [`ZFS.md`](ZFS.md#import)). The default `/dev/disk/by-id` finds pools on real disks by stable names. For pools on files or other device directories, list those directories, e.g. `["/dev/disk/by-id", "/srv/pools"]`. Whether a directory exists is checked at scan time: a missing one is reported in the scan result, it does not stop hamstor from starting. A file written before this key existed takes the default.

`drives.smart_cache_seconds` limits how often `smartctl` runs (see [`DRIVES.md`](DRIVES.md)): page loads and the live view use the cached data, and drives in standby are never woken up. The background check of the drives has its own interval in the notification settings and always reads fresh data (see [`NOTIFICATIONS.md`](NOTIFICATIONS.md)).

## Precedence

For the listen address: **command-line flag > config.json > built-in default**.

- `--listen 127.0.0.1:9443` replaces `server.bind_address` and `server.port` for this run. The file is not changed.
- Without the flag, `server.bind_address` and `server.port` from `config.json` are used.
- A key missing from `config.json` takes its default value.

The log shows which one was used (`msg="listening for HTTPS" ... source=flag` or `source=config`).

## Migration

`config_version` is an integer that hamstor raises when the file format changes. At startup:

- **Same version:** the file is used as it is.
- **Older version:** hamstor first copies the file to `config.json.bak-v<old version>-<UTC timestamp>` (e.g. `config.json.bak-v1-20261121T183000Z`), then migrates it one version at a time, validates the result and only then writes it back. If a step fails, the original file stays unchanged.
- **Newer version** (after a downgrade): hamstor refuses to start rather than misread the file. Restore the backup that matches the installed version.

## Secrets and the key file

Secrets that hamstor has to use in plaintext itself (the password of the mail server) are stored in `notifications.json` encrypted with AES-256-GCM, as text of the form `v1:<base64>`. Passwords of system users and of the login are never stored; PAM handles them.

- The key is 32 random bytes, base64 encoded, in `secret.key`. It is created the first time a secret is encrypted and is never written into another file.
- hamstor refuses to use `secret.key` if group or others have any access to it; the error message names the file and the fix (`chmod 600 /var/lib/hamstor/secret.key`).
- **Back up `secret.key` separately** from the other files. Without it, encrypted values cannot be decrypted and have to be entered again. With it, anyone holding a copy of `notifications.json` can decrypt them.
- This protects against accidental disclosure of the configuration (backup, copy), not against an attacker with root access to the server.

## Logs

Logs go to journald (`journalctl -u hamstor`). Every record has a `log_type` field: `app` for the application and error log, `audit` for write actions. Filter the audit log with:

```sh
journalctl -u hamstor | grep 'log_type=audit'
```

Audit records contain `user`, `source_ip`, `action`, `target`, `result` (`success`, `refused` with `reason` when a check rejected the action, or `error` with `error` for a failure), and for changes `old_value` and `new_value`. If a change concerns several fields, each has its own pair instead, e.g. `old_enabled=false new_enabled=true`. `none` stands for a value that does not exist and for an empty list; lists are written as `a,b`, and numbers per name as `hourly:24,daily:7`. Automatic actions use the user `system`. Successful actions are logged at level INFO, refused and failed ones at WARN. Secret values and values under keys containing `password`, `secret`, `token` or `key` appear as `***` in both logs.
