# CLAUDE.md

Notes for Claude Code in this repository. The authoritative description of the project is in `docs/REQUIREMENTS.md`. Read it before any larger task. If something contradicts it, the requirements document wins.

## The project in one sentence

hamstor is a web interface for ZFS-based NAS, running on Debian, used to set up and monitor ZFS, drives (S.M.A.R.T.), users and system settings. It consists of a single Go binary with an embedded Svelte frontend.

## Ground rules

- **KISS:** No additional components. No separate web server, no database, no PHP. Add new dependencies only if truly necessary, and only from Debian sources (system packages) or with an AGPL-compatible license (Go and Node libraries).
- **Platform:** Debian stable (currently 13 "Trixie"), x86-64 only. Built natively; the PAM integration uses cgo and libpam.
- **System access:** Via CLI tools (`zpool`, `zfs`, `smartctl --json`, `useradd`, etc.) with fixed arguments, never via a shell string. The system state is the single source of truth; the tool keeps no copy of it.
- **Configuration:** JSON, nested with descriptive keys, in `/etc/hamstor/` (what an admin may edit: `config.json`, TLS certificate and key) and `/var/lib/hamstor/` (what the service writes: secret key, UI settings, policies, accounts). Write atomically; include a version number and automatic migration with backup.
- **Secrets:** Never store in plaintext, never in logs, never in error messages or command arguments. Login exclusively via PAM.
- **Logging:** journald. Audit log for every write action (time, user, source IP, action, target, result, old and new value) and a separate application and error log.
- **Destructive actions** (delete pool, rollback, delete user) need explicit confirmation in the UI. The root pool is protected against deleting and exporting.
- **New requirements** go into `docs/REQUIREMENTS.md` under "Future extensions". Do not build anything that `docs/REQUIREMENTS.md` does not list as agreed and in scope (including the priority list "Agreed, in order of priority") without asking first.

## License and file header

The project is licensed under `AGPL-3.0-only`. Every new source file starts with the SPDX line, in the matching comment form:

- Go, JavaScript, TypeScript: `// SPDX-License-Identifier: AGPL-3.0-only`
- Svelte, HTML: `<!-- SPDX-License-Identifier: AGPL-3.0-only -->`
- CSS: `/* SPDX-License-Identifier: AGPL-3.0-only */`
- Shell: `# SPDX-License-Identifier: AGPL-3.0-only` (after the shebang line)

JSON files (for example `package.json`, the lock file and the locale files) cannot carry an SPDX comment and are exempt; they are covered by the project license.

## Language

- All documentation (`docs/`, README, CHANGELOG, CONTRIBUTING, release notes) is written in English, to keep the project accessible internationally.
- Code, identifiers, comments and commit messages are in English.
- UI texts go through i18n in German and English; no hard-coded strings in the code. A text with a number takes it as `{count}` (or `{value}`) and has a second one `<key>.one` for 1, or is worded so that it fits both ("Commands: 1"); the tests check this, also for the mail texts.

## Working with Git

- Do not work directly on `main`. Create a branch for each task and prepare a pull request. Merging happens after review by the project owner.
- Every commit carries a `Signed-off-by` line (DCO): `git commit -s`.
- Small, focused commits with a short summary on the first line.
- Behavior changes get an entry in `CHANGELOG.md` under "Unreleased".
- Never commit: passwords, keys, tokens, host names and IP addresses of internal systems. hamstor is published openly under AGPL-3.0-only, so everything in the repository is public.

## Tests and safety during development

- Run destructive ZFS and user commands only in a test VM or against file-backed test pools (`zpool create ... /path/to/file`), never against real pools of the development machine.
- The tool runs as root. Always validate input and run commands without a shell.

## Open decisions

Decided: the project is called **hamstor**, always written in lowercase (also at the start of a sentence, in prose and in the UI); it is not an acronym. The Go module path is `github.com/hamstor-nas/hamstor`.

