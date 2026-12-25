# hamstor

The name is always written in lowercase: hamstor.

Web interface for ZFS-based NAS, running on Debian: not only display users, drives, ZFS and system settings, but set them up and configure them directly, including live status and S.M.A.R.T. values.

> **Status:** Early development. The requirements for version 0.1 are in [`docs/REQUIREMENTS.md`](https://github.com/hamstor-nas/hamstor/blob/main/docs/REQUIREMENTS.md). The current code has login via PAM, a pools module with live status and write actions (scrub, clear errors, create, export and import with root pool protection, device offline/online/replace), datasets (create, change, destroy), snapshots (create, destroy, roll back to the newest one, automatic ones with retention), a drives module with S.M.A.R.T. and a wipe function for unused drives, alerts with e-mail notifications, users and groups, network shares over SMB and NFS, and a dashboard; the other modules are not built yet.

## Disclaimer

- hamstor is a hobby project. It is provided "as is", without warranty of any kind, as stated in sections 15 and 16 of the [AGPL-3.0-only](https://github.com/hamstor-nas/hamstor/blob/main/LICENSE). Use it at your own risk.
- **hamstor can irreversibly destroy data**, for example by wiping drives, destroying datasets and snapshots, or rolling a dataset back to a snapshot. Other actions can make data unavailable or open it to others, for example exporting a pool, taking a device offline, or changing shares and exports. Keep tested backups before you use these functions.
- hamstor is not a backup.

## Key points

- A single program (Go binary) with embedded frontend (Svelte) and built-in HTTPS server. No separate web server, no database, no PHP.
- Target platform: current Debian stable on x86-64, official Debian package sources only (plus `contrib` for OpenZFS).
- Login via PAM with system accounts; access only for members of the group `hamstor-admin`.
- ZFS pools, datasets and snapshots, drives and S.M.A.R.T., users and groups, system settings.
- Email notifications (SMTP), audit log via journald.
- UI in German and English.

## Building

hamstor is built natively on Debian 13 "Trixie" (x86-64) with packages from Debian only:

```sh
sudo apt install golang-go nodejs npm make git gcc libpam0g-dev
```

The login uses PAM via cgo, so `gcc` and the libpam headers (`libpam0g-dev`) are needed for building and for `make test`; `make` stops with a clear message if they are missing. A real PAM setup is not needed for the tests.

Tested with Go 1.24.4, Node.js 20.19.2, npm 9.2.0, gcc 14.2 and libpam0g-dev 1.7.0 (Debian 13 packages). The frontend dependencies are fetched from the npm registry on the first build (`npm ci`); their versions are pinned in `web/package-lock.json`.

| Command | What it does |
|---|---|
| `make build` | Builds the frontend (`web/dist`) and the binary `bin/hamstor` with the frontend embedded |
| `make test` | Runs the Go tests and the tests of the frontend logic |
| `make lint` | Runs `gofmt`, `go vet`, `svelte-check` and `make linkcheck` |
| `make linkcheck` | Checks the links and anchors in the tracked Markdown files, offline |
| `make run` | Builds and starts hamstor on `https://localhost:8443` |
| `make deb` | Builds the Debian package `dist/hamstor_<version>_amd64.deb` (see [docs/INSTALL.md](https://github.com/hamstor-nas/hamstor/blob/main/docs/INSTALL.md)) |
| `make clean` | Removes build output, `node_modules` and the local run directory |

`make run` uses the local directories `.run/config` and `.run/state` instead of `/etc/hamstor` and `/var/lib/hamstor`, so it does not need root. On the first start, hamstor creates them, with `config.json` (default settings) and a self-signed TLS certificate in `.run/config`; the browser shows a certificate warning that has to be accepted once. Override the settings with `make run RUN_CONFIG_DIR=/some/dir RUN_STATE_DIR=/other/dir RUN_LISTEN=127.0.0.1:9443`.

The binary accepts these flags:

| Flag | Default | Meaning |
|---|---|---|
| `--config-dir` | `/etc/hamstor` | Configuration directory (`config.json`, TLS certificate and key) |
| `--state-dir` | `/var/lib/hamstor` | State directory (key file, settings made in the UI, snapshot policies, account list, notification state) |
| `--listen` | from `config.json` (`:8443`) | Address and port of the HTTPS server; overrides `server.bind_address` and `server.port` |
| `--version` | | Print the version and exit |

Settings, defaults and their precedence (flag > `config.json` > default) are described in [`docs/CONFIG.md`](https://github.com/hamstor-nas/hamstor/blob/main/docs/CONFIG.md).

The version is taken from `git describe` and injected at build time; set it explicitly with `make build VERSION=0.1.0`.

For frontend work, `cd web && npm run dev` starts the Vite dev server with hot reload and forwards `/api` to a backend started with `make run`.

Ready-made packages are on the [releases page](https://github.com/hamstor-nas/hamstor/releases); the first release, 0.1.0, is marked as a pre-release there, so it does not show up under "Releases" in the sidebar of the repository front page. The section [Verifying a release](https://github.com/hamstor-nas/hamstor/blob/main/README.md#verifying-a-release) tells how to check the download.

## Verifying a release

Releases are signed with minisign. The hamstor public key has the key ID `E83DE8E472B20DA9`:

```
RWSpDbJy5Og96OKwXuvi2I3Sk6nFABCw1D2C6ooio0wxYkvt96MIE0E4
```

The same key is in [`packaging/release/hamstor-minisign.pub`](https://github.com/hamstor-nas/hamstor/blob/main/packaging/release/hamstor-minisign.pub) and is also published on the [organization profile](https://github.com/hamstor-nas). How to check a download before installing it is described in [`docs/INSTALL.md`](https://github.com/hamstor-nas/hamstor/blob/main/docs/INSTALL.md#verify-the-download), "Verify the download". The package also contains a copy (`/usr/share/hamstor/hamstor-minisign.pub`), for checking later updates; it is not an independent trust anchor, because it comes with the download it would have to check.

## Documentation

- [Requirements](https://github.com/hamstor-nas/hamstor/blob/main/docs/REQUIREMENTS.md)
- [Configuration](https://github.com/hamstor-nas/hamstor/blob/main/docs/CONFIG.md)
- [Installation](https://github.com/hamstor-nas/hamstor/blob/main/docs/INSTALL.md), with checking a download
- [Login and sessions](https://github.com/hamstor-nas/hamstor/blob/main/docs/AUTH.md)
- [ZFS pools, datasets and snapshots](https://github.com/hamstor-nas/hamstor/blob/main/docs/ZFS.md)
- [Drives and S.M.A.R.T.](https://github.com/hamstor-nas/hamstor/blob/main/docs/DRIVES.md)
- [Users and groups](https://github.com/hamstor-nas/hamstor/blob/main/docs/USERS.md)
- [Network shares (SMB)](https://github.com/hamstor-nas/hamstor/blob/main/docs/SHARES.md)
- [Network shares (NFS)](https://github.com/hamstor-nas/hamstor/blob/main/docs/NFS.md)
- [Dashboard](https://github.com/hamstor-nas/hamstor/blob/main/docs/DASHBOARD.md)
- [Notifications](https://github.com/hamstor-nas/hamstor/blob/main/docs/NOTIFICATIONS.md)
- [Security policy](https://github.com/hamstor-nas/hamstor/blob/main/SECURITY.md): how to report a vulnerability privately
- [Releasing](https://github.com/hamstor-nas/hamstor/blob/main/docs/RELEASING.md) (for the maintainer)
- [Changelog](https://github.com/hamstor-nas/hamstor/blob/main/CHANGELOG.md)
- [Third-party notices](https://github.com/hamstor-nas/hamstor/blob/main/THIRD_PARTY_NOTICES.md)
- [Notes for Claude Code](https://github.com/hamstor-nas/hamstor/blob/main/CLAUDE.md)

All documentation in this repository is written in English.

To report a bug or contribute a change, see [CONTRIBUTING.md](https://github.com/hamstor-nas/hamstor/blob/main/CONTRIBUTING.md).

## Development with AI assistance

hamstor is developed with substantial help from AI coding assistants (Claude by Anthropic). Every change is reviewed and tested by the human maintainer, who is responsible for the project. The license (`AGPL-3.0-only`) applies unchanged.

## License

hamstor is licensed under the GNU Affero General Public License, version 3 only (SPDX: `AGPL-3.0-only`). The full text is in the file [`LICENSE`](https://github.com/hamstor-nas/hamstor/blob/main/LICENSE).
