# Requirements: hamstor - web interface for ZFS-based NAS

Status: 2027-01-01 · written for version 0.1 (released as 0.1.0 on 2026-12-25) and continued for later versions

## Vision

A web interface for ZFS-based NAS, running on Debian, that does not only display users, drives, ZFS and system settings, but also sets them up and configures them directly, including live status and S.M.A.R.T. values.

hamstor consists of a single program (single binary) without an external web server, database or PHP, and runs as a service on the homelab server itself.

## Decisions made

These fundamental decisions have been made together and form the basis of all further requirements.

| Topic | Decision | Rationale |
|---|---|---|
| Backend | Go, single binary with built-in HTTPS server | KISS, no web server, no database, simple deployment |
| Frontend | Svelte (SPA), embedded in the binary | Small, fast code without a large runtime library, well suited for live status |
| ZFS and SMART access | CLI calls (`zpool`, `zfs`, `smartctl --json`) | Stable interface, no linking against libzfs |
| Privileges | Service runs as root, with systemd hardening | ZFS, user management and SMART require root; one process instead of two |
| Authentication | Linux system users via PAM | No separate user database |
| Live updates | Server-Sent Events (SSE) on `GET /api/events` | Updates flow only from server to browser; works over plain HTTPS with the Go standard library, the browser reconnects by itself, and the session cookie applies as for every other request |
| Configuration | JSON, nested with descriptive keys, in `/etc/hamstor/` (what an admin may edit or replace) and `/var/lib/hamstor/` (what the service writes) | Human-readable; Debian's standard places for configuration and state |
| Installation | `.deb` package, installed with apt; all release artifacts signed with one minisign key | No additional package source needed; apt resolves the dependencies from the Debian sources |
| Access | Built-in HTTPS, self-signed certificate, optionally your own | No reverse proxy needed |
| UI language | German and English (i18n) | Multilingual from the start |
| MVP scope | ZFS pools, datasets and snapshots, drives and S.M.A.R.T., users and groups, system | Core of the vision |
| Notifications | Email via a freely configurable SMTP server (STARTTLS, TLS, unencrypted; password or no authentication) | Every user configures their own mail server |
| Passwords | No plaintext storage: login via PAM (hash in the system), own secrets encrypted with AES-256-GCM, key file readable by root only | Common standard methods, Go standard library and Debian built-ins |
| Login permission | Own group, created during package installation, name changeable in the config | Login with a personal account, traceable per person |
| Logging | journald, with an audit log of write actions and an application/error log | Debian standard, no custom log management |
| Tool name | hamstor, always written in lowercase (also at the start of a sentence and in the UI), not an acronym; package, service, paths (see Install paths) hamstor, group hamstor-admin | Short, and the same word in paths, the package, the service and the group |
| Install paths | Decided 2026-12-16, replacing `/opt/hamstor/` (before the first release, so no migration of old installations): the program in `/usr/lib/hamstor/hamstor` (no link into `PATH`); files an admin may edit or replace (`config.json`, TLS certificate and key) in `/etc/hamstor/`; state and secrets the service writes (secret key, settings made in the UI, snapshot policies, account list, notification state) in `/var/lib/hamstor/`. Both directories root:root, mode 0700, kept on `apt remove`, deleted on `apt purge` | Debian Policy and the FHS (packages do not install into `/opt`), a lintian-clean package without overrides for it, and the standard places that backups of a Debian system already cover |

## Basic requirements

The target platform is exclusively the current Debian stable on x86-64, without third-party package sources.

- **Operating system:** Debian stable (currently Debian 13 "Trixie") on the x86-64 architecture (arm64 is not supported). Support is added for each new stable release.
- **Package sources:** Official Debian sources only. In addition to `main`, the `contrib` component is required because OpenZFS lives there. Further package sources are not allowed.
- **ZFS:** OpenZFS from Debian (`zfs-dkms`, `zfsutils-linux`). The kernel module is built locally via DKMS, which requires matching kernel headers. The tool checks at startup whether the module and tools are available.
- **Further dependencies:** Packages from Debian only, e.g. `smartmontools` and minisign (signature check of the release artifacts before installation). The list is kept as short as possible.
- **Prerequisites:** A standard installation of Debian stable on an x86-64 system, without a desktop environment. Required are root privileges (root or sudo) for the installation and network access to the Debian package sources and to the release source of the tool. For ZFS, the `contrib` component and kernel headers matching the running kernel are needed. The operating system resides on its own drive; ZFS root is not required and is not managed by the tool. **The package never changes apt sources:** `zfsutils-linux` is only recommended, so the package installs without `contrib`, and hamstor runs and shows "ZFS not available" until ZFS is installed. `docs/INSTALL.md` explains how to enable `contrib` (one-line and deb822 format) and install `zfsutils-linux` and `zfs-dkms`. Hardware recommendation: at least 8 GB RAM; ECC memory is desirable but not required.
- **License:** hamstor is licensed under the GNU Affero General Public License, version 3 only (SPDX: AGPL-3.0-only). Every source file starts with the line `SPDX-License-Identifier: AGPL-3.0-only`, and the README states the license. Dependencies must be compatible with the AGPL (e.g. MIT, BSD, Apache-2.0). Their licenses are checked and listed in a file with third-party notices. OpenZFS and smartmontools are only invoked as programs and not linked. The license file belongs in the repository and in the release.

## Architecture and infrastructure

One process, one binary, no further components: the KISS principle applies everywhere it does not limit functionality.

- **One program:** Go binary with embedded frontend and built-in HTTPS server. No separate web server, no database, no PHP. It is built natively on Debian x86-64; the PAM integration uses cgo and libpam.
- **Modularity:** Every function (pools, datasets, drives, users, more later) is a module of its own with its own API, its own configuration section and its own UI page. New modules can be added without changing the core.
- **System access:** Via CLI tools with fixed arguments (never as a shell string) and machine-readable output where available. The system state (ZFS, users) remains the single source of truth; the tool keeps no copy of it.
- **Live status:** The display is updated without reloading via server push with Server-Sent Events (SSE), see Decisions made.
- **Configuration:** In `/etc/hamstor/` (`config.json`, TLS certificate and key) and `/var/lib/hamstor/` (everything the service writes itself), JSON, indented and nested with descriptive keys. Files are written atomically (temporary file, then rename). Files containing secrets, e.g. the TLS key, are readable by root only.
- **Operation:** systemd service as root with the hardening options that are compatible with the required privileges. By default the UI listens on port 8443 on all interfaces; port and bind address can be changed in the config.
- **Installation:** hamstor is delivered as a `.deb` package for Debian stable on amd64 and installed with apt (e.g. `apt install ./hamstor_<version>_amd64.deb`), after its signature has been verified (see Updates of the tool). The package installs the binary to `/usr/lib/hamstor/`, declares its dependencies so that apt installs them from the Debian sources (`libc6`, `libpam0g`, `libpam-runtime`, `passwd`; packages for later modules, e.g. `smartmontools` or `minisign`, are added with those modules), recommends `zfsutils-linux`, creates the admin group, sets up the systemd unit and never overwrites `config/` on updates. **Nobody is added to the admin group automatically;** after installation the package prints the command `usermod -aG hamstor-admin <user>`. Debian 13 stores the journal persistently by default (`/var/log/journal`), so the package does not change journald. Building the ZFS module via DKMS can take a few minutes.
- **Checks during installation:** Architecture and Debian release follow from the package (amd64, dependency versions of Debian 13). Kernel headers are **not** a dependency. If ZFS is not installed or its kernel module is not loaded, the installation prints a warning with a pointer to `docs/INSTALL.md`; it **never aborts** because of ZFS.
- **Signature check before installation:** Every release artifact is signed with minisign (one key for all artifacts, see Updates of the tool). The download instructions describe how to verify the package with `minisign -V` and the published public key before installing it, and how to obtain it (browser, `curl` or `wget`, alternatively copying via scp).

### Updates of the tool