Decided: live status uses **Server-Sent Events (SSE)** on `GET /api/events`, not WebSocket. Updates only flow from server to browser, SSE works over plain HTTP(S) with the standard library, the browser reconnects by itself, and session cookies apply as for every other request. See "Rules for live updates" below.

### Directory structure (decided with the project skeleton)

```
cmd/hamstor/        main package: flags, startup, HTTPS server, graceful shutdown
internal/accounts/  users module: users and groups of hamstor, GET /api/accounts,
                    POST /api/accounts/users/{create,update,delete,adopt,smb-password,smb-disable,smb-enable}, /api/accounts/groups/{create,members,delete,adopt}
internal/atomicfile/ atomic file writes (temp file, fsync, rename)
internal/auth/       PAM login (cgo), admin group check, sessions, CSRF, brute-force limiter, auth HTTP handlers
internal/audit/     audit log helper: one record per write action
internal/httpjson/   JSON responses and error codes for the API
internal/driveid/   how drives are named outside the UI: short serial number, removing by-id names from messages
internal/drives/    drives module: lsblk, smartctl JSON, health rules, pool mapping, GET /api/drives[/{id}], wiping a drive
internal/events/    server-sent events: GET /api/events, sources polled only while clients are connected
internal/samba/      Samba's programs: passwords, sessions, service, testparm output
internal/config/    config and state directories, config.json (defaults, validation, migrations), flag precedence
internal/logging/   slog setup; log_type field "app" or "audit"; redaction of sensitive values
internal/notify/    notifications: background checks, alerts, event log, SMTP, settings, GET /api/alerts/active and /api/event-log
internal/secrets/   AES-256-GCM secret store (secret.key) and the non-printing Secret type
internal/shares/     shares module: hamstor.conf, the line in smb.conf, GET /api/shares,
                    POST /api/shares/{setup,create,update,delete}; NFS exports: GET /api/shares/nfs,
                    POST /api/shares/nfs/{setup,create,update,delete}
internal/nfs/        NFS server programs: nfsconf, exportfs, service state, /proc/fs/nfsd, other export files
internal/sysexec/   command runner used by all modules: absolute path, fixed args, no shell, timeout
internal/server/    HTTP handlers: /api/... and the SPA with index.html fallback
internal/sysinfo/    system values from /proc and EDAC memory errors from /sys (read-only) for the dashboard: GET /api/system
internal/tlscert/   self-signed TLS certificate, generated on first start
internal/version/   version string, injected via -ldflags
internal/zfs/       pools module: zpool runner, JSON parsing, root pool detection, GET /api/pools[/{name}]
                    datasets: GET /api/datasets[/{name}], POST /api/datasets/{create,set,destroy}
                    snapshots: GET /api/snapshots, POST /api/snapshots/{create,destroy,rollback}
                    automatic snapshots: scheduler, GET|PUT|DELETE /api/snapshot-policies[/{dataset}],
                    POST /api/snapshots/{adopt,destroy-unmanaged}
tools/linkcheck/    link checker for the Markdown files (make linkcheck; not in the package)
web/                Svelte + Vite + TypeScript frontend
web/embed.go        go:embed of web/dist (package github.com/hamstor-nas/hamstor/web)
web/src/components/ shared UI parts (sidebar, status icon, health badge, capacity bar, ...)
web/src/pages/      one page per route (dashboard, pools, datasets, snapshots, drives, ...)
web/src/lib/        API client, session, live stream, hash router, formatting, i18n
web/test/           tests of the frontend logic (pure functions)
web/src/locales/    UI texts, one JSON file per language (en is the reference)
```

Future modules (system) get their own package under `internal/` and their own pages under `web/src/pages/`, like `internal/zfs` for pools and `internal/drives` for drives. A module implements `server.Module` (registers its routes on the protected mux), adds a sidebar entry in `web/src/components/Sidebar.svelte` and a route in `web/src/lib/router.svelte.ts`.

### Rules for authentication and the API

User-facing description: `docs/AUTH.md`.

