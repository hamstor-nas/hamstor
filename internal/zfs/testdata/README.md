# zpool and findmnt test fixtures

Fixtures for `zpool list -j --json-int -p -o ...` (`*list*.json`),
`zpool status -j --json-int -p` (`*status*.json`), the text output of
`zpool import -d <dir>` (`import-*.txt`) and
`findmnt --json --nofsroot --target <path> --output TARGET,SOURCE,FSTYPE`
(`findmnt-*.json`).

## real/: captured output, do not edit

The `zfs-*` files (datasets) have their own table in [`real/README.md`](real/README.md).

The files in `real/` are **raw, unmodified output** from the Debian 13 test
VM (OpenZFS 2.3), captured with `zpool list -j -p --json-int` and
`zpool status -j -p --json-int`. Never edit them. If a test needs a
variation, copy the file under a different name outside `real/` and
describe the change here.

| File | Situation |
|---|---|
| `real/list-healthy.json` | `zpool list`: pools `scratch` (single disk) and `tank` (mirror), both ONLINE |
| `real/status-healthy.json` | `zpool status`: the same two pools, never scrubbed (no `scan_stats`) |
| `real/status-scrub-finished.json` | `zpool status`: `tank` after a finished scrub with data |
| `real/status-degraded.json` | `zpool status`: `tank` with one mirror disk taken offline, with `status`/`action` texts and the previous scrub |
| `real/status-scrub-running.json` | `zpool status tank` during a running scrub (`SCRUB`/`SCANNING`, `end_time` 0; scan phase done: `examined` == `to_examine`, `issued` about 77 %) |
| `real/status-replacing-running.json` | `zpool status tank` during `zpool replace`: `replacing-1` (type `replacing`) below `mirror-0` with the old and the new disk, both ONLINE; `scan_processed` on `mirror-0`, `replacing-1` and the new disk; scan phase done, `issued` about 2.7 % |
| `real/status-resilver-running.json` | `zpool status tank` during a running resilver (`RESILVER`/`SCANNING`, `end_time` 0, `status`/`action` texts, per-vdev `scan_processed`) |

### File-backed samples (Claude development VM)

Captured unmodified on the Claude development VM (Debian 13, OpenZFS
2.3.9) with **file-backed test pools**: mirrors of two files under
`/srv/ztest`, either used directly as file vdevs (`e2e`, vdev type
`file`) or through loop devices with a device-mapper `delay` target
(`pz`, `wtest`, vdevs `pzslow-a`/`-b` and `zslow-a`/`-b`, type `disk`).
No real disks; no host names or IP addresses. `zpool list` with the
property list hamstor uses (`-o name,size,allocated,free,fragmentation,capacity,health,readonly`),
`zpool status -j -p --json-int <pool>`.

| File | Situation |
|---|---|
| `real/list-file-backed.json` | `zpool list`: `e2e` and `pz` (`readonly` off) and `wtest`, imported read-only (`readonly` on) |
| `real/list-file-backed-degraded.json` | `zpool list` while `e2e` was DEGRADED (same pools) |
| `real/list-lz4-feature.json` | `zpool list` with the added property `feature@lz4_compress`: `active` for `new` and `off`, `disabled` for `old` (created with `-d`). The older list files do not have the property (state unknown) |
| `real/status-scrub-paused.json` | `zpool status pz`: scrub paused mid-run (`SCRUB`/`SCANNING`, non-zero `scrub_pause`; 188M of 300M issued) |
| `real/status-checksum-errors.json` | `zpool status e2e` after 300 MB of one file were overwritten and a scrub repaired them: 1760 checksum errors on `/srv/ztest/e2e-a`, `self_healed`, no data errors, `status`/`action` texts |
| `real/status-faulted.json` | `zpool status e2e` after `zpool offline -f` of one file: pool and mirror DEGRADED, `/srv/ztest/e2e-b` FAULTED (`aux` `EXTERNAL`, "external device fault") |

Tests use `list-file-backed*.json` for these status files (`realLists` in
`fake_test.go`).

Pool import and the export guard (step 7b), same VM, file vdevs under
`/srv/pools` and `/srv/foreign`:

| File | Situation |
|---|---|
| `real/list-no-pools.json` | `zpool list` with no pool imported: **empty** (0 bytes; zpool prints "no pools available" on stderr and exits 0) |
| `real/status-no-pools.json` | `zpool status -j -p --json-int` with no pool imported: `"pools": {}` |
| `real/import-file-backed.txt` | `zpool import -d /srv/pools` (text; OpenZFS 2.3.9 has no JSON for it): `missing`, a mirror with one file moved away (DEGRADED, `/srv/pools/b2` UNAVAIL "cannot open", status and multi-line action), and `healthy`, a cleanly exported mirror (ONLINE) |
| `real/import-other-system.txt` | `zpool import -d /srv/foreign`: `other`, last accessed by another system (status text, action asks for `-f`). Made by copying the file vdev of an imported pool and changing `/etc/hostid` with `zgenhostid` (restored afterwards). The listing shows no host name. |
| `real/findmnt-target-root.json` | `findmnt ... --target /`: `/` on ext4 (`/dev/sda1`); also used for `/boot` and `/usr`, which are on `/` on that VM |
| `real/findmnt-target-var.json` | `findmnt ... --target /var`: `/var` is its own ext4 partition |
| `real/findmnt-target-etc-hamstor.json` | `findmnt ... --target /etc/hamstor`: on `/` (the path is no mount point; findmnt reports the filesystem containing it) |
| `real/findmnt-target-var-lib-hamstor.json` | `findmnt ... --target /var/lib/hamstor`: on the `/var` partition |