hamstor is updated from the console by installing the newer `.deb` package, after verifying its signature, with the possibility to roll back.

- **Update path:** The newer package is installed with apt in the same way as the first installation. It keeps `config/` and restarts the service. The UI shows the installed version.
- **Dependencies during an update:** If a new version needs additional Debian packages, it declares them and apt installs them together with the update. If that fails, apt leaves the installed version in place.
- **Release source:** Decided: a GitHub Release per version with four files: the `.deb` package, its `.buildinfo` file (so that others can check the build; no trace of the build machine in it), `SHA256SUMS` (covering both) and `SHA256SUMS.minisig`. No APT repository for now. Versions follow SemVer; the first release is 0.1.0 with the tag `v0.1.0`, built as `hamstor_0.1.0_amd64.deb`; other builds keep the git-based version. Release packages are built in a clean Debian 13 amd64 container with podman. Procedure and tools: `docs/RELEASING.md`, `packaging/release/`.
- **Verification:** Before installation, the package is verified with its minisign signature and its SHA-256 checksum. A package that fails verification must not be installed.
- **Signing key:** One minisign key signs `SHA256SUMS`, which lists the checksums of all files of a release. The secret key is kept offline, passphrase-protected, with a backup; never in the repository, a VM, a container or a log. The public key is kept in the repository (`packaging/release/hamstor-minisign.pub`) and shipped in the package (`/usr/share/hamstor/hamstor-minisign.pub`), so that later updates from within hamstor can be verified with it (see Future extensions). It is also published in the documentation (`docs/INSTALL.md`).
- **Rollback:** Before every update, `config/` is backed up. The previous version can be restored by installing its `.deb` package again.
- **Config migration:** The configuration files carry a version number. At startup, the tool adapts older files automatically after backing them up.
- The signature is verified with minisign, which is included in Debian.

## Functional requirements (MVP)

The first version comprises five modules. The detail points describe the scope of the first version and will be adjusted after testing as needed.

### ZFS pools