- Never add a flag, config option or code path that disables PAM or accepts any password. Fake authenticators live in `_test.go` files only.
- New API routes go on the protected mux in `internal/server` (behind `auth.RequireSession`). Only `GET /api/health` and `POST /api/auth/login` are open.
- State-changing requests from the frontend go through `apiFetch` in `web/src/lib/api.ts`, which adds the `X-hamstor-CSRF` header.
- API errors use `httpjson.Error` with a stable code; the frontend translates the code. Login failures always return the same code; never reveal why a login failed.
- The source IP is `auth.PeerIP` (TCP peer); never trust `X-Forwarded-For`.
- Building needs cgo, gcc and `libpam0g-dev`; `make` checks for them.

### Rules for system commands (ZFS and later modules)

User-facing description: `docs/ZFS.md`.

- Run programs only through a `Runner` (`internal/sysexec`): absolute path, fixed argument list, no shell, fixed environment (`LC_ALL=C`), timeout. Tests use a fake runner; never call real `zpool` or `zfs` in tests.
- Prefer JSON output (`zpool ... -j --json-int -p`). Treat all parsed values as untrusted: validate pool names (`zfs.ValidPoolName`), map states to known values, clean free text (`cleanText`).
- Do not pass user input to commands when the data can be filtered from a full listing. When a later write action needs a name argument, validate it first.
- The only copy of system state is `zfs.Service`'s last good result, returned marked as stale (`stale_since`) while reading fails. It is for display only; never base a decision (e.g. a write action or the root pool lock) on it.
- Write actions go through the operation table in `internal/zfs/actions.go` (`zfs.Actions`): fixed arguments, the pool name checked against a fresh pool list (never the stale copy), a precondition from the current state, a confirmation level (`simple`, or `typed` for destructive actions), the per-pool lock and exactly one audit entry per attempt. Never run a write command outside that table. Destructive actions (export; destroy later) set `guarded`: the guard in `internal/zfs/protect.go` resolves the protected paths (`/`, `/boot`, `/usr`, `/var`, `/etc/hamstor`, `/var/lib/hamstor`) with `findmnt --target` for every request and refuses the action for all pools when that fails (fail safe). Never base it on `root_pool_status`, `is_root_pool` or the stale copy.
- Device actions (`internal/zfs/vdevactions.go`) have their own table: the device is addressed by its vdev GUID from a fresh status, the new disk of a replace by an opaque ID from `drives.Service.Disks`, checked again right before the command. Audit and application log carry vdev GUIDs and kernel device names only, never by-id paths or serial numbers; pass zpool messages through `mapVdevError`/`scrubDevices`.
- Import (`internal/zfs/import.go`) has no pool name before it runs: the server scans again and takes the GUID, name and search directories from that fresh scan; only fixed option words come from the request. The scan runs only on an explicit user action. `zpool import` has no JSON output in OpenZFS 2.3; its text parser must stay tolerant.
- Creating a pool (`internal/zfs/create.go`, checks in `createplan.go`): disks by opaque ID from a fresh list, checked again under the lock; never `-f`. `zpool create` partitions the disks before its last checks, so every cause of a late failure that can be known (mountpoint, compatibility set) must be checked before. The form checks in `web/src/lib/poolCreate.ts` mirror the server's rules; change both.
- The systemd unit must not create a private mount namespace (`PrivateTmp`, `ProtectHome`, `ProtectSystem=strict` and similar, `ProtectKernelModules`, `ProtectControlGroups`, `PrivateMounts`, `ReadOnlyPaths` and similar; see docs/INSTALL.md): mounts made by `zpool import` must reach the host.
- Fixtures in `internal/zfs/testdata/` are hand-made unless noted otherwise; replace them with real output from a test VM when available.

### Rules for datasets

User-facing description: `docs/ZFS.md`, "Datasets". Code in `internal/zfs`: `datasets.go` (reading), `datasetplan.go` (names, values, arguments; pure), `datasetactions.go` (checks, run).