There is only one real `zpool list` file from real disks; tests combine it with each other real
status file (for the degraded case its health still says ONLINE, which
also tests that the health comes from `state` in `zpool status`).

### Mirror of two SATA HDDs (old PC)

Supplied by the owner from an old PC (Debian 13, kernel 6.12.121, OpenZFS
2.3.9): pool `hdd-mirror-1tb`, a mirror of two identical WD Red 2.5" 1 TB
(WDC WD10JFCX-68N6GN0, 512e; CMR according to the owner, not checked against a
data sheet; their S.M.A.R.T. data is in `internal/drives/testdata`). Taken with
`-j -p` **without `--json-int`: all numbers are strings**. Sanitized: the GUIDs
and partition UUIDs are replaced by made-up ones, otherwise unmodified; do not
edit. The vdevs are named by partition UUID (`/dev/disk/by-partuuid/...`).

| File | Situation |
|---|---|
| `real/list-hdd-mirror-idle.json`, `-data.json` | `zpool list` (default columns, so without `readonly` and `feature@lz4_compress`): new pool, and with about 50 GiB of data |
| `real/zfs-list-hdd-mirror-idle.json`, `-data.json` | `zfs list`: the pool and `hdd-mirror-1tb/test`, at the same two times |
| `real/status-hdd-mirror-idle.json`, `-data.json` | `zpool status`: never scrubbed, no `scan_stats` |
| `real/status-hdd-mirror-scrub-01.json`, `-scrub-05.json` | running scrub, just started and at 48.7 %; `processed` is 0 |
| `real/status-hdd-mirror-scrub-paused.json` | paused scrub: `SCANNING`, `scrub_pause` set |
| `real/status-hdd-mirror-scrub-canceled.json` | the same scrub canceled: `CANCELED`, **`scrub_pause` still set** |
| `real/status-hdd-mirror-scrub-done.json` | finished scrub without errors |
| `real/status-hdd-mirror-degraded-offline.json`, `-degraded-data.json` | one disk OFFLINE, before and after writing about 4 GB; `scan_stats` still of the canceled scrub |
| `real/status-hdd-mirror-resilver-05.json` | running resilver after `zpool online`; `scan_processed` on the mirror and the resilvered disk only; already 18 checksum errors on both disks and 3 data errors |
| `real/status-hdd-mirror-errors.json` | `zpool status -v` after it: pool ONLINE, ZFS-8000-8A, `error_count` 3, `errlist` with `<metadata>:<0x0>`, which is no file |
| `real/status-hdd-mirror-r2-resilver-done.json` | the second run with the same result, without `errlist` |
| `real/status-hdd-mirror-errors-scrub.json` | after a scrub: no data errors, the 18 checksum errors stay (ZFS-8000-9P) |
| `real/status-hdd-mirror-cleared.json` | after `zpool clear` |

Why the resilver reports errors is not known, see the open item in
`docs/REQUIREMENTS.md`.

## Variations of real files

| File | Copied from | Change |
|---|---|---|
| `variant-strings-list.json` | `real/list-healthy.json` | every JSON integer turned into a string (`4831838208` → `"4831838208"`), to test output without `--json-int` |
| `variant-strings-status.json` | `real/status-healthy.json` | the same change |

## Hand-made

Everything else is **hand-made** in the format of the real files; no real
sample existed for these situations when they were made (data errors, raidz, UNAVAIL):

| Situation | Files |
|---|---|
| Checksum errors and data errors (real checksum errors: `real/status-checksum-errors.json`; data errors: `real/status-hdd-mirror-errors.json`) | `errors-list.json`, `errors-status.json` |
| raidz2 with log mirror, cache and spare | `raidz-list.json`, `raidz-status.json` |
| findmnt `--target` on a ZFS root (`rpool/ROOT/debian` on `/`); no Debian system with ZFS root was available | `findmnt-zfs-root.json` |
| a separate boot pool (`bpool/BOOT/debian` on `/boot`) | `findmnt-zfs-boot.json` |
| `/var` as its own dataset of the root pool (`rpool/var`) | `findmnt-zfs-var.json` |
| snapshots for the datasets of `real/zfs-get-all.json`: holds, clones, both; names and creation times not in the order of `createtxg` (real ones: `real/zfs-snapshots-details.json`) | `zfs-snapshots-tank.json` |
| `/var/lib/hamstor` on a non-root pool (`tank/hamstor`) | `findmnt-zfs-state.json` |

Failing findmnt and unusable output (garbage, truncated JSON, no
filesystem, entries without a type, invalid pool names) are inline in
`protect_test.go`.

The hand-made paused-scrub test was replaced by `real/status-scrub-paused.json`. No fixture exists yet for UNAVAIL devices from real output.