- Overview of all pools: size, used, free, fragmentation, health
- Detailed status per pool: vdev tree, error counters, scrub and resilver progress
- Create a pool (stripe, mirror, RAIDZ1–3; further vdev types see Future extensions) with important properties such as `ashift` and compression
- Delete a pool with a safety prompt
- Import and export a pool
- Start and stop a scrub
- **Scheduled scrubs:** Each pool can have its own schedule in cron format (5 fields). The tool runs it with its own scheduler, without system cron. The UI validates the input and shows the next run times. If a scrub is already running for the pool, the scheduled one is skipped and noted in the audit log.
- **Root pool protection:** The tool detects a pool that contains the running operating system (dataset for `/`, `/boot` or `/usr`). It is marked in the UI; deleting and exporting the pool as well as rolling back and deleting its root datasets are blocked, even with confirmation. The block can only be bypassed from the console. Other management remains possible in a limited way, see Future extensions (ZFS root systems).
- **Status (version 0.1, steps 4, 7a, 7b, 7c and 7d):** pool overview and detailed status are implemented with live updates (step 4). Step 7a added the write-action framework (fixed operations, pool name checked against a fresh pool list, state preconditions with zpool as the final judge, command preview, confirmation levels "simple" and "typed", one action per pool, an audit entry for every attempt) and the first actions: start, pause, resume and stop a scrub, and clear errors (`docs/ZFS.md`). Step 7b added export (typed confirmation, no force option) and import (scan of `zfs.import_search_paths` on request, import by GUID from a fresh scan, read-only option, force only when needed and with typed confirmation, name conflicts refused). Root pool protection, as decided: export is refused for the pools behind `/`, `/boot`, `/usr`, `/var`, `/etc/hamstor` and `/var/lib/hamstor` (resolved with `findmnt --target`), and for all pools if they cannot be determined; destroy will use the same guard. Step 7c added offline, online and replace of devices (by vdev GUID; new disk only from a list of clean whole disks; replace refused on protected pools; logs carry vdev GUIDs and kernel names only). Step 7d added creating a pool (stripe, mirror, RAIDZ1–3 as one vdev group; disks only from the list of clean disks, never `-f`; command preview and typed confirmation). Destroy and scheduled scrubs are still open; spare, log, cache and special vdevs moved to the future extensions.
- **Tested on a physical server** on 2026-12-29 (Debian 13, ZFS 2.3.9, two SATA 2.5-inch 1 TB hard disks behind an LSI SAS2008 HBA with IT firmware):
  - A mirror of the two drives was created, with a dataset and a manual snapshot; pool `ONLINE`. The pool commands use the `wwn-` names under `/dev/disk/by-id/`.
  - Hot unplug: the data cable of one drive was pulled while the pool was running (`zfs-zed` active), once for each drive. The pool became `DEGRADED` and kept working; the dashboard, the pool page and the event log showed the alert, and a mail arrived. After reconnecting, the drive came back by itself, and a resilver of 1.77 GiB took 18 seconds without errors. The dashboard returned to "Everything is fine", and a second mail reported the pool online again.
  - While a drive is unplugged, the drive list does not show it at all; only the pool alert shows the problem (see "Placeholder for a missing drive" under [Further open tasks](#further-open-tasks)).

### ZFS datasets and snapshots

- Create, change and delete datasets and zvols
- Edit properties, e.g. compression, quota, reservation, recordsize, mountpoint
- Create and delete snapshots, rollback, clone
- Overview of used space per dataset and snapshot
- Automatic snapshots: schedule (e.g. hourly, daily, weekly) and retention configurable per dataset. The tool runs the scheduled tasks itself, without cron and without additional packages.
- Telling automatic and manual snapshots apart:
  - Automatic snapshots are named `hamstor-auto-<class>-YYYYMMDD-HHMMSS` and marked with the ZFS user properties `org.hamstor:auto=<policy id>` and `org.hamstor:auto-classes=<list>`, set at creation. The property is the authoritative marker; the name prefix is for readability.
  - Retention may only delete snapshots that have **both** the property and the prefix. It never touches any other snapshot. Snapshots inherit user properties from their dataset, so the property only counts if it is set on the snapshot itself (source `local`).
  - Creating a snapshot manually rejects names that start with `hamstor-auto-`; the suggested name is `manual-YYYYMMDD-HHMMSS`.
- **Status (version 0.1, step 10a):** datasets are implemented (`docs/ZFS.md`, "Datasets"): a tree with live updates, a detail view with a fixed set of properties and their source, and creating, changing and destroying file systems with command preview. Destroying never uses `-r`, `-R` or `-f` and is refused for datasets with children or snapshots and for those that hold parts of the running system. Volumes are only shown.
- **Status (version 0.1, step 10b):** snapshots are implemented (`docs/ZFS.md`, "Snapshots"): a page for all and a section per dataset, creating one snapshot of one file system, destroying it and rolling back to the newest one, both with typed confirmation and command preview. No options are ever passed (`-r`, `-R`, `-f`, `-d`). Destroying is refused with holds or clones, rolling back for a file system that holds a part of the running system. Cloning moved to the future extensions.
- **Status (version 0.1, step 10c):** automatic snapshots are implemented (`docs/ZFS.md`, "Automatic snapshots"): one policy per file system without recursion, the classes hourly, daily, weekly and monthly with a number to keep each, a scheduler in the service, and retention that deletes only snapshots of the dataset's own policy. Decided:
  - Classes that are due together share one snapshot. Missed times are made up for with one snapshot.
  - Snapshots are created on `ONLINE` and `DEGRADED` pools, not in any other state, not on read-only pools and not with less than 5 % free space. A missed snapshot is tried again at every full hour and reported once.
  - Deleting or switching off a policy never deletes snapshots. A policy whose dataset is gone stays and is reported once.
- **Status (version 0.1, step 10d):** automatic snapshots that another policy made than the current one of their dataset can be taken over by the current policy or deleted together (`docs/ZFS.md`, "Taking over and deleting unmanaged snapshots"). Only on request, after a preview and a confirmation, one command per snapshot.

### Drives and S.M.A.R.T.

- Drive list with model, serial number, size, type (HDD, SSD, NVMe), temperature and assignment to a pool
- **Serial numbers:** They may appear in the UI after login, so that the right drive can be identified: on the Drives pages (with the API behind them), and where a drive is picked or a command is previewed for a pool (the replace dialog; by-id paths in commands). The full serial number must never appear in logs, audit entries, notifications or the bug report (see Future extensions), and neither may by-id names and WWNs, which can contain it.
  - [x] Decided: there, a drive is named by its kernel name and position, and at most by the last 4 characters of the serial number (`...A1B2`); nothing of it if it has fewer than 8 letters and digits. One helper does this for all of them (`internal/driveid`). Implemented for notifications (`docs/NOTIFICATIONS.md`) and for messages in the logs.
- S.M.A.R.T. attributes and overall assessment per drive
- **Status (version 0.1, step 6):** drive list, S.M.A.R.T. health and pool assignment are implemented (`docs/DRIVES.md`). Decided: the health state already uses the temperature limits per drive type from "Events and behavior" (HDD 45/55 °C, SATA SSD 60/70 °C, NVMe 70/80 °C or the drive's own limits); the 10-minute rule applies to the notifications (step 8a), not to the state shown in the UI. S.M.A.R.T. data is cached per drive for `drives.smart_cache_seconds` (default 60 s, 30–3600), which also sets the poll interval of the live view; the 10-minute check interval below is a setting of the notifications (step 8a). Self-tests and scheduled self-tests follow in a later step. **Step 9** added wiping a drive that is not in use (partition tables, signatures, ZFS labels; typed confirmation, command preview, the result is checked), so that it can be used for a new pool. It is not a secure erase.
- **Tested behind an HBA** on 2026-12-29 (LSI SAS2008, IT firmware P20.00.04.00 without RAID capability; two SATA hard disks, which `lsblk` lists with the transport `sas`): S.M.A.R.T. attributes, temperature and power-on hours are shown, and the self-test log on the drive page matches `smartctl`. For a self-test started by hand, see P7 under [Agreed, in order of priority](#agreed-in-order-of-priority).
- Self-tests (start, progress, results, schedule): planned as P7 under [Agreed, in order of priority](#agreed-in-order-of-priority)
- Pool operations use stable device names (`/dev/disk/by-id`)

### Users and groups

- Create, change and delete system users and groups
- Set a password, manage shell, home directory and group memberships
- System accounts are protected; the currently logged-in account cannot be deleted
- **Scope for version 0.1 (decided):** hamstor changes only users and groups that it created itself or that were taken over on request; others with a number from 1000 are listed read-only. These users have no password, no shell and no home directory, and cannot sign in to the web interface, also not as members of the admin group. Who is in the admin group is not editable in the UI. Numbers that were used before or still own files in ZFS are never given out again automatically. Deleting a user never deletes files. Details in [`USERS.md`](USERS.md).
- **Status:** create, display name, delete, groups and their members, taking over, login block and file count are implemented. Passwords exist only for network shares (see below), with locking and unlocking. Changing the shell or the home directory is not planned for these users.

### Network shares (SMB)

Description: [`SHARES.md`](SHARES.md).

- Create, change and delete SMB shares of ZFS datasets, with Samba from Debian
- **Decided:** hamstor writes only its own file `/etc/samba/hamstor.conf` and adds at most one `include` line to `smb.conf`, after a backup. `testparm` checks the complete result before it is activated.
- **Decided:** Samba in a domain or with another password backend than `tdbsam` is not supported; the setup refuses and changes nothing.
- **Decided:** Samba's password database is only read or changed while Samba is set up by hamstor; otherwise SMB passwords and locking are refused, and deleting a user leaves its entry.
- **Decided:** SMB passwords are separate from system passwords, at least 12 characters, only for users of hamstor, and go to the program over standard input only.
- **Decided:** users and groups get "read" or "read/write" per share. No guest access, no printers, no home shares, no NetBIOS; at least SMB 3 with signing, and encryption if the client can.
- **Decided:** hamstor does not change owners or rights of files, does not install or enable Samba (the package only suggests it, as Debian starts it at once) and does not change the firewall.
- **Status:** setup, shares, access rights, SMB passwords with locking and unlocking, and the protection of shared datasets are implemented.
- **Tested on the physical test machine** (Debian 13, Samba 4.22): SMB shares verified with smbclient: SMB3_11 with AES-128-GCM encryption, signing, guest and SMB1/SMB2 refused, lock/unlock, no password in the journal.
- **Tested with real Windows clients** on 2026-12-29 (package 0.1.0, Debian 13, Samba 4.22): Windows 10 22H2 and Windows 11 24H2; results in [`SHARES.md`](SHARES.md#tested-clients). macOS not tested yet (see open items).
- **Dialogs seen in a browser on real hardware** on 2026-12-29: the Samba setup dialog shows the `nmbd` hint. The warning about the rights of the directory appears in the share list ("Rights of the directory"), not in the dialog.

### System

- Change hostname, set time zone, switch time synchronization (NTP) on and off, show current system time
- System updates (apt): show and install available updates
- Reboot and shutdown from the UI, only after explicit confirmation
- Live system values: CPU load, CPU temperature and RAM usage, updated without reloading
- For RAM usage, the ZFS cache (ARC) is shown separately because it would otherwise make memory appear full.
- If no CPU temperature can be read (depending on hardware), the UI shows "not available" instead of an error.
- After an update with a new kernel, the tool checks before the reboot whether the ZFS module was built for that kernel and warns otherwise.
- **Config backup:** The configuration can be backed up manually from the UI (download as an archive of `config/`) and restored from such an archive after explicit confirmation. Before a restore, the tool automatically backs up the current state. The key file is not included in the archive by default (handled separately, see section Passwords and secrets) and can only be added with a clear warning. Without it, encrypted secrets (e.g. the SMTP password) must be re-entered after a restore.

## Email notifications

Notifications are sent via an SMTP server that each user configures in the UI for their own mail server.

- Configuration in the UI: server, port, sender address, one or more recipients
- Encryption: STARTTLS, TLS (SMTPS, implicit) or unencrypted (only with a clear warning)
- Authentication: user/password (PLAIN, LOGIN) or no authentication. OAuth2 is not planned initially (see Future extensions).
- Certificate verification is always on, with TLS 1.2 as the minimum; there is no option to skip it (decided in step 8a). A private CA is added to the system's CA list instead.
- A test mail can be sent from the UI; error messages from the mail server are shown
- The SMTP password is stored encrypted (see section Security and operation)
- Triggering events and behavior: see next subsection
- **Status (version 0.1, step 8a):** implemented with active alerts, a persistent event log (last 200 entries) and mails for pool state and errors, drive health and temperature, and S.M.A.R.T. data that can no longer be read (`docs/NOTIFICATIONS.md`). Decided: a problem must last 30 seconds, a temperature 10 minutes (see below); mails within 60 seconds are combined, at most 20 per hour; the reminder interval is configurable. Still open: capacity, scrub and resilver events, configurable thresholds.

### Events and behavior

The tool checks the state of pools and drives regularly and sends a mail for the following events.

- **Pool state:** A pool becomes DEGRADED, FAULTED or UNAVAIL, or a drive fails.
- **Drive and S.M.A.R.T.:** The overall assessment turns to failed, critical attributes exceed their thresholds, or the temperature is above the limit.
- **Scrub and resilver:** A scrub finds errors, a resilver starts or ends.
- **Capacity:** A pool or dataset exceeds a threshold.
- **Repetition:** One mail when the problem occurs, one when it clears (problem resolved) and a daily reminder as long as the problem persists.
- **Configurability:** Each event type can be switched on and off individually. Thresholds (capacity, temperature) are freely adjustable.
- **Event list:** The UI shows a simple list of triggered events and notifications including delivery status, even if mail delivery fails.
- Default capacity thresholds are 80 % (warning) and 90 % (critical). Temperature thresholds apply per drive type: HDD 45 °C (warning) and 55 °C (critical), SATA SSD 60 °C and 70 °C, NVMe 70 °C and 80 °C. For NVMe, the tool adopts the limits reported by the drive (WCTEMP/CCTEMP) as defaults when available. A temperature alert is only triggered when the limit has been exceeded for 10 minutes. All values are adjustable.
- The check interval is configurable in the config. Default: pool status and capacity every 60 seconds, S.M.A.R.T. every 10 minutes, without waking drives in standby.

## UI requirements

The UI is clear, shows the state live and carries out changes safely.

- **Navigation:** Sidebar on the left with the dashboard and one entry per module (pools, datasets, drives, users, system). New modules add to the sidebar without the layout having to change.
- **Dashboard:** Clear overall status with pool cards (status light, capacity bar), drive overview (temperature, S.M.A.R.T. light), history charts for CPU load, RAM and temperatures, and the latest events and warnings.
- **Status (version 0.1, step 8b):** the dashboard is implemented read-only with the overall status, active alerts, pools, drives and system values (`docs/DASHBOARD.md`). Decided: problems in the overall status come from the active alerts and the pool states; it is "fine" only if ZFS, `smartctl` and the alerts are available too and S.M.A.R.T. data is not missing from every drive (step 9; a drive that is asleep or not read yet does not count as missing), otherwise "incomplete" (display only, no alert and no mail). The latest events stay on the Events page, linked from the dashboard. Still open: the history charts for CPU load, RAM and temperatures.
- **History data:** Kept in memory without a database. After the service restarts, the history starts over.
- All ZFS settings clearly presented and administrable, e.g. create and delete pools, pool overview, pool status
- Live status without manual reloading
- UI in German and English, switchable
- **Color scheme:** Light and dark. By default the UI follows the browser or operating system setting; the user can switch manually.
- **Devices:** Desktop first; current versions of Chrome, Firefox, Safari and Edge are supported. On tablet and smartphone, status and dashboard remain easy to read; complex actions such as creating a pool are intended for the PC.
- **Lists and tables:** Columns are sortable; there is also a search field and simple filters.
- **Feedback:** Short messages at the edge for success and errors. For errors, the exact message of the system command can be expanded. Running actions show progress.
- **Wizards:** Complex actions such as creating a pool run as a step-by-step wizard: choose drives, choose layout, set options, review and confirm a summary with the command to be executed.
- **Help:** Short tooltips for technical terms such as RAIDZ, ashift or recordsize directly at the input field, plus a help page per module. Both in German and English.
- Destructive actions (delete pool, rollback, delete user) only after explicit confirmation
- Before execution, the concrete system command is shown so that it remains clear what happens
- The history charts show the last 24 hours.
- **Colors:** Main color brand green `#1F7A4D`, accent teal `#14A39A` (links, selection), mint `#E3F4EA` and deep green `#0F3D2E` for surfaces. Light background `#F6F8F7` with text `#1B2420`, dark `#101714` with text `#E6EDE9`. Status colors are separate from the brand color: good `#2FA84F`, warning `#E0A100`, critical `#D64545`, unknown `#8A9490`. Every status additionally carries an icon or text so that it does not depend on color alone.
- **Logo:** Two tiers: a main logo and mascot for the login screen, start page, documentation and repository, and a flat two-tone small icon on deep green (no gradients and shadows) for favicon, browser tab and sidebar, legible at 16 px. Both as vector files (SVG). The drafts made for the earlier name have to be redone for hamstor.

## Security and operation

Because the service runs as root, securing the web UI is central. The following points are fixed.

- Login only via PAM with a system account. Only members of a dedicated group (default name hamstor-admin), which is created during package installation, have access. The group name can be changed in the config.
- HTTPS only, sessions with timeout (default: 30 minutes of inactivity, configurable)
- Brute-force protection (default: block the source for 15 minutes after 5 failed attempts, configurable)
- All write actions are logged (journald)
- Input is validated, system commands run without a shell

### Passwords and secrets

The tool stores no password in plaintext: each one exists either as a hash or encrypted.

- **Login to the UI:** Passwords are managed solely by the system via PAM (Debian: hashed in `/etc/shadow`, default yescrypt). The tool stores no passwords or hashes of its own for this.
- **User management:** Passwords for new or changed system users are only handed to the system and neither stored nor logged.
- **Secrets the tool has to use itself** (SMTP password): encrypted with AES-256-GCM. A hash is not an option here because the tool must send the value in plaintext to the mail server.
- **Key:** Generated randomly at first start and stored in a dedicated key file in the `config` directory (permissions 0600, root only), never in the configuration files themselves. For backups it is to be handled separately.
- **Display:** Stored secrets never appear again in the UI (only "set"), in any log or in the frontend.
- **Limit:** This protects against accidental disclosure of the configuration (backup, copy), not against an attacker with root access to the server.

## Logging

The tool writes its logs to journald, the Debian standard, and manages no log files of its own.

- **Target:** journald, retrievable e.g. with `journalctl -u hamstor`. Rotation, size limits and retention are handled by systemd with its default settings. The package installation ensures that journald stores persistently so that logs survive a reboot.
- **Audit log:** Every write action is logged, e.g. pool created or deleted, dataset changed, snapshot rollback, user created or deleted, setting changed.
- **Audit fields:** Time, logged-in user, source IP, action, target (e.g. pool name) and result (success or error with message). For changes additionally the value before and after, e.g. quota from 10G to 20G. For automatic actions (e.g. auto-snapshots), the user is "system".
- **Application and error log:** Start and stop of the service, configuration errors, internal errors and warnings of the tool.
- **No secrets:** Passwords, keys and tokens appear in no log, not even as old or new value, in error messages or command arguments.
- **Log level:** Default is info; debug can be enabled in the config.
- **Display in the UI:** Simple audit view with a list of audit entries and filters by period, user and result. The application log is read via `journalctl`.
- The audit log and the application log can be told apart by a dedicated field so that the audit log can be filtered specifically.

### Network shares (NFS)

Description: [`NFS.md`](NFS.md).

- Create, change and delete NFS exports of ZFS datasets, with nfs-kernel-server from Debian, on a tab of the page Shares.
- **Decided:** NFSv4 only (4.0 to 4.2), over TCP: only port 2049 is needed. No NFSv2/NFSv3, no UDP; clients need neither rpcbind nor mountd.
- **Decided:** hamstor writes only `/etc/nfs.conf.d/hamstor.conf` and `/etc/exports.d/hamstor.exports`; `/etc/exports` and other files are only read and shown as "Other exports of NFS". The ZFS property `sharenfs` is not used. `exportfs -r` applies the exports; on failure the old file comes back.
- **Decided:** access per export for IPv4/IPv6 addresses or networks (CIDR), "read" or "read/write"; no host names, wildcards or `/0`; a warning for networks that are not private. Fixed options: `sync`, `secure`, `root_squash`, `no_subtree_check`, `sec=sys`, `crossmnt` (datasets below appear as folders). No Kerberos, no `all_squash`/`anonuid`.
- **Decided:** the setup refuses and changes nothing if the configuration of the admin wants something else (e.g. `vers3=y`, another port), uses Kerberos or `fsid=0`, or NFSv3 clients have mounted. A dataset that is exported in another file is refused.
- **Decided:** the setup masks rpcbind and rpc.statd, which Debian starts with the server, as a step shown in the preview, so that only TCP 2049 is open. It leaves them alone and says why if another unit needs them or this machine has NFS mounts that may use NFSv3 (now or in fstab); the page then shows the command. If masking fails, the setup is kept with a warning. Deleting exports never unmasks them.
- **Decided:** hamstor does not change owners or rights of files, does not install or enable the server (the package only suggests it, as Debian starts it at once with NFSv3 and rpcbind) and does not change the firewall.
- **Status:** setup, exports, access by address, the protection of exported datasets and the list of other exports are implemented.
- **Tested on the Claude development VM** (Debian 13, nfs-utils 2.8.3, OpenZFS 2.3.9): NFSv4.2 and 4.0 mounts over loopback, datasets below visible, root squashed, NFSv3 and UDP refused, only TCP 2049 after the setup and after a reboot, the helpers kept with an NFSv3 mount in fstab, rollback after an exportfs error. Not tested: real client machines (Linux, macOS, FreeBSD) over a network, and the physical test machine (see open items).
- **Dialog seen in a browser on real hardware** on 2026-12-29: write access for a client outside of private networks shows a warning box and a checkbox that enables the button; a private network shows no box. This was not a test with real NFS clients, which stays open.

## Open items

hamstor is published openly under AGPL-3.0-only. The tasks are ordered by whether they are due only before a public release or earlier.

### Before a public release

- [x] **Name check (2026-12-16, decided 2026-12-22):** the name "hamstor" was checked and is kept. DPMA/EUIPO register search for 'hamstor' found no identical mark; a similar EU word mark exists in the software class (Nice class 9). The residual risk is known and accepted. Hobby project, non-commercial. This is not legal advice; re-check before any wider or commercial distribution.
  - [x] GitHub: the organization `hamstor-nas` exists (the Go module path is `github.com/hamstor-nas/hamstor`).
  - [x] Debian: on 2026-12-22 the Debian 13 archive (trixie, trixie-updates, trixie-security) had no package named "hamstor". `apt-cache search hamstor` on Debian 13 found nothing (2026-12-16).
  - [x] Domain: the domains hamstor.dev and hamstor.org are registered by the maintainer (2026-12-22). No website is planned for 0.1.0; the GitHub pages are the project's home.
- [ ] **Third-party contributions:** Contributions are handled via the DCO (Developer Certificate of Origin): every commit carries a "Signed-off-by" line (`git commit -s`), and copyright stays with the contributors. Before the first external contribution: create a `CONTRIBUTING.md` and set up the check via bot (e.g. GitHub app "DCO"). Minimum content: reporting bugs (version, Debian release, steps, logs without secrets), reporting security issues non-publicly (contact, optionally SECURITY.md), development environment (Go, Node, build, tests, testing in a VM), pull request workflow (small, focused changes with tests and updated docs) and the DCO rule (Signed-off-by, note on `git commit --amend -s`, contributions are under AGPL-3.0). Add later: code of conduct, code style, commit format, translations. `CONTRIBUTING.md` must carry the same notice on AI assistance as the README (section "Development with AI assistance").
  - [x] `CONTRIBUTING.md` at the root of the repository, with the minimum content above and the notice on AI assistance; linked from the README.
  - [ ] DCO check by a bot (e.g. GitHub app "DCO"): a setting on GitHub that the maintainer makes by hand.
- [ ] **Publish on GitHub:** The project is published on GitHub as a single initial commit, without the old history. Provide the release files (`.deb` package, checksum, minisign signatures) there and test the update path completely once. Beforehand, check that no internal data is in the repository (host names, IP addresses, credentials).
  - [x] Go module path set to `github.com/hamstor-nas/hamstor`: `go.mod`, imports and the `-ldflags` path in the `Makefile`.
  - [x] Made public on 2026-12-25 (single initial commit, without the old history).
  - [x] Release 0.1.0 (tag `v0.1.0`) with the four files `hamstor_0.1.0_amd64.deb`, `hamstor_0.1.0_amd64.deb.buildinfo`, `SHA256SUMS` and `SHA256SUMS.minisig` (`docs/RELEASING.md`).
  - [x] Private vulnerability reporting is enabled on GitHub (Security tab), as `SECURITY.md` describes.
  - [x] Test the update path completely once (install the older package, update with the newer one, check that the configuration is kept and the service runs). Done with a development build.
    - Result on 2026-12-29 (physical server, Debian 13): the released package 0.1.0 was upgraded to the development build 0.1.0+22.g276d8e3 with `apt install ./package.deb`. No question about configuration files, the service ran afterwards, `dpkg -V` showed nothing, `config.json` and `tls-cert.pem` in `/etc/hamstor/` had the same SHA-256 before and after, and the System card showed the new version.
    - [ ] Repeat with the signed release package before the release.
- [x] **Set the package maintainer and homepage:** `MAINTAINER` is `hamstor project <hamstor@posteo.org>`, `HOMEPAGE` is `https://github.com/hamstor-nas/hamstor` (variables in the `Makefile`, the only place; they go into `Maintainer:`, `Homepage:`, the Debian changelog and `Upstream-Contact:` and `Source:` of `debian/copyright`). The copyright holder stays "hamstor contributors".
- [x] **Generate the signing key:** create the minisign key and replace the placeholder `packaging/release/hamstor-minisign.pub` and the TODO in `docs/INSTALL.md` (`docs/RELEASING.md`, "One-time setup"). Done: key ID `E83DE8E472B20DA9`, published in the README and `docs/INSTALL.md`.
- [x] **Build release packages in a clean container:** `packaging/release/build-in-container.sh` builds from a clean clone of the commit in a Debian 13 container with podman, tests and builds without network and with `SOURCE_DATE_EPOCH` from the commit; two builds of the same commit gave the same package byte for byte. Signing (`sign.sh`) and checking (`verify.sh`) are in the same folder; see `docs/RELEASING.md`.

### Further open tasks

- [ ] **Logo:** design the logo and the small icon.
- [x] **Dashboard drive overview:** solved in step 8b (`docs/DASHBOARD.md`).
- [ ] **Dashboard history charts:** CPU load, RAM and temperatures over the last 24 hours, kept in memory, from the UI requirements.
- [ ] **smartd:** smartmontools installs and enables `smartd` with Debian's default configuration; hamstor leaves it untouched so far. Decided for version 0.1: hamstor runs its own checks (step 8a) and does not touch `smartd`, because a web UI that disables a system service would be a surprise; `docs/NOTIFICATIONS.md` explains how to avoid double messages by hand. Still to decide for later versions: whether hamstor offers to configure `smartd` or to switch it off.
- [x] **Notifications for USB drives:** S.M.A.R.T. data from USB bridges can be unreliable (a real USB stick reported 0 power-on hours and 8 °C while classified critical). Solved in step 8a: mails about USB drives are off by default ("Include USB drives").
- [x] **Revisit `ProtectHome=read-only`:** removed with pool import and export (step 7b), together with the other options that create a private mount namespace (see INSTALL.md, "systemd service"); user management can create home directories.
- [ ] **Positive test of the root pool guard needs a Debian system with ZFS root.** The guard for export (step 7b, later destroy) was tested on the Claude development VM (ext4 root) with a test dataset mounted at `/boot` and with a failing `findmnt`; a system that really boots from ZFS (root, separate boot pool, `/var` dataset) has not been tested.
- [ ] **Import: mountpoints of foreign pools.** A pool from another system can carry mountpoints that collide with local paths (e.g. `/var`, `/home`); importing it mounts over them. Not handled in step 7b; possible approaches: import with `-N` or an altroot and show the mountpoints first (`docs/ZFS.md`, "Known risk").
- [ ] **Debian's monthly scrub:** `zfsutils-linux` ships `/etc/cron.d/zfsutils-linux`, which scrubs all pools on the second Sunday of each month. Decide with the scheduled-scrub step how hamstor deals with it (e.g. disable it when hamstor schedules scrubs, or show it), so that no second scrub is started.
- [ ] **Pools page without ZFS:** When ZFS is not available, hide the search field and the health filter on the Pools page, so that only the "ZFS not available" notice shows.
- [ ] **Snapshots: bookmarks.** zfs refuses a rollback if the dataset has a bookmark newer than the snapshot. hamstor does not list bookmarks, so the refusal only shows after confirming (nothing is changed). Accepted for step 10b; later: list bookmarks and explain the refusal beforehand.
- [ ] **Snapshots: polling load.** While a browser is connected, all snapshots are read every 10 seconds (by default); about 2900 took one second on the Claude development VM. Accepted for step 10b; later: reduce the load when there are thousands of snapshots.
- [ ] **Messages keep their language after switching it.** Result and error messages on the pool, dataset and drive pages stay in the language they were created in when the UI language is switched while they are showing. Fixed for snapshots in step 10e; later: use the same pattern there, i.e. keep what the message says and work out its text where it is shown.
- [ ] **Resilver reports errors after a disk was offline (observe; reopen if it appears on other hardware).** Sequence: `zpool offline`, write 5 GiB while the pool is degraded, `zpool online`. Samples: `internal/zfs/testdata/README.md`.
  - Old PC (memory without ECC, kernel 6.12.121, ZFS 2.3.9, Debian 13, two WD10JFCX 2.5" HDDs): "resilvered ... with 3 errors", 18 checksum errors on both disks, `errlist` `["<metadata>:<0x0>"]`, pool ONLINE. Reproduced twice, also on a newly created pool. A scrub afterwards always reported 0 errors and "No known data errors"; only the counters stay until `zpool clear`.
  - [x] Physical test machine (memory without ECC, same ZFS 2.3.9) with its two Kingston SATA SSDs, kernel 6.12.118: clean, 0 errors, CKSUM 0, resilver 14 s.
  - [x] Physical test machine with the same two WD10JFCX HDDs: three runs clean (kernel 6.12.118 twice, with the roles of source and target swapped, and kernel 6.12.121 once). Resilver of 5.01G in about 51–53 s, 0 errors, CKSUM 0, no SATA errors in `dmesg`.
  - **Conclusion:** not reproducible with the same ZFS version, kernel and disks on another machine. That both disks show the same checksum count points to the platform of the old PC (memory without ECC, controller, power supply or cables), not to ZFS, the kernel or the disks. No code change needed.
  - Similar reports with `<metadata>:<0x0>` exist upstream for 2.3.x (e.g. OpenZFS issue #19840, PR #19845); no connection to this case is confirmed.
  - [x] Memtest86+ ran 13 passes with 0 errors at XMP on the old test PC; the resilver anomaly occurred only on that machine, cause unexplained, machine retired.
  - [ ] UI rule (stays): show the message of ZFS unchanged, add a hint to run a scrub before replacing a device, and never run `zpool clear` automatically.
- [x] **Show paused and canceled scrubs correctly.** A scrub is paused only while its state is `SCANNING` and `scrub_pause` is not 0. After a paused scrub was canceled, `scrub_pause` keeps the old time, also in the output of a pool that is degraded later; such a scrub is canceled, neither paused nor active. The UI showed both correctly already; the API value `scan.paused` is fixed, too.
- [ ] **Misleading progress of a short resilver.** After a disk was offline only briefly, ZFS reports the whole allocated pool as the total, but only the difference has to be copied. The bar stops at about 9 % (in the sample) and then jumps to finished, and the remaining time is too long. Needs a better calculation or display.
- [ ] **NFS exports with real client machines.** Only the client of the same machine has been tested (loopback). Test mounting, rights and UID matching from another Linux machine and from macOS (NFSv4.0) over a network, and on the physical test machine.
- [ ] **SMB shares with real Windows and macOS clients.** Tested so far: `smbclient`, the Linux kernel client (encryption, signing, refused guest and old protocols) and Windows. Open: macOS. NFS with real clients is an item of its own (above) and stays open, too.
  - [x] Windows 10 and Windows 11: tested by the maintainer on 2026-12-29 with Windows 10 Pro 22H2 and Windows 11 Pro N 24H2 against package 0.1.0 on Debian 13 with Samba 4.22, all OK. Results in [`SHARES.md`](SHARES.md#tested-clients), short in `CHANGELOG.md` under 0.2.0. Locking a user ("Lock SMB") is not among the recorded results.
  - [ ] A current macOS: access, passwords and locking.
- [x] **nmbd keeps running after "Set up…" (polish, not blocking).** hamstor disables NetBIOS (`disable netbios = yes`), but Debian's `nmbd` service stays enabled and running. **Decided:** hamstor does not stop or disable it by itself, because it did not set the service up. With `disable netbios = yes`, `nmbd` listens on nothing (verified on the physical test machine: no sockets on UDP 137/138), so there is no security effect. To do: the setup page and `docs/SHARES.md` show `systemctl disable --now nmbd` as an optional hint.
  - [x] `docs/SHARES.md` (section "Network") and `docs/INSTALL.md` give the optional hint.
  - [x] The dialog "Set up…" on the Shares page shows it, too.
- [ ] **Values that are not read yet:** TRIM support, SCT ERC (timeouts for reading and writing), ATA security state, APM level, lowest and highest lifetime temperature (a minimum of 0 is not a measured value) from smartctl; `msgid`, `moreinfo` and `errlist` from `zpool status` (`errlist` only comes with `-v` and can contain `<metadata>:<0x0>`, which is not a file).
- [ ] **Self-test log: symbol for interrupted tests (polish).** Show "Interrupted (host reset)" with a neutral info symbol (for example a small light bulb) instead of no symbol.
- [ ] **Link in the warning about directory rights (polish).** The text mentions `SHARES.md` as plain text: make it a link to the documentation on GitHub.
- [ ] **Number of missing drives in the pool alert (polish).** **Decided:** the alert for a `DEGRADED` pool says how many drives of which group are missing (for example "1 of 2 drives in mirror-0 missing"), without any identifier or serial number.
- [ ] **Placeholder for a missing drive (polish, idea).** The drive list shows a placeholder row for a missing member of a pool (for example "missing, member of pool X, group mirror-0"), taken from the pool's own data, without any identifier or serial number, so that the gap is visible in the drive list, too. To be done together with the number of missing drives in the pool alert (above), so that both places name the problem.

## Future extensions

These points are deliberately not part of the first version and will be planned later. New requirements also land here. Important points noticed during testing are taken into the requirements of the first version at short notice.

### Agreed, in order of priority

The decisions below are made; what is implemented is ticked. P1 comes first.

- **P1: ECC display on the dashboard** (system, memory): Read the counters of corrected and uncorrected errors from EDAC under `/sys/devices/system/edac/`; optionally use `dmidecode` for what the board reports. The wording must be careful: "ECC not detected", never "not supported", because a VM or a missing driver shows nothing either. Uncorrectable errors raise a notification.
  - [x] Counters per memory controller and module from `/sys/devices/system/edac/mc` (read-only), shown in the System card of the dashboard; "ECC not detected" without a controller; `docs/DASHBOARD.md`.
  - [x] Notification "Uncorrectable memory errors" (critical, mail group "Memory"); no stored baseline, because the counters start at 0 with every boot; `docs/NOTIFICATIONS.md`.
  - [x] Tested on real hardware on 2026-12-29 (Xeon E3-1230 V2 with ECC memory, Debian 13): the kernel driver `ie31200_edac` loaded by itself; `mc0` has `csrow0` to `csrow3` and `rank0` to `rank7`, no `dimm` directories. Both counters were 0, and the System card showed "mc0: corrected: 0, uncorrectable: 0" with the green status. No errors were injected: the alert for uncorrectable errors is covered by simulated tests only.
  - [ ] Optional: what the board reports through `dmidecode`. Not done: it needs a new program call and the package `dmidecode`.
  - [ ] Open, not implemented: a warning (not critical) for corrected errors, when a controller gains 10 or more corrected errors within 24 hours, or when one module keeps gaining them over several days. The threshold is a config value. The rate is measured in memory between checks, because the counters reset at every boot. Still to decide: the test on real ECC hardware (above) showed no errors, so it gives no numbers for the threshold.
- **P1: Drive state "empty":** Show the current state of a drive, not a history. Empty means: no file system signatures and no partition table. It does not mean that the old data was overwritten. If a drive is already empty, the wipe dialog says that it looks empty already and that wiping is usually not needed; the full confirmation stays on purpose (decided 2026-12-25), because "empty" is derived from signatures and cannot prove that no data is on the drive. There is no history per drive: it would need the serial number as its key, and serial numbers must stay out of logs (see "Serial numbers" under Drives and S.M.A.R.T.).
  - [x] The state "Empty" in the drive list and on the drive page (`wipe.empty`): no partition table, partition, signature or holder, and in no pool, as lsblk shows it now; `docs/DRIVES.md`.
  - [x] The wipe dialog of an empty drive shows a hint that it looks empty already and that wiping is usually not needed. The confirmation (typed kernel name, USB checkbox, `confirm_name`) is the same as for every other drive; no API change.
  - [x] Seen on real hardware on 2026-12-29: two hard disks behind an HBA were shown as "Empty"; the wipe dialog showed the hint, and the confirmation by typing the name stayed.
- **P2: Overwrite drive** (this name, not "SecureWipe"): Overwrite a whole HDD completely, with progress, remaining time (ETA) and cancel. The job keeps running when the UI is closed. It is blocked for pool members, mounted drives and the system disk, and confirmed by typing the device name. For SSDs and NVMe drives, hamstor offers no overwriting as "secure"; the UI only shows a text on how a secure erase is usually done outside hamstor: with the vendor's tool, the secure erase of the firmware/BIOS, or `nvme format` or ATA Secure Erase from a live system. Whether hamstor should ever run a secure erase itself is a later evaluation, not planned.
- **P3: Bug report:** Build a report and show its complete content before anything leaves the machine. Then offer it as a download and as a `mailto:` link to the public maintainer address; nothing is sent from the NAS. Anonymization works with a positive list: only fields known to be harmless are included, and no full serial numbers, by-id names, WWNs, IP addresses, host names, user names or share names. Drives are named as in notifications, with the same helper (`internal/driveid`; see "Serial numbers" under Drives and S.M.A.R.T.). The user takes and attaches screenshots by hand. Optional later: sending over the SMTP server that is already configured.
  - [x] Separate small item: a private channel for reporting security vulnerabilities (`SECURITY.md`; see also "Third-party contributions" under Open items). Done: `SECURITY.md` asks for private reports through GitHub's private vulnerability reporting (enabled) or by e-mail.
- **P4: Dashboard charts:** CPU, RAM, network, disk I/O and the size of the ZFS ARC. The history is kept in a ring buffer in memory (some hours); there is no persistent long-term storage, which is the job of external tools such as Netdata or Grafana.
- **P5: Process list:** read-only, with name, CPU and RAM only; no command lines, and processes cannot be ended.
- **P6: Log logins:** one line each in the application log (`journalctl -u hamstor`) for a successful login, a failed login, a logout and the end of a session (expired, or ended by the group re-check).
  - A failed login is the same line for an unknown user and a wrong password, so that the log gives no hint whether an account exists, and it shows the source address (`auth.PeerIP`, never `X-Forwarded-For`).
  - Never a password, session token or serial number.
  - To decide when it is built: whether the user name belongs into the success line only. A failed attempt can carry a mistyped password in the user field, or names of accounts that do not exist.
  - Described in `docs/AUTH.md`, which today says that individual attempts are not logged. The WARN at the start of a lockout stays as it is.
- **P7: S.M.A.R.T. self-tests:**
  - [x] Exists already: the drive page shows the self-test log that smartctl reports (type, result, power-on hours; ATA and NVMe), display only. hamstor starts no tests.
  - [ ] Start a short and an extended self-test from the drive page: `smartctl -t short` or `-t long`, with the fixed program path and no shell. A test only reads the data on the drive, but the extended one takes hours and loads the drive; the dialog says so and asks for a plain confirmation.
  - [ ] Show the progress of a running test on the drive page, next to the self-test log (history with results).
  - [ ] A failed self-test raises an alert through the existing notifications (group "Drive and S.M.A.R.T."), with the same rules as the other alerts: the drive is named by kernel name and position, never with its full serial number or a by-id name (`internal/driveid`).
  - [ ] Optional later: a schedule per drive, separately for the short and the extended test (e.g. short weekly or monthly, extended every few months), kept in hamstor's own configuration like the snapshot policies.
    - Cron format; execution and input validation as for scheduled scrubs.
    - For each drive it can be set from which power states a test may wake it: always (default), not from sleep, or not from standby and sleep. A test skipped for that reason is noted in the audit log.
    - The UI hides options that the drive type does not support. Noted earlier: not available for NVMe; to be checked again when it is built.
  - Limits:
    - USB bridges often do not pass self-tests on; not tested.
    - SAS drives report the self-test log in another format (`smartctl -d scsi`); not tested.
    - Behind an HBA in IT mode, SATA drives show their S.M.A.R.T. attributes (tested on 2026-12-29 with an LSI SAS2008 HBA). Self-tests can be started through it, too: on the same day, a short one, started by hand with `smartctl` on a SATA drive (WD Red 2.5-inch, 1 TB) behind an LSI SAS2008 HBA with IT firmware, was accepted and ended with "Completed without error" in the self-test log of the drive.
  - Testing: a test starts only on a drive that the user chose in the dialog. Automated tests of the feature use fixtures, never a real drive.

### Further points, without an order

- **OAuth2 for SMTP sending** (e.g. Gmail, Microsoft 365): The user stores the client ID and client secret of their own app registration; the tool manages the tokens encrypted. The effort is significantly higher than with password login; provider and flow are defined at implementation time.
- **Own log files** in addition to journald: files in `/var/log/hamstor` with rotation via logrotate, e.g. as a separate audit log.
- **Full log viewer** in the UI: audit and application log with search, filter and live tailing.
- **Log executed system commands:** Every call of `zpool`, `zfs`, `smartctl`, `useradd` etc. with arguments and exit code, without passwords.
- **More for datasets:** rename, mount and unmount, create and change volumes (zvols), user and group quotas. Until then, use the `zfs` command. Encryption, send/receive and NFS have their own entries.
- **More for snapshots:** roll back to an older snapshot (it destroys the newer ones, so the dialog has to list them), recursive snapshots, hold and release, clone and promote, bookmarks, send/receive and replication (see also the replication entry). Until then, use the `zfs` command.
- **More for automatic snapshots:** configurable free-space threshold (now 5 %), configurable times, pausing single classes, policy templates for several datasets, recursive policies.
- **More compression values:** Support the other ZFS compression algorithms and levels when setting a value (zstd-1 to zstd-19, zstd-fast, gzip-1 to gzip-9, lzjb, zle).
- **Native ZFS encryption:** Create encrypted datasets, load and unload keys, key management (passphrase or key file, load at boot, key change, backup). Requires particular care because a lost key makes the data unreadable.
- **Replication over SSH (remote zfs send/receive):** Transfer snapshots to another system via SSH, on a schedule. A dedicated SSH key, stored in the secret store; the remote host key is pinned. The remote side uses ZFS delegation (`zfs allow`) for a normal user instead of root. Transfers are incremental and resumable (`zfs receive -s`), with a bandwidth limit and raw send (`zfs send -w`) for encrypted datasets, so the target never needs the key. With error handling. Shares the scheduler with the USB backup. Needs datasets and snapshots first.
- **Backup to USB disks:** Back up to an external USB disk. ZFS: the disk holds its own pool; snapshots are sent incrementally with `zfs send`/`zfs receive`, and the pool is exported before the disk is unplugged. ext4: `rsync -aHAX` with `--link-dest` against the previous backup, so unchanged files are hard links. No exFAT, NTFS or FAT (they lose owners, permissions and extended attributes) and no XFS or btrfs. Open: encryption (ZFS native or LUKS), schedule and retention, identifying the disk by UUID, safe eject, verification of the backup. Needs datasets and snapshots first.
- **More notification events:** e.g. service start and stop, logins.
- **Network settings:** IP (static or DHCP), DNS and gateway. A wrong change can lock out access to the UI, so a safeguard is needed (e.g. rollback timer: without confirmation the change is reverted). Implementation depends on the network system under Debian.
- **More for users and groups:** a home dataset per user, a configurable password policy (length and other rules for SMB passwords), one-time passwords that must be changed, and creating many users from a list. If SSH access for such users is ever wanted, it needs its own decision: they have no shell, and hamstor does not change the SSH configuration.
- **More for NFS exports:**
  - host names or DNS names as clients (needs care: the access follows the name, and a changed or spoofed address gives it to another machine); until then, give clients a fixed address or a DHCP reservation
  - clients whose address changes (DHCP): a hint how to reserve an address on the router
  - Kerberos (`sec=krb5`, `krb5i`, `krb5p`), with keytab and ID mapping by name
  - NFSv3 for old clients (needs rpcbind, mountd and statd with fixed ports)
  - `all_squash` with `anonuid`/`anongid`, e.g. for a share where every client writes as one user
  - options per export (e.g. `async`, `no_root_squash` for a backup client, `insecure` for macOS Finder without `resvport`)
  - ID mapping by user and group names (`idmapd` domain) instead of numbers
  - show which client uses which export
- **More for SMB shares:**
  - subfolders of a dataset as a share
  - set owner, group and mode of the share root in the UI (until then the page shows the commands)
  - Windows ACLs (NFSv4-style rights, editable from Windows)
  - recycle bin for files deleted over the network
  - Time Machine for macOS
  - SMB audit log: who opened, changed or deleted what over the network
  - require encryption as a switch, for all shares or single ones (now: encrypted if the client can; `required` only by hand in `smb.conf`)
  - configurable password policy for SMB passwords (now at least 12 characters; see users and groups)
  - discovery in the network view of Windows and macOS (WS-Discovery, mDNS)
- **Update with one click in the UI:** The tool downloads and installs a new version itself. As a root service with self-replacement this is risky and needs its own safeguards (checksum and signature, rollback on failed start).
- **APT repository:** Instead of downloading the package from the GitHub Release, users add a signed APT repository and get updates with `apt upgrade`. Not planned for now (decided with the release tooling).
- **Scheduled config backup:** Automatic backup of the configuration to another target on the network, via SMB share or WebDAV, on a schedule. The total number of backups kept is configurable; older ones are deleted automatically. Credentials for the target are stored encrypted.
- **Encrypted backups:** Optional encryption of the backup file before it is stored on SMB or WebDAV, using a standard method (e.g. AES-256-GCM with a key derived from a passphrase). The user can set their own password or have the tool generate one. Without this password the backup cannot be restored, so a clear note about safe storage is needed. The password is not stored in plaintext.
- **USB bridges and hardware RAID for S.M.A.R.T.:** Drives behind USB bridges that smartctl does not detect by itself and drives behind hardware RAID controllers need device-type options (e.g. `-d sat`, `-d megaraid,N`). Version 0.1 lists USB drives with the type smartctl detects and does not query drives behind RAID controllers; device types are never guessed.
- **SSD wear and counters:** More rules for the drive health, from the findings on real drives (`docs/DRIVES.md`, "Observations on real drives"): a warning when attribute 231 SSD_Life_Left is at 10 or below (it counts down from 100), and a warning when attribute 187 Reported_Uncorrect is above 0. Rules check the attribute name as well as the ID, because the same ID means different things depending on the vendor (e.g. 232). NVMe drives whose S.M.A.R.T. data has no temperature limits of their own (neither real NVMe sample has them) need a decision: keep the defaults per type or read the limits another way.
- **SMR hint:** Show "SMR possible" for HDDs that report TRIM support (a CMR drive normally does not), with a tooltip: resilver and rebuild on SMR drives can take very long. This is a rule of thumb only, not a reliable detection, and not based on a model database; an HDD without the hint can still be SMR, so a missing hint is no proof of CMR. The rule matched on one real drive (WD10SMZW: reports TRIM, DM-SMR according to the owner's research). Possible places: the drives list and the detail page, later also the candidate lists for replace and pool creation.
- **ZFS root systems (optional):** Operation on systems whose operating system resides on ZFS. The tool detects the root pool and displays it, but allows only limited management: dangerous actions such as deleting, exporting or rolling back the root dataset are blocked; safety-relevant maintenance such as replacing a failed drive, scrub and status display remain possible. Also to be checked are the bootloader (GRUB or zfsbootmenu), the ZFS module check after kernel updates and setup without the Debian installer. Until then, only an operating system on its own drive is supported.
- **Update notification with changelog:** hamstor checks for a newer release (opt-out; no data is sent apart from its own version). If one exists, the UI shows a notice, then the changelog entries between the installed and the new version (taken from `CHANGELOG.md` of the release), and only then offers "Install update". The changelog format must stay machine-readable (Keep a Changelog).
- **Version display:** Show the running version in the header right after the name "hamstor" (small, muted; for a release the tag, for other builds the git describe string), with a tooltip for commit and build date, and a "copy" action for bug reports. Visible only after login, never on the login page. Later also an "About" or "System" page with the version, commit, build date, Go version and the versions of OpenZFS and smartmontools in use. To be done together with the update notification, because that check already needs to compare the running version with the newest available one. When an update is available, the header shows a small hint that opens the changelog. Decide the exact placement when that item is designed.
- **Offline update:** For servers without internet access, an update package can be uploaded in the web UI. hamstor shows its version and changelog, then installs it after confirmation. The package is the signed `.deb` (see Updates of the tool). Requirements: minisign signature verification with the public key shipped in the package (also for the online update), admin group only, an audit log entry, and no code from the package runs before its signature is verified.
- **Re-import writable:** A guided action for a pool imported read-only: it exports the pool and imports it again without `readonly`, with typed confirmation and the same root pool protection as export.
- **Choose the import search path in the UI:** The user can pick a directory for the pool scan. It must be an absolute path to an existing directory, validated server-side, admin only. The config key `zfs.import_search_paths` stays the default.
- **Attach and detach devices:** Turn a single disk into a mirror, add a disk to a mirror or remove one.
- **More vdev types for a new pool:** log (SLOG), cache (L2ARC), hot spare, special and dRAID vdevs, and several vdev groups (e.g. striped mirrors). Step 7d creates pools with one vdev group only.
- **Allow mixed disk sizes in a mirror or RAID-Z** (OpenZFS needs `-f`), only with an explicit confirmation that names the capacity that is lost. Until then this is not possible in the UI (decided for 0.1).
- **Secure erase or discard for SSDs:** Only a later evaluation, not planned (see "Overwrite drive" above): remove all data of a drive, not only its signatures (ATA secure erase, `nvme format` or `blkdiscard`), with its own warnings. The wipe function of step 9 leaves most of the data on the drive.
- **Name the exported pool a disk belongs to:** Where a disk is refused because of an old ZFS label, show the name of the pool, so that nobody wipes a pool that is only exported. The wipe dialog already shows it when libblkid reports it.
- **Boot partitions when replacing a disk in a root pool:** copy the partition layout and use the matching partition as the new device instead of the whole disk.
- **Replace a failed disk of the system pool from the UI,** including partitioning and boot loader / EFI partition handling.
- **Guide for replacing a disk of a protected pool:** As an intermediate step, when replace is refused on a protected pool, show a step-by-step guide with the matching command line steps for that pool (partition copy, boot partition, `zpool replace`, boot loader), so that the user can do it in a terminal.
- **UPS support:** Configure one or more UPS devices in the web UI (for example via NUT, Network UPS Tools; locally attached or network UPS) and show their status (mains or battery, battery charge, runtime left, load). For each status change it can be defined what happens, for example a notification by email, and on battery operation a configurable delay or battery threshold after which hamstor shuts the system down cleanly (export pools or stop services first, no data loss). Requirements: every status change and every triggered action goes to the audit log, actions can be tested without really shutting down (dry run), and the shutdown path works without a logged-in user. Open question for later: how hamstor relates to an existing NUT installation on the host (use it or manage it).