- Write commands come from `datasetActions` only and use the per-pool lock of the pool actions. Never `-r`, `-R`, `-f` or `-p`.
- Only properties in `datasetProps` are ever set, with values from its word lists or parsers. A new one needs an entry there, in `shownProps`, in `web/src/lib/datasets.ts` and texts in both languages. The checks in `datasets.ts` mirror the server's; change both.
- Names for write actions follow `ValidDatasetName` (no spaces); `listedDatasetName` is for display only.
- Plan every action on `readDatasets` under the lock, never on the stale list. Unknown snapshots or protected datasets mean refuse.
- `destroy`, `mountpoint`, `canmount` and `readonly` go through `checkDatasetGuard`.
- One command and one audit entry per changed property; only checked values are logged.
- A zfs error is not always a failure: `create` fails if only mounting failed. `tookEffect` reads the state again.
- `testdata/real/zfs-*` is real output; do not edit.

### Rules for snapshots

User-facing description: `docs/ZFS.md`, "Snapshots". Code in `internal/zfs`: `snapshots.go` (reading), `snapshotactions.go` (names, checks). They run through `serveDataset`/`runDataset` like the dataset actions; the rules for datasets apply, too.

- `zfs snapshot`, `destroy` and `rollback` get the full name and nothing else: never `-r`, `-R`, `-f` or `-d`, so that zfs itself refuses whatever would affect more.
- Rollback only to the newest snapshot by `createtxg` (never by name or time), checked again under the pool lock on a fresh list, and through `checkDatasetGuard`.
- Destroy and rollback need the typed full name (`dataset@name`). Holds and clones refuse a destroy.
- Names follow `ValidSnapshotName`; `,` and `%` would make `zfs destroy` take several snapshots.
- The live event carries only the number and `snapshot_rev`, not the list.
- Typed confirmations for datasets and snapshots use `TypedConfirmDialog.svelte`; only the selection of unmanaged snapshots has its own (`UnmanagedDialog.svelte`).

### Rules for snapshot policies

User-facing description: `docs/ZFS.md`, "Automatic snapshots". Code in `internal/zfs`: `policyslots.go` (times; pure), `retention.go` (what to delete; pure), `policies.go` (storage, API), `scheduler.go` (run), `unmanaged.go` (taking over and deleting snapshots of another policy).

- Retention deletes only snapshots with the name prefix `hamstor-auto-` **and** `org.hamstor:auto` with source `local` (`Snapshot.markAutomatic`), whose value is the ID of the dataset's current policy, and whose classes are all known (`managedBy`). Never loosen one of these conditions; in doubt, a snapshot stays.
- zfs reports an unset property as `-`, with the source of the property before it: check the value, too.
- `zfs destroy` gets one full name and nothing else; `zfs snapshot` only the two `-o` with the marks. Never `-r`, `-R`, `-f` or `-d`.
- Removing or switching off a policy never deletes snapshots. Deleting because of a changed policy needs `confirm`, after a preview.
- Snapshots of another policy are only taken over or deleted on request (`unmanaged.go`), and only with prefix **and** local property (`unmanagedBy`): one `zfs set org.hamstor:auto=<id>` or `zfs destroy` per snapshot, never `-r`, `-R`, `-f` or `-d`. Taking over needs valid classes and an active policy, and is refused if the policy is not the one of the preview or retention would delete a snapshot that the user did not confirm.
- The scheduler uses the pool lock and reads pool, free space and snapshots again under it. Every deletion checks first that the policy is unchanged.
- All times come from the clock of `Policies`, which only tests set: no flag, option or environment variable for it.
- Audit: `zfs.snapshot.auto.*` with `audit.SystemUser` and `actor=scheduler`. A lasting problem is recorded once.
- Manual snapshots never get the prefix `hamstor-auto-`.
- The simulation in `scheduler_test.go` fails on every option that is not allowed; new write commands of the scheduler have to go through it.

### Rules for wiping

User-facing description: `docs/DRIVES.md`, "Wiping a drive". Code: `internal/drives/wipe.go` (request, lock, run, check) and `wipeplan.go` (eligibility, signatures, commands).

- The client sends only the opaque drive ID. The server maps it to the by-id path itself; never accept a path or kernel name. A drive or partition without a by-id path is refused.
- Refused are the system disk and every drive that (or whose partitions or holders) is mounted, used as swap, a member of an imported pool, held by LVM, md or device-mapper, or has the EFI partition this system starts from (every drive with an EFI partition if that one is not known). If that cannot be determined, refuse. Check it for the list and again under the per-drive lock right before the first command; never use the stale pool copy.
- Typed confirmation with the kernel name, extra confirmation for USB drives, command preview with `dry_run`. A dry run only reads.
- Fixed program paths and arguments through the `Runner`. `wipefs` is never forced; no `blkdiscard`, no `dd` over the whole disk. `zpool labelclear` on partitions comes before the partition table is removed.
- Always check the result by reading the drive again; anything left is an error that names it.
- Audit action `drive.wipe` and the application log carry the kernel name and signature types only. `wipefs` prints by-id names: map them back (`parseWipefs`) before anything is shown or logged.
- It is not a secure erase; the dialog and the docs must say so.

### Rules for users and groups

User-facing description: `docs/USERS.md`. Code in `internal/accounts`: `names.go` (names, mark), `system.go` (passwd, group), `registry.go` (the list), `state.go` (what may be changed, and why not), `actions.go` (requests), `owned.go` (files, numbers).

- Changed is only what `state.go` calls editable: mark in the fifth comment field **and** entry in `accounts.json` match, the number is in 1000..59999, the account is in no group that is not from hamstor, and it is not the signed-in user. Never loosen one of these conditions, never add a member to the admin group or a group of the system.
- Accounts with the mark cannot sign in (`accounts.LoginBlocked`, `auth.Config.Blocked`); an error there means nobody can. The mark alone decides, not the list.
- `userdel` never gets `-r` or `-f`. Users get no password, shell or home directory.
- Everything is read again under the one lock right before the command. Whether it worked is decided by reading the accounts again, not by the exit code.
- A damaged `accounts.json` is an error and is never overwritten. Numbers of accounts that are gone stay in `used_numbers`.
- A number is checked against NSS, the list and the ZFS accounting; each doubt is a warning that the user has to confirm, and a failed check refuses.
- Tests use the simulated programs in `helpers_test.go`, which reject every command line that is not on their list.

### Rules for network shares

User-facing description, with the reason for every setting: `docs/SHARES.md`. Code: `internal/shares` (`config.go` the file, `smbconf.go` the line in `smb.conf` and what is in the way, `actions.go`), `internal/samba`, `internal/accounts/smb.go`.

- Only `/etc/samba/hamstor.conf` is written, and at most one line is added to `smb.conf`, after a backup. If `smb.conf` is unusual in any way, the admin adds the line.
- `testparm` checks the complete result before anything is written, and `verify` compares the effective values. A file that was changed by hand is never overwritten.
- No guest access: every share has at least one user or group (an empty `valid users` means everybody). Never loosen a global setting without the owner.
- A server in a domain or with another passdb backend is refused (`checkBase`), on the configuration without our line. `server smb encrypt = required` of the admin is never lowered.
- Taking access away must always be possible, also if `smb.conf` has a problem.
- SMB passwords are `secrets.Secret` and reach `smbpasswd` through `RunInput` (stdin) only; `TestSMBPasswordStaysSecret` looks for them everywhere else. Only accounts with the mark get one.
- `smbpasswd` and `pdbedit` run only after `shares.Service.PasswordsBlocked` (`accounts.Options.SMBBlocked`) returned nil, also for reading: the database may belong to a domain or a directory server.
- The Samba entry of a user is removed before the account (then), and a leftover one before a user of that name is created.
- A changed rendering of the file changes what `readConf` accepts: raise `confVersion`, check the golden file and update it with `go test ./internal/shares -args -update`.
- Owners and rights of files are shown, never changed. Samba is never installed, enabled or started before the setup (the package only suggests it), the firewall never touched.

### Rules for NFS exports

User-facing description, with the reason for every option: `docs/NFS.md`. Code: `internal/shares/nfsconfig.go` (files, client parser), `nfs.go` (list, problems), `nfsactions.go`, `internal/nfs`.

- Only `/etc/nfs.conf.d/hamstor.conf` and `/etc/exports.d/hamstor.exports` are written. `/etc/exports`, `/etc/nfs.conf` and other files are only read. Never use the ZFS property `sharenfs`.
- NFSv4 over TCP only. Never add an option or code path that turns on NFSv2/NFSv3 or UDP, or exports with `no_root_squash`, `insecure`, `all_squash` or a `sec` other than `sys`.
- Clients only through `ParseClient`: addresses and networks, no host names, wildcards or `/0`; at least one per export (a line without a client exports to everybody). The JSON in the file is checked again when it is read.
- Write access for a client outside of private networks (`Public`, the same check as the warning) needs `confirm_public_write`, checked by the server on the fresh plan in `runNFS`, not only in the dialog. Never drop or loosen it; deleting an export never needs it.
- The configuration is checked on a copy with `nfsconf` before it is written. After `exportfs -r` or the restart, check the exit code and the result (`etab`, `/proc/fs/nfsd`), and put the old files back on failure.
- Client addresses go to the audit log as configuration, never to the application log; do not log messages of exportfs.
- rpcbind and statd are masked only by the setup, after the preview and a successful restart, and only if `helperUsers` finds nothing that may use them; in doubt they stay. Never unmask them, and never touch them when exports change. A failed mask is a warning, not a rollback.

### Rules for packaging and releases

User-facing description: `docs/RELEASING.md` and `docs/INSTALL.md`, "Verify the download". Code: `packaging/deb/` (package), `packaging/release/` (container build, signing, checking).

- Never generate, copy or handle the real signing key, and never ask for or handle its passphrase: the maintainer keeps it offline. Test keys (`minisign -G -W`) live in the scratchpad only and are deleted afterwards; never commit one, and never replace the public key (`packaging/release/hamstor-minisign.pub`, key ID `E83DE8E472B20DA9`) with a test key in this repository. The scripts still refuse a file containing `PLACEHOLDER`.
- Never create or push a release tag (`v*`) or a GitHub Release; the owner does that. Test the release path in a throwaway clone.
- Release packages come only from `build-in-container.sh`: a clean clone of the tagged commit, tests and build with `--network=none`. Keep it reproducible (no time stamps, host names or paths of the build machine in the package); check with two builds of the same commit.
- `MAINTAINER` and `HOMEPAGE` are set in the `Makefile` only. `debian/copyright` comes from `packaging/deb/copyright.sh`; a new third-party component in the binary needs its license text there and in `THIRD_PARTY_NOTICES.md`. `LICENSE` is the unchanged FSF text.
- The package installs nothing under `/opt` (`build.sh` checks it); the program is `/usr/lib/hamstor/hamstor`. `/etc/hamstor` and `/var/lib/hamstor` are not in the package: postinst and the unit create them, postrm removes them on purge only.
- The files of `docs/` are installed in `/usr/share/doc/hamstor/`, except the developer documents `REQUIREMENTS.md` and `RELEASING.md`. In installed documents, link other installed documents relatively (`INSTALL.md`), everything else with `https://github.com/hamstor-nas/hamstor/blob/main/...`; the README links only absolutely. New lintian tags are fixed or overridden in `packaging/deb/lintian-overrides` with a reason, and listed in `docs/RELEASING.md`.

### Rules for notifications

User-facing description: `docs/NOTIFICATIONS.md`.

- `internal/notify` is the only place that sends mail. A new alert is a new type in `observe.go` with an observation (active, clear or unknown) per check; "unknown" (asleep, not readable) must never end an alert.
- No full serial number, by-id name or WWN in notifications, logs, audit records, the event log or the future bug report. A mail names a drive by kernel name, position and `driveid.Short` (last 4 characters, nothing for short serial numbers); the rest by the kernel name only. Never print a vdev name of zpool in a mail (`device` in `model.go` holds what is allowed), and pass messages of commands through `driveid.Scrub`.
- There must be no option to skip the certificate check, and no fallback to plaintext. Tests set the CA through the unexported `sender.rootCAs`.
- The stored password is only used with the host, port and security mode it was entered for. Texts from a mail server go through `cleanMessage` before they are shown or logged.
- Mail texts are in `internal/notify/locales/` (en is the reference); a new reason code needs a text there and in `web/src/locales/`. The phrases (`headline.*`) and reasons are the same in both places; a test compares them.
- Tests use the in-process fake SMTP server; never a real mail account.

### Rules for live updates

- Live data goes over the SSE stream: a module registers a source with `events.Hub.AddSource(name, interval, poll)`. The hub polls only while at least one client is connected and pushes a value only when its JSON changed.
- The poll function must not fail; errors are part of the value (e.g. `error` field), so the UI can show them.
- The stream checks the session without extending it (`auth.Service.SessionValid`); an open tab must not keep a session alive.
- At most `events.MaxClients` (16) streams; keep-alive every 15 s.

### Rules for configuration, secrets and logging

User-facing description: `docs/CONFIG.md`.

- Two directories: `--config-dir` (`/etc/hamstor`) only for files an admin may edit or replace (`config.json`, its migration backups, the TLS certificate and key); `--state-dir` (`/var/lib/hamstor`) for everything the service writes by itself, secrets included. A new file goes into the state directory unless the admin is meant to edit it.
- Write files only via `atomicfile.Write`. Files that may hold secrets get mode 0600.
- New config keys go into the `config.Config` struct with a default in `config.Default()` and a check in `Validate()`. A change that existing files cannot satisfy by defaults alone (rename, removal, new meaning) raises `config.CurrentVersion` and adds a migration to `productionMigrations`, with a test.
- Precedence: command-line flag > `config.json` > default.
- Hold secret values in `secrets.Secret`, never in plain `string` fields or variables that may be logged. Store them encrypted (`secrets.Store.Encrypt`), never as plaintext.
- Every write action records exactly one entry via `audit.Logger.Record` (user, source IP, action, target, result, old and new value for changes). A request for many snapshots records one per snapshot and one for the request, with the counts. Automatic actions use `audit.SystemUser`; never leave the user empty. Values are written by `internal/audit/values.go` (`none`, `a,b`, one pair of fields per map key); a type of its own needs a `String()`, so that nothing of Go's formatting (`map[`, `<nil>`) gets into the log.
- Log redaction is a safety net, not permission: it covers `Secret` values and keys containing password, secret, token or key, but not free text. By-id names and WWNs of drives are replaced, too (`driveid`). Never put secrets into log messages or error texts.

### Tests and tooling

- Go tests with the standard `testing` package, next to the code (`*_test.go`). `make test` runs them.
- Frontend logic without UI is tested in `web/test/*.test.js` with node's own test runner (bundled by Vite, no test framework; new files are imported in `web/test/all.test.js`); `make test` runs these tests too.
- `make lint` runs `gofmt`, `go vet`, `svelte-check` (TypeScript and Svelte checks) and `make linkcheck`.
- `make linkcheck` checks the links in all tracked `*.md` files offline (`tools/linkcheck`): relative links to files, anchors with GitHub's slugs (a repeated heading gets `-1`, `-2`, ...), and links to `https://github.com/hamstor-nas/hamstor/blob/main/...`, which it maps to the local file. Other URLs are not checked.
- The Go build embeds `web/dist`, so the frontend has to be built first; the Makefile takes care of that.
- Go module path: `github.com/hamstor-nas/hamstor`.

## Machines for tests

- Private, machine-specific rules (which machines there are, how they are reached and reset, which disks may be used) live in `CLAUDE.local.md` in the repository root. That file is not part of the repository (`.gitignore`); never commit it or copy its contents into tracked files, commits or PR texts.
- Without that file, do not run remote commands or hardware tests; ask the maintainer.
- Hardware tests only touch disks that the maintainer has explicitly allowed in that local file.
- Never touch the disk that holds the root filesystem.
