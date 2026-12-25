# ZFS pools, datasets and snapshots

The pools module shows all ZFS pools with their state, updated live, and offers **write actions: start, pause, resume and stop a scrub, clear errors, export a pool** (see [Write actions](#write-actions)), **take a device offline, bring it online or replace it** (see [Device actions](#device-actions)) **import a pool** (see [Import](#import)) **and create a pool** (see [Pool creation](#pool-creation)). Datasets and snapshots have their own pages (see [Datasets](#datasets) and [Snapshots](#snapshots)). It does not destroy pools yet. The system is the single source of truth: hamstor asks `zpool` again for every request and poll; the only copy is the last good result, shown marked as stale while reading fails.

## Commands

For reading, hamstor runs these commands, always with an absolute path, a fixed argument list, no shell, the environment `PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C` and a timeout of 15 seconds (a hanging `zpool`, e.g. on a suspended pool, is killed):

| Command | Purpose |
|---|---|
| `/usr/sbin/zpool list -j --json-int -p -o name,size,allocated,free,fragmentation,capacity,health,readonly,feature@lz4_compress` | Pool list with sizes in bytes, the read-only flag and the state of the feature `lz4_compress` |
| `/usr/sbin/zpool status -j --json-int -p` | Health, scrub/resilver state, error counters, vdev tree of all pools |
| `/usr/bin/findmnt --json --list --types zfs --output TARGET,SOURCE,FSTYPE` | Mounted ZFS datasets, to find the root pool |
| `/usr/bin/findmnt --json --nofsroot --target <path> --output TARGET,SOURCE,FSTYPE` | For each protected path, before an export (see [Protected pools](#protected-pools)) |
| `/usr/bin/lsblk -J -b -o NAME,PATH,TYPE,SIZE,MODEL,SERIAL,ROTA,TRAN,FSTYPE,MOUNTPOINTS,PKNAME,PTTYPE,RO,LOG-SEC,LABEL,PARTTYPE,PARTUUID` | Disks for a new pool and for replacing a device (see [Candidates](#candidates-for-the-new-disk)) |
| `/usr/sbin/zpool import -d <dir>` | Scan for importable pools, only when the user clicks "Scan" (see [Import](#import)) |

Without any imported pool, `zpool list -j` prints nothing at all (and "no pools available" on stderr) and exits 0; hamstor reads that as an empty list. Before step 7b this was reported as `command_failed`.

`-j` (JSON output) exists since OpenZFS 2.3, which Debian 13 ships. Without further options, `zpool list -j` prints rounded strings such as `"4.50G"` and `"0%"`; `-p` (exact values) and `--json-int` (JSON integers) make sizes, percentages and counters exact integers. The parser reads the structure `pools → <name> → properties → <property> → value` from `zpool list` and the vdev tree under `vdevs` from `zpool status`.

Numbers must be exact integers (JSON integers, or integer strings such as `"4831838208"` or `"26%"`). A rounded value such as `"4.50G"` is **rejected, never read as 0 or approximated**: the request then reports `command_failed` and the application log names the pool, property and value (`... size = "4.50G": value is not an exact integer (zpool output without -p/--json-int?)`). Only `-` is accepted as "no value" (fragmentation, times). No user input is ever passed to a command: the detail view of one pool is taken from the full `zpool status` output.

The JSON objects `pools` and `vdevs` are keyed by name; hamstor decodes them in document order (the display order of vdevs matters) and uses the key as the name when a value has no `name` field (disks below a mirror have none). Unknown keys are ignored, so new fields in later OpenZFS versions do not break parsing. Most vdev fields are optional: **a missing value means unknown, not zero** (error counters are then `null` in the API and shown as "–"). The `guid` of a vdev is returned as a string (64 bit) and addresses a device in the device actions. Fragmentation and capacity only exist in `zpool list`; the two outputs are combined per pool by name.

Pool names and all other values from the output are treated as untrusted. Pools with names that break the ZFS naming rules are skipped (one WARN each), states are mapped to the known values (anything else becomes `UNKNOWN`), and free text such as vdev names is cleaned of control characters and limited in length. The frontend escapes all text.

## Availability check

At startup hamstor checks that `/usr/sbin/zpool` exists and that the kernel module is loaded (`/sys/module/zfs`). If not, it logs one WARN in the application log (`ZFS is not available`, with `reason=zpool_not_found` or `reason=module_not_loaded`) and keeps running. The API then reports:

```json
{"available": false, "reason": "module_not_loaded", "pools": []}
```

and the UI shows "ZFS not available" with the reason instead of an error. The check runs again on every request (two `stat` calls), so installing ZFS or loading the module takes effect without a restart (logged at INFO).

If ZFS is available but a command fails (non-zero exit, timeout, unreadable output), the answer has `"error": "command_failed"`; the details, including the command's error output, are logged at ERROR once until it works again.

- If an earlier read worked, `pools` holds **that last result** and `stale_since` the time it was read (UTC). The UI keeps showing it greyed out with "Stale since HH:MM" plus the red notice, instead of removing the pool cards. This copy is kept in memory for display only; it is never used for decisions, and it is dropped when ZFS becomes unavailable.
- Without an earlier result, `pools` is empty.
- The next successful read replaces it, and `stale_since` disappears.

## Root pool

The pool that holds the running operating system is the pool of a ZFS dataset mounted on `/`, `/boot` or `/usr` (from `findmnt`; the pool is the part of the dataset name before the first `/`). It is marked `"is_root_pool": true` and shown with a "Root pool" badge. The badge is a display only; scrub and clear are allowed on the root pool. Export is guarded separately and covers more paths, see [Protected pools](#protected-pools).

The API reports the result of the detection as `root_pool_status`: `"detected"` if `findmnt` worked (also when no ZFS dataset is mounted, so no pool is marked), `"unknown"` if `findmnt` failed. Then no pool is marked, one WARN is logged, and the UI shows a hint. Destructive actions do not depend on this field: the export guard resolves the protected paths itself, at the time of the request, and refuses export for all pools when that fails.

## API

All endpoints require a session (see [`AUTH.md`](AUTH.md)). The read endpoints only answer `GET`; the write actions are described under [Write actions](#write-actions).

| Endpoint | Answer |
|---|---|
| `GET /api/pools` | `200` with `{available, reason?, error?, stale_since?, root_pool_status?, pools: [...]}`; pools without `vdev_groups` |
| `GET /api/pools/{name}` | `200` with one pool including `vdev_groups` and `root_pool_status`; `400 invalid_pool_name` if the name breaks the ZFS naming rules; `404 pool_not_found`; `503 zfs_unavailable` with `reason`; `500 zfs_command_failed` |
| `GET /api/events` | Server-sent events, see Live updates |
| `GET /api/pools/{name}/actions/{action}` | Preview of a write action (changes nothing) |
| `POST /api/pools/{name}/actions/{action}` | Run a write action (scrub, clear, export) |
| `GET /api/pools/{name}/vdevs/{guid}/candidates` | The device to replace and the disks that could replace it |
| `GET /api/pools/{name}/vdevs/{guid}/actions/{action}?temporary=&new_device=` | Preview of a device action |
| `POST /api/pools/{name}/vdevs/{guid}/actions/{action}` | Run a device action (`offline`, `online`, `replace`) |
| `GET /api/pools/create/candidates` | Disks, layouts and compatibility sets for a new pool |
| `POST /api/pools` | Create a pool; with `"dry_run": true` only the preview |
| `POST /api/zfs/import/scan` | Scan for importable pools (changes nothing) |
| `GET /api/zfs/import/{guid}?read_only=&force=` | Preview of an import, from the last scan |
| `POST /api/zfs/import/{guid}` | Import a pool |

A pool:

```json
{
  "name": "tank",
  "health": "ONLINE",
  "size": 4385161609216,
  "allocated": 1099511627776,
  "free": 3285649981440,
  "fragmentation": 3,
  "capacity": 25,
  "is_root_pool": false,
  "scan": {
    "function": "scrub",
    "state": "scanning",
    "start_time": "2026-11-22T02:00:01Z",
    "end_time": null,
    "examined": 966367641600,
    "issued": 536870912000,
    "total": 2199023255552,
    "repaired": 0,
    "errors": 0,
    "paused": false,
    "percent": 24.41,
    "rate": 536870912,
    "eta_seconds": 3096
  },
  "data_errors": 0,
  "vdev_groups": [
    {"class": "data", "vdevs": [
      {"name": "mirror-0", "type": "mirror", "state": "ONLINE",
       "read_errors": 0, "write_errors": 0, "checksum_errors": 0,
       "children": [
         {"name": "ata-...", "type": "disk", "state": "ONLINE", "path": "/dev/disk/by-id/ata-...-part1",
          "read_errors": 0, "write_errors": 0, "checksum_errors": 0}
       ]}
    ]}
  ]
}
```

| Field | Meaning |
|---|---|
| `size`, `allocated`, `free` | Bytes |
| `fragmentation` | Percent of free space fragmentation; `null` if `zpool` reports `-` |
| `capacity` | Used share in percent |
| `read_only` | The pool is imported read-only (property `readonly`); no write actions except export. zpool reports no usage for such a pool (`allocated` 0, `free` equal to `size`, capacity and fragmentation 0; seen with OpenZFS 2.3.9), so the UI shows "–" for used, free, capacity and fragmentation, without a capacity bar, and the note "Usage is not reported for read-only pools" (list, detail page, dashboard). The API passes the values on unchanged. |
| `health` | From `state` in `zpool status` (the `health` property of `zpool list` is only the fallback): `ONLINE`, `DEGRADED`, `FAULTED`, `OFFLINE`, `UNAVAIL`, `REMOVED`, `SUSPENDED`, or `UNKNOWN` |
| `scan` | From `scan_stats` in `zpool status` (next to `vdevs`). The key is absent if the pool was never scrubbed: then `function` and `state` are `none`. A resilver uses the same object with `RESILVER`. |
| `scan.function` | `none`, `scrub`, `resilver`, `error_scrub`; `unknown` with the raw value in `function_raw` |
| `scan.state` | `none`, `scanning`, `finished`, `canceled`; any other value (not captured yet, e.g. a running or paused scan may use other words) is `unknown` with the raw value in `state_raw`, never an error |
| `scan.examined`, `issued`, `total` | Bytes scanned (`examined`, the scan phase), issued (`issued`, the data phase: data read and verified) and to examine (`to_examine`) |
| `scan.percent` | `issued / (to_examine − skipped) × 100` (rounded down to two decimals; `to_examine` alone if `skipped` is not smaller), while scanning or in an unknown state; `null` if the base is 0 and for finished or canceled scans. **Not** `examined / to_examine`: the scan phase finishes first, so `examined` reaches `to_examine` while the scrub is far from done (real samples: running scrub examined 100 %, issued 77 %; running replace examined 100 %, issued 2.7 %). `examined` is shown separately as "Scanned". |
| `scan.rate`, `eta_seconds` | Only in state `scanning` and not paused: rate = `issued_bytes_per_scan` / (now − `pass_start` − `scrub_spent_paused`), time left = (`to_examine` − `skipped` − `issued`) / rate. `null` otherwise. The UI rounds the time left (never truncates): under 60 s "N s", under 10 min "M min S s", under 1 h "M min", from 1 h "H h M min". |
| `scan.paused` | The state is `scanning` and `scrub_pause` is non-zero (real output prints `0` when not paused). A scrub that was canceled while paused keeps its old `scrub_pause`; it is not paused |
| `status`, `action` | The `status` and `action` messages of `zpool status` (e.g. "One or more devices has been taken offline by the administrator. …"). English free text from ZFS, only present when ZFS reports a problem; omitted otherwise. Line breaks are kept, zpool's indentation tabs and other control characters removed, at most 4096 bytes. The UI shows them untranslated as plain text in a collapsible box. |
| `data_errors` | Number of known data errors (the `errors:` line of `zpool status`); `null` if not reported |
| `vdev_groups[].class` | `data`, `log`, `special`, `dedup`, `cache`, `spare` |
| vdev `type` | e.g. `mirror`, `raidz`, `disk`, `replacing` (during `zpool replace`: a `replacing-N` vdev at position N with the old and the new disk as children), `spare`; anything unknown becomes `unknown`. Shown next to the name for all types except disk and file. |
| vdev `state` | As `health`; spares are `AVAIL` or `INUSE`; `UNKNOWN` if missing |
| vdev `read_errors`, `write_errors`, `checksum_errors` | Counters; `null` if `zpool` did not report them |
| vdev `scan_processed` | Bytes a running scrub or resilver has processed on this vdev; omitted if not reported. Shown next to the vdev name. |

Times are UTC (RFC 3339). `zpool status -j --json-int` prints them as Unix seconds (`start_time`, `end_time`, `pass_start`); `0` means no time.

## Write actions

Every action is a **fixed operation in code**: program path (`/usr/sbin/zpool`) and arguments are fixed, no shell is used, and the pool name is the only variable. The name must follow the ZFS naming rules and name a pool of a **fresh** pool list (read for this request; the stale copy shown while reading fails is never used). Nothing else from the request reaches a command.

| Action (`{action}`) | Command | Audit action | Confirmation | Precondition (current state) |
|---|---|---|---|---|
| `scrub-start` | `zpool scrub <pool>` | `zfs.scrub.start`, or `zfs.scrub.resume` if the scrub is paused | simple | no scrub running (a **paused** scrub is resumed by this action), no resilver running |
| `scrub-pause` | `zpool scrub -p <pool>` | `zfs.scrub.pause` | simple | a scrub is running and not paused |
| `scrub-stop` | `zpool scrub -s <pool>` | `zfs.scrub.stop` | simple | a scrub is running or paused |
| `clear` | `zpool clear <pool>` | `zfs.clear` | simple | none |
| `export` | `zpool export <pool>` | `zfs.pool.export` | **typed** | the pool is not protected, and the protected pools could be determined (see [Export](#export)) |

The audit name of `scrub-start` is derived from the pool state read for the request: resuming a paused scrub is logged as `zfs.scrub.resume` (same command). A request refused before the state is read (body, confirmation, lock) is logged as `zfs.scrub.start`.

**All actions except export** are refused on a pool imported read-only (`409 pool_read_only`): on such a pool `zpool scrub` waits in the kernel for a transaction group sync that never comes, and the process cannot be killed (seen with OpenZFS 2.3.9). The flag comes from the pool property `readonly` (`read_only` in the API). Exporting a read-only pool works (tested); it is also the only way to make the pool writable again: **read-only can only be chosen at import time**, so the pool has to be exported and imported again without the read-only option. The UI says so on the pool page and in the import dialog.

Also seen: `zpool scrub -p` on a pool without a running scrub exits 0 without a message, so the precondition is the only check there.

`zpool clear` resets the read, write and checksum counters of the pool and its devices and the list of data errors, and tries to bring faulted devices back. It repairs nothing. If the scan state is `unknown`, the preconditions do not block; zpool decides. In every case **zpool is the final judge**: its errors are mapped to an error code plus its short message (see below).

### Confirmation levels

- **simple:** the client sends `{"confirm": true}`. The UI shows a dialog with an explanation, the command and Confirm / Cancel.
- **typed:** the client additionally sends the pool name, `{"confirm": true, "confirm_name": "tank"}`; the server checks that it equals the target exactly (case-sensitive, no trimming). Used by **export**, **replace**, **creating a pool** and an **import with force** (later also destroy). The UI shows a text field and keeps Confirm disabled until the name matches.

A missing or false `confirm`, or a missing name for "typed", gets `400 confirmation_required`; a wrong name `400 confirmation_mismatch`.

### Command preview

`GET /api/pools/{name}/actions/{action}` returns the confirmation level, the exact command line that would run and whether the preconditions hold now. The command line is built from the same fixed arguments and is **for display only; it is never used to run anything**. Names with characters other than letters, digits and `_-.:` are shown in single quotes.

```json
{"action": "scrub-pause", "pool": "tank", "confirm": "simple",
 "command": "/usr/sbin/zpool scrub -p tank", "allowed": true}
```

With a failed precondition: `"allowed": false, "reason": "no_scrub_running"`.

### Running an action

`POST /api/pools/{name}/actions/{action}` with `Content-Type: application/json`, the CSRF header and the confirmation body. Success: `200` with `{"action", "pool", "command", "result": "success"}`. The new state reaches the page through the live updates (within `zfs.poll_interval_seconds`).

- **One action per pool at a time.** A second request for the same pool while one runs gets `409 action_in_progress`.
- The actions return within seconds to a minute, so they run synchronously in the request, with a timeout per operation: 15 seconds for scrub and clear, 60 seconds for export (it unmounts every dataset), 120 seconds for import (it mounts them) and for creating a pool (it partitions the disks). If the browser disconnects, the command still runs to its end, so that the audit entry says what happened. Long-running actions can later set their own timeout or be wrapped in a job queue.
- **Timeout:** at the timeout the process is killed and the request gets `504 zfs_action_timeout`. A process stuck in the kernel cannot be killed; then the request still answers `504` 5 seconds later, **the pool stays locked** (`409 action_in_progress`) until zpool really ends, and the application log gets one WARN `pool action did not end in time` and, when it ends, one line `pool action ended after its timeout` with the result.
- Only members of the admin group can call the endpoints (as all of `/api/`, see [`AUTH.md`](AUTH.md)).

| Status | Code | When |
|---|---|---|
| 400 | `invalid_pool_name` | The name breaks the ZFS naming rules |
| 400 | `confirmation_required`, `confirmation_mismatch` | See Confirmation levels |
| 400 | `bad_request` | Body is not valid JSON or has unknown fields |
| 404 | `unknown_action` | No such action (e.g. `destroy`) |
| 404 | `pool_not_found` | The pool is not in the current pool list (or zpool reports "no such pool") |
| 405 | `method_not_allowed` | Other methods than GET, HEAD and POST |
| 409 | `action_in_progress` | Another action on this pool is running |
| 409 | `scrub_running`, `resilver_running`, `no_scrub_running`, `scrub_already_paused` | Precondition failed, or zpool reported the same ("currently scrubbing", "currently resilvering", "there is no active scrub", "scrub is paused") |
| 409 | `pool_suspended` | zpool: pool I/O is currently suspended |
| 409 | `pool_read_only` | The pool is imported read-only (all actions except export) |
| 409 | `protected` | Export: the pool holds a protected path; `message` names them, e.g. `holds /, /var` |
| 409 | `protection_unknown` | Export: the protected pools could not be determined; refused for every pool |
| 409 | `pool_busy` | Export: zpool reported that the pool or a dataset is busy ("pool or dataset is busy", "pool is busy") |
| 415 | `bad_request` | Not `Content-Type: application/json` |
| 500 | `zfs_action_failed` | Any other zpool error |
| 500 | `zfs_command_failed` | The pool state could not be read |
| 504 | `zfs_action_timeout` | zpool did not end within the timeout (see above) |
| 503 | `zfs_unavailable` | zpool or the kernel module missing |

Errors from zpool carry its first error line as `message` (English, cleaned, at most 300 bytes), e.g. `{"error": "no_scrub_running", "message": "cannot pause scrubbing tank: there is no active scrub"}`. The UI shows the translated code and this message.

### Audit and application log

**Every attempt** with a known action and a valid pool name is recorded in the audit log: user, source IP, action (`zfs.scrub.start`, `zfs.scrub.resume`, `zfs.scrub.pause`, `zfs.scrub.stop`, `zfs.clear`, `zfs.pool.export`; imports see [Import](#import), new pools see [Pool creation](#pool-creation)), target (the pool) and the result:

| Result | When | Extra field |
|---|---|---|
| `success` | The command ran successfully | – |
| `refused` | A check rejected the request: body or content type, confirmation, lock (`action_in_progress`), unknown pool, precondition, read-only pool, protected pool (`protected`, `protection_unknown`), ZFS not available, or zpool refused for a known state reason (`scrub_running`, `resilver_running`, `no_scrub_running`, `scrub_already_paused`, `pool_not_found`, `pool_suspended`, `pool_busy`, and for imports `pool_name_conflict`, `force_required`, `import_pool_not_found`) | `reason`: the error code, with zpool's message if any |
| `error` | An unexpected failure: any other zpool error (`zfs_action_failed`), a timeout (`zfs_action_timeout`), or the pool state could not be read (`zfs_command_failed`) | `error`: the code with zpool's message |

Successful actions are logged at INFO, refused and failed ones at WARN. Requests for an unknown action or with an invalid pool name are rejected before that and not recorded (their path never reaches a command). The preview writes no audit entry. Example (time field omitted):

```
level=INFO msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.scrub.start target=tank result=success
level=WARN msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.scrub.pause target=tank result=refused reason=no_scrub_running
level=WARN msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.clear target=tank result=error error="zfs_action_failed: cannot clear errors for tank: permission denied"
```

**Refused requests appear only in the audit log.** The application log gets a WARN only for unexpected failures: `pool action failed` (result `error` from zpool) or `pool action did not end in time` (stuck zpool, see below). Exceptions: an export refused because the protected pools are unknown also logs `protected pools unknown; refusing destructive pool actions for all pools` with the reason (the preview does not), and a failed scan of a search path logs `scanning for importable pools failed`. A failed read of the pool state is logged by the pools module at ERROR, once until it works again.

### A zpool process stuck in the kernel

Some situations make `zpool` wait in the kernel (state `D`) for something that never happens, e.g. `zpool scrub` on a read-only pool (now refused, see above) or a pool whose devices hang. Such a process **cannot be killed**, not even with `SIGKILL`; only a reboot ends it, and the affected pool usually cannot be exported until then.

What hamstor does:

- The request answers `504 zfs_action_timeout` after the operation's timeout plus 5 seconds; the pool stays locked for actions (`409 action_in_progress`) while the process exists. One WARN in the application log.
- Reading the pool state usually keeps working (it was so in the observed case).
- **On stop or restart, hamstor does not wait for it:** after SIGTERM, running requests get at most 10 seconds (`shutdownTimeout`); then hamstor closes the remaining connections, logs one WARN `requests still running after the shutdown timeout; closing them and exiting`, and exits normally.
- **systemd, however, waits for every process of the service**, including the stuck `zpool` child: it sends SIGTERM, waits `TimeoutStopSec` (default 90 s), sends SIGKILL, waits up to `TimeoutStopSec` again, then gives up, logs that processes remain and marks the stop as failed. A restart or package upgrade therefore takes about three minutes (observed: 193 s), after which the new hamstor process starts normally. The stuck process stays until the next **reboot**, which is the only fix.

### Export

`zpool export <pool>` unmounts all datasets of the pool and removes it from the system; the data stays on the disks and the pool can be imported again. The confirmation is **typed**. There is **no force option** (`zpool export -f`): if the pool is busy (a program, a shell inside a mountpoint, a share), zpool refuses with `cannot unmount '/tank': pool or dataset is busy`, which the API returns as `409 pool_busy` with that message; stop what uses the pool and try again.

- Exporting during a scrub is allowed; the scrub is interrupted. The dialog warns that shares, services and programs using the pool stop working. Shares of hamstor on the pool are named.
- **An export removes the pool from the cache file** (`/etc/zfs/zpool.cache`), so it is **not imported again at boot** (checked on the Claude development VM: the pool disappeared from `zdb -C`; an import adds it again).
- After a successful export the UI leaves the pool page for the pools list and shows "Pool … exported".
- Export is refused for protected pools and while the protected pools are unknown (next section).

### Protected pools

Export and replacing a device (later also destroy) are refused for the pools the running system and hamstor need. The guard is generic (`operation.guarded` in `internal/zfs/actions.go`), so destroy will use it unchanged.

**Protected paths:** `/`, `/boot`, `/usr`, `/var`, `/etc/hamstor` and `/var/lib/hamstor` (the program in `/usr/lib/hamstor` is covered by `/usr`). For each path hamstor runs `findmnt --json --nofsroot --target <path> --output TARGET,SOURCE,FSTYPE` (fixed path `/usr/bin/findmnt`). `--target` reports the filesystem that contains the path, also when the path is no mount point of its own (`/etc/hamstor` is usually on `/`, `/var/lib/hamstor` on the filesystem of `/var`). Only filesystems of type `zfs` count; their pool is the part of `SOURCE` before the first `/`. Every pool found is protected, with the paths it holds.

- An export of a protected pool gets `409 protected` with `message` `holds /, /var` (audit `result=refused reason="protected: holds /, /var"`). The UI loads the export preview when the pool page opens and shows the button disabled with the reason.
- **Fail safe:** if any path cannot be resolved — findmnt fails or is missing, prints nothing, invalid JSON, no filesystem, an entry without target, source or type, or a ZFS source that does not start with a valid pool name — the protected set is unknown and **export is refused for all pools** (`409 protection_unknown`, with the reason as `message`). Stacked mounts (several entries for one path) are all taken into account. Each path must exist (checked before findmnt, which fails silently for a missing path); otherwise the message names it, e.g. `cannot determine the protected pools: /etc/hamstor does not exist`.
- **Development run** (`make run` or `./bin/hamstor --config-dir ... --state-dir ...` on a machine without the package): `/etc/hamstor` and `/var/lib/hamstor` usually do not exist, so export is refused for all pools. There is no override. To satisfy the guard, create both as root: `mkdir -m 0700 /etc/hamstor /var/lib/hamstor`. findmnt then resolves them to the filesystems they are on, like on an installed system. Remove them again with `rmdir /etc/hamstor /var/lib/hamstor` when done.
- The guard runs for every export request and every preview, against the current mounts; nothing is cached. It does not use `root_pool_status` or the stale pool copy.
- Tested on the Claude development VM (ext4 root): a dataset of a test pool mounted at `/boot` made that pool protected (`holds /boot`, export refused, other pools exportable); `/usr/bin/findmnt` bind-mounted over with `/bin/false` made export fail safe for all pools while scrub kept working. A **positive test on a Debian system that boots from ZFS** is still open ([REQUIREMENTS.md](https://github.com/hamstor-nas/hamstor/blob/main/docs/REQUIREMENTS.md)).

### Debian's monthly scrub

`zfsutils-linux` ships a cron job (`/etc/cron.d/zfsutils-linux`) that scrubs all healthy pools on the second Sunday of every month (`/usr/lib/zfs-linux/scrub`). hamstor leaves it as it is. The later scheduled-scrub step has to take it into account, so that hamstor does not start a second scrub (open item in [REQUIREMENTS.md](https://github.com/hamstor-nas/hamstor/blob/main/docs/REQUIREMENTS.md)). A scrub started by the cron job shows up like any other: "Start scrub" is disabled while it runs, and it can be paused or stopped from the UI.

## Device actions

A device (leaf vdev: a disk, partition or file) is addressed by its **vdev GUID**, which must be in a fresh `zpool status` of the pool. No text from the client reaches a command.

| Action | Command | Audit action | Confirmation | Precondition |
|---|---|---|---|---|
| `offline` | `zpool offline [-t] <pool> <guid>` | `zfs.vdev.offline` | simple | not offline yet |
| `online` | `zpool online <pool> <guid>` | `zfs.vdev.online` | simple | not online yet |
| `replace` | `zpool replace <pool> <guid> <by-id path>` | `zfs.vdev.replace` | **typed** | not being replaced already; pool not protected; new disk eligible |

- **Offline** is persistent by default: it survives a reboot and an export/import. With `"temporary": true` ("Only until the next reboot", `-t`) it does not. zpool refuses when no valid copy would remain (`409 no_valid_replicas`).
- **Online:** zpool exits 0 even if the device stays faulted and only prints a warning; the answer then has `warning` with that text, and the UI shows it in amber.
- **Replace** returns when the resilver has started. The resilver runs in the background and shows up in the existing view (`replacing-N` with both devices); afterwards the old device leaves the pool. There is no force option.
- **Read-only pools:** all three get `409 pool_read_only`. Groups (`mirror-0`) get `vdev_not_a_device`, hot spares `vdev_is_spare`.
- Timeouts: 15 seconds, replace 60 seconds. The pool lock applies; replace also takes a lock over all pools, so that two replacements cannot pick the same disk.

### Candidates for the new disk

`GET .../candidates` lists all disks; those that cannot be used carry a `reason` and are shown disabled. `new_device` in a request is the opaque `id` from this list (derived from the by-id path), never a path or kernel name. **The list is read again and the disk checked again right before the command.** It needs only lsblk, not smartctl. If lsblk or `/dev/disk/by-id` cannot be read, replace fails (`500 device_list_failed`).

A disk is eligible if none of these applies (the first one is shown):

| Reason | Meaning |
|---|---|
| `system_disk` | `/`, `/boot`, `/efi`, `/usr`, `/var`, `/opt`, `/etc` (or something below) or swap is on it |
| `in_pool` | Belongs to an imported pool (`detail`: its name) |
| `mounted` | Something on it is mounted |
| `zfs_label` | lsblk reports `zfs_member`, e.g. an exported pool or a disk that was replaced earlier |
| `luks` | LUKS |
| `has_partitions` | Has partitions, whatever is on them |
| `has_signature` | A filesystem, RAID or LVM signature (`detail`: the type) |
| `in_use` | Another layer sits on it (multipath, md, crypt) |
| `has_partition_table` | A partition table without partitions; the UI says "The disk has a partition table, wipe it first" |
| `read_only`, `no_medium` | Write-protected; size 0 (card reader) |
| `no_by_id` | No usable name in `/dev/disk/by-id` |
| `too_small` | Smaller than the replacement must be; `missing_bytes` says by how much ("Too small by 1 GiB") |

The command uses the by-id path of the **whole disk**: `wwn-` first, then a name built from model and serial number (`ata-`, `nvme-`, `scsi-`, `usb-`, `virtio-`, `mmc-`), then `nvme-eui.` and similar. ZFS partitions the disk itself.

**Size:** the disk is compared with `rep_dev_size` of the old device from `zpool status`, the smallest size zpool accepts for a replacement (checked with file vdevs on OpenZFS 2.3.9: 4096 bytes less is refused, the same size is accepted). It is never larger than the old device, so an equal or larger disk is never blocked, and a slightly smaller one is allowed if ZFS can use it. Right after a pool was created the value can still equal the full device size. Without the value nothing is blocked. **zpool remains the final judge:** partitioning takes about 10 MiB of a whole disk, so it may still refuse (`409 device_too_small`).

A disk with old data becomes a candidate after it was wiped on the Drives page, see [DRIVES.md](DRIVES.md#wiping-a-drive).

### Replace on protected pools

Replace is refused (`409 protected`, or `409 protection_unknown`, see [Protected pools](#protected-pools)) on pools behind `/`, `/boot`, `/usr`, `/var`, `/etc/hamstor` and `/var/lib/hamstor`. **Boot loader limitation:** such a pool usually lives on partitions next to an EFI or boot partition. `zpool replace` with a whole disk would copy the pool data only; the new disk would have no boot partition and no boot loader, and the system might not start when the other disk fails. Offline and online stay allowed. A step-by-step guide with the matching commands is planned ([REQUIREMENTS.md](https://github.com/hamstor-nas/hamstor/blob/main/docs/REQUIREMENTS.md), Future extensions); the refusal message will point to it once it exists.

### Errors and logs

| Status | Code | When |
|---|---|---|
| 400 | `invalid_guid`, `device_required`, `bad_request` | Not a GUID; replace without a new disk; an option that does not belong to the action |
| 404 | `vdev_not_found`, `device_not_found` | GUID not in the pool; unknown `new_device` |
| 409 | `vdev_already_offline`, `vdev_already_online`, `vdev_replacing`, `vdev_not_a_device`, `vdev_is_spare` | Precondition |
| 409 | `device_not_eligible` | `message` is the reason code from the table above |
| 409 | `no_valid_replicas`, `device_too_small`, `device_in_use`, `device_not_clean` | zpool refused |
| 500 | `device_list_failed` | Disks could not be read |

Plus the codes of the pool actions. Every attempt with a known action, a valid pool name and a valid GUID gets one audit entry with `vdev_guid`, `device`, for offline `temporary`, for replace `new_device` and, after success, `new_vdev_guid`. `device` and `new_device` are **kernel names** (`sdb1`, `sdf`), `file` for a file vdev or `unknown` (missing device, or refused before it was looked up).

**By-id paths and full serial numbers are never logged.** zpool's messages are cleaned before they are logged or returned: the new disk appears as `/dev/sdf`, other by-id names as `[device]`. The UI shows model, serial number and the command with the by-id path, so that the right disk is pulled.

```
level=INFO msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.vdev.replace target=tank vdev_guid=2115914828910032879 device=sdf1 new_device=sdg new_vdev_guid=6130557300474607027 result=success
```

## Import

Importing has its own endpoints, because there is no pool name before the import.

### Scan

`POST /api/zfs/import/scan` runs `zpool import -d <dir>` for **each** directory in `zfs.import_search_paths` (default `["/dev/disk/by-id"]`, see [`CONFIG.md`](CONFIG.md)), with a timeout of 60 seconds per directory. It changes nothing and writes no audit entry. It runs **only on an explicit user action** (the "Scan" button), never on page load. The result is kept for 2 minutes for the import preview; the import itself always scans again.

OpenZFS 2.3.9 has **no JSON output** for `zpool import` (`-j` is rejected), so hamstor parses the text output: one record per `pool:` line with `id` (the GUID), `state`, the optional `status`, `action` and `comment` texts (continuation lines start with a tab) and the `config:` tree (name, state and further text such as `cannot open`, with its indentation level). Unknown keys are ignored; records with an invalid pool name or GUID are skipped (one WARN with the count); text without any record is an error for that directory. A directory that does not exist or is no directory is reported per path (`not_found`, `not_a_directory`); a failing zpool call as `scan_failed` with zpool's first error line. Pools found in several directories are merged by GUID.

```json
{"scanned_at": "2026-11-24T16:51:00Z",
 "paths": [{"path": "/dev/disk/by-id"}, {"path": "/srv/pools", "error": "not_found", "message": "..."}],
 "pools": [{"name": "tank", "guid": "9843321266909843628", "state": "ONLINE",
            "status": "The pool was last accessed by another system.",
            "action": "The pool can be imported using its name or numeric identifier and\nthe '-f' flag.",
            "importable": true, "other_system": true, "needs_force": true,
            "missing_devices": false, "name_conflict": false,
            "search_paths": ["/dev/disk/by-id"],
            "devices": [{"name": "tank", "state": "ONLINE", "depth": 0}, {"name": "ata-...", "state": "ONLINE", "depth": 1}]}]}
```

| Field | Derived from |
|---|---|
| `importable` | `state` is ONLINE or DEGRADED and the action text does not say "cannot be imported" |
| `other_system` | status text mentions another system ("last accessed by another system") |
| `needs_force` | `other_system`, or the action text asks for `'-f'` |
| `missing_devices` | status text mentions missing or damaged devices, or a device in the tree is UNAVAIL, FAULTED or REMOVED |
| `name_conflict` | an imported pool has the same name (at scan time; checked again on import) |

### Import a pool

`GET /api/zfs/import/{guid}?read_only=true&force=true` previews the command for a pool of the last scan (`409 scan_required` if there is none or it is older than 2 minutes). `POST /api/zfs/import/{guid}` with `{"confirm": true, "read_only": false, "force": false}` (plus `"confirm_name"` with force) imports it:

1. The GUID must be a canonical unsigned 64-bit decimal number (`400 invalid_guid` otherwise, not audited).
2. **The server scans again** and looks the GUID up in that fresh result (`404 import_pool_not_found`). The pool name, the directories (`-d`, those where the pool was found) and the GUID for the command come from this scan; from the request only the two booleans are used, as fixed words.
3. Confirmation: **simple**, or **typed** with force (the pool name from the scan must be entered).
4. Checks against the fresh scan and a fresh pool list: `409 pool_not_importable`, `409 pool_name_conflict` (an imported pool has the same name; importing under a new name is not offered), `409 force_required` (the pool asks for `-f` and force is not set), `409 force_not_needed` (force set although not needed; force is only offered when needed).
5. Command: `zpool import -d <dir> [-d <dir>...] [-o readonly=on] [-f] <guid>`, timeout 120 seconds.

Options:

- **Read-only** (`-o readonly=on`): offered for every import. Read-only cannot be changed later; to make the pool writable, export it and import it again without the option. Scrub and clear are refused on a read-only pool.
- **Force** (`-f`): only offered when the scan says the pool needs it, typically "last used by another system". The dialog explains that the pool may still be in use by another system and that importing it on two systems at the same time destroys it. zpool's own refusal ("pool was previously in use from another system") is mapped to `force_required` too; only its first line is passed on (the second line names the other host).

Locks: a **global import lock** covers scan and import (`409 action_in_progress` for a second scan or import meanwhile); during the import the pool name is locked as well, like the pool actions. The audit entry is `zfs.pool.import` with the pool name as target (the GUID if the name is not known yet) and the fields `guid`, `readonly` and `force`:

```
level=INFO msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.pool.import target=tank guid=9843321266909843628 readonly=false force=true result=success
level=WARN msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.pool.import target=tank guid=9843321266909843628 readonly=false force=false result=refused reason=force_required
```

An imported pool is added to the cache file and imported again at boot (zpool's default).

| Status | Code | When |
|---|---|---|
| 400 | `invalid_guid` | Not a canonical GUID |
| 400 | `confirmation_required`, `confirmation_mismatch`, `bad_request` | As for the pool actions |
| 404 | `import_pool_not_found` | GUID not in the fresh scan (or zpool: "no such pool available") |
| 409 | `scan_required` | Preview without a recent scan |
| 409 | `action_in_progress` | Another scan or import runs, or an action on a pool with that name |
| 409 | `pool_name_conflict`, `force_required`, `force_not_needed`, `pool_not_importable` | See above |
| 503 | `zfs_unavailable` | zpool or the kernel module missing |

### Known risk: mountpoints of foreign pools

A pool from another system carries its own `mountpoint` properties. Importing it mounts its datasets there, which can **collide with local paths**: a dataset with `mountpoint=/var` or `/home` would be mounted over the local directory (ZFS on Linux mounts over non-empty directories). hamstor does not check this yet; a later step could import with `-N` (no mounts) or an altroot (`-R`) and show the mountpoints first. Until then: import foreign pools read-only or check their mountpoints from the console. Open item in [REQUIREMENTS.md](https://github.com/hamstor-nas/hamstor/blob/main/docs/REQUIREMENTS.md).

## Pool creation

"Create pool" on the pools page opens a dialog with two steps: the form (name, layout, disks, advanced options) and the preview (disks, warnings, the exact command) with the **typed** confirmation. One pool gets one vdev group; log, cache, spare, special and dRAID are future extensions.

| Layout (`layout`) | Disks | Command | Redundancy |
|---|---|---|---|
| `stripe` | 1 or more | `... <pool> <disk>...` | none; the UI shows a red warning |
| `mirror` | 2 or more | `... <pool> mirror <disk>...` | all disks but one may fail |
| `raidz1`, `raidz2`, `raidz3` | 3, 4, 5 or more | `... <pool> raidz1 <disk>...` | 1, 2 or 3 disks may fail |

### Options

| Setting | Default | Advanced option |
|---|---|---|
| `ashift` | `12` (not auto-detected) | `12` or `13` |
| `autotrim` | `on` or `off`, see below | `on` or `off` |
| `compatibility` | not set | a file in `/usr/share/zfs/compatibility.d` |
| `compression` | `lz4` | `lz4`, `zstd` or `off` |
| mountpoint (`-m`) | `/<pool>` | a path, see below |
| `acltype`, `xattr`, `dnodesize`, `atime` | `posixacl`, `sa`, `auto`, `off` | |
| `normalization`, `dedup`, `encryption` | not set | |

`zfs get xattr` shows `on` for such a pool, not `sa`. This is no error: OpenZFS displays `xattr=sa` as `on` (verified on OpenZFS 2.3.9: a dataset created with `-o xattr=sa` shows `on`).

```
/usr/sbin/zpool create -o ashift=12 -o autotrim=off -O compression=lz4 -O acltype=posixacl -O xattr=sa -O dnodesize=auto -O atime=off -m /tank tank mirror /dev/disk/by-id/wwn-... /dev/disk/by-id/wwn-...
```

- **Autotrim** is `on` only if **all** selected disks are clearly SSD or NVMe and none is connected via USB. Otherwise it is `off` and the reason is shown (`usb`, `hdd`, `unknown`). "Clearly" means: NVMe, or the drive classification says SSD (see [`DRIVES.md`](DRIVES.md)) **and** the kernel reports a non-rotating disk that is no memory card. S.M.A.R.T. data is taken from the cache only; smartctl is not run for this. The user can override the value.
- **Compatibility:** the names are read from the directory for every request, and only a name found there is accepted. `zpool create` fails, after it has partitioned the disks, if a set leaves out a feature that an option needs. So hamstor reads the sets and refuses those without `large_dnode` (needed by `dnodesize=auto`), or without `lz4_compress` or `zstd_compress` for that compression (`compatibility_feature`; greyed out in the UI). This rules out e.g. `grub2` and `compat-2021`.

### Safety rules

- The client names disks by the opaque `id` from the candidates list. **A path or kernel name from the client is never accepted.** The server takes the `/dev/disk/by-id` path from its own list; a disk without one is refused.
- **`-f` is never passed.** ZFS itself refuses disks in use.
- **The disks are checked twice:** for the preview, and again under the lock right before the command. A disk is refused for the reasons in [Candidates for the new disk](#candidates-for-the-new-disk) (system disk, swap, mounted, in a pool, any label, signature, partition or partition table, ...); if the disks cannot be read, nothing is created.
- **Disks with old data** are listed, disabled, with the reason. "Wipe…" next to such a disk opens the dialog described in [DRIVES.md](DRIVES.md#wiping-a-drive); afterwards the disk can be selected, and the other selections stay. Creating a pool never wipes a disk by itself.
- **USB disks** are marked and need an extra checkbox (`usb_confirmed`).
- **Name:** a letter, then letters, digits, `_`, `-`, `.`, `:`; at most 64 characters; not `log`, `cache`, `special`, `dedup`, nothing starting with `mirror`, `raidz`, `draid`, `spare` or `c` and a digit (ZFS reserves these prefixes); not the name of an imported pool.
- **Mountpoint:** an absolute path of letters, digits and `_ . : @ + -`, at most 255 characters, without `..`. Not `/`, `/home`, `/mnt`, `/media` or `/opt` themselves (subdirectories are fine), and not at or below `/boot`, `/etc`, `/usr`, `/var`, `/proc`, `/sys`, `/dev`, `/run`, `/root`, `/bin`, `/sbin`, `/lib*` or `/tmp`. The default is checked too: a pool named `home` needs another mountpoint. Links in the path are resolved and the result is checked again. The directory must not exist or be empty, and nothing may be mounted there (zpool would mount over it).
- **Locks:** the pool name, and the disks together with replace, so that two actions cannot pick the same disk.

**Warnings** (only `sizes_refused` also blocks the creation):

| Warning | When |
|---|---|
| `no_redundancy` | Stripe |
| `sizes_differ` | Stripe: the smallest disk has less than 95 % of the largest |
| `sizes_refused` | Mirror and RAID-Z: the disks differ by more than 16 MiB. **OpenZFS then asks for `-f`**, which hamstor never uses. "Create pool" is disabled, and the server refuses the request before it runs zpool (`409 sizes_differ`). The warning names the smallest and the largest disk with their sizes and the difference. Decided for 0.1: this stays impossible in the UI. Seen with 2.3.9. |
| `sector_sizes_differ` | Different logical sector sizes |

### API

`GET /api/pools/create/candidates`:

```json
{"disks": [{"id": "3c05e2df4e48476d", "device": "sdf", "model": "EXAMPLE SSD", "size": 2000398934016, "type": "ssd", "usb": false,
            "logical_sector": 512, "available": true, "autotrim": true},
           {"id": "571c134d633ebaea", "device": "sdg", "model": "EXAMPLE HDD", "size": 4000787030016, "type": "hdd", "usb": false,
            "logical_sector": 512, "available": false, "reason": "has_signature", "detail": "ext4", "autotrim": false, "autotrim_reason": "hdd"}],
 "layouts": [{"name": "stripe", "min_disks": 1}],
 "compatibility": [{"name": "openzfs-2.1-linux", "missing": []}]}
```

Serial numbers and by-id names are not part of the answer; only the command in the preview contains the by-id paths, because it is the exact command.

`POST /api/pools`:

```json
{"name": "tank", "layout": "mirror", "devices": ["3c05e2df4e48476d", "..."],
 "options": {"ashift": 12, "compression": "lz4", "autotrim": "", "mountpoint": "", "compatibility": ""},
 "usb_confirmed": false, "dry_run": true}
```

Empty or missing options mean the default. With `dry_run` the answer is the preview (`command`, `devices`, `options` with the defaults filled in, `autotrim_reason`, `warnings`); zpool is not run and nothing is audited. To create the pool, send `"confirm": true, "confirm_name": "tank"` instead; the UI sends the options of the preview, so that the command is the one that was shown. The answer is like that of the other actions, plus `warning` if zpool printed something.

| Status | Code | When |
|---|---|---|
| 400 | `invalid_pool_name`, `invalid_layout`, `not_enough_disks`, `duplicate_device`, `invalid_option`, `invalid_mountpoint`, `unknown_compatibility`, `compatibility_feature`, `usb_not_confirmed` | See above |
| 400 | `confirmation_required`, `confirmation_mismatch`, `bad_request` | As for the pool actions |
| 404 | `device_not_found` | Unknown disk `id` |
| 409 | `device_not_eligible` | `message` is the reason code, `device` the kernel name |
| 409 | `pool_name_conflict`, `mountpoint_not_empty`, `mountpoint_in_use`, `action_in_progress` | See above |
| 409 | `sizes_differ` | Mirror or RAID-Z with disks that differ by more than 16 MiB |
| 409 | `device_in_use`, `device_not_clean` | zpool refused |
| 500 | `device_list_failed`, `zfs_command_failed`, `zfs_action_failed` | Disks or pools could not be read; any other zpool error |
| 503 | `zfs_unavailable` | zpool or the kernel module missing |
| 504 | `zfs_action_timeout` | zpool did not end within 120 seconds; name and disks stay locked until it ends |

### After the command

- The pool and drive data are read again at once, so the pools page and the dashboard show the new pool without waiting for the next poll.
- **Created, but not mounted:** zpool exits with an error if it cannot mount the new pool. hamstor then looks whether the pool exists, and reports success with zpool's message as `warning`.
- **A refused creation leaves the disks untouched.** hamstor refuses a mountpoint, a compatibility set, a disk or different disk sizes before it runs zpool.
- **Failure after partitioning:** zpool partitions the disks before its last checks. After `zfs_action_failed` or a timeout the disks may have partitions and are no longer available; wipe them with "Wipe…". hamstor checks the known causes (mountpoint, compatibility set) beforehand.

Every attempt with a valid pool name gets one audit entry with the layout, the kernel names of the disks and every option (`unset` for what is not set), but no by-id names or serial numbers:

```
level=INFO msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.pool.create target=tank layout=mirror devices=sdf,sdg ashift=12 autotrim=off compatibility=unset compression=lz4 acltype=posixacl xattr=sa dnodesize=auto atime=off mountpoint=/tank result=success
```

## Datasets

The "Datasets" page shows the file systems and volumes of all pools as a tree and creates, changes and destroys **file systems**. Volumes (zvols) are only shown. For snapshots, see [Snapshots](#snapshots).

### Reading

Two commands with fixed arguments, on the same terms as [Commands](#commands):

| Command | Purpose |
|---|---|
| `/usr/sbin/zfs get -j -p -t filesystem,volume used,available,…` | The values of the list and the properties below, with their source, for all datasets |
| `/usr/sbin/zfs list -j -p -t snapshot -o name,used,…` | The [snapshots](#snapshots) |

- A dataset in a request is looked up in this output; its name is not passed to zfs for reading.
- If only the snapshots cannot be read, the list stays and their number is unknown. If the datasets cannot be read, the last good list is shown, marked as stale; no action is ever based on it.
- The live event `datasets` carries the same JSON as `GET /api/datasets`. It is read every 10 seconds (or `zfs.poll_interval_seconds`, if that is longer), only while a browser is connected, and right after an action. It is sent only when something changed.

### Properties

Nothing else is shown or accepted. "Inherit" removes the dataset's own value.

| Property | Accepted values | Inherit |
|---|---|---|
| `mountpoint` | a path (rules as for a [new pool](#options)) or `none` | yes |
| `canmount` | `on`, `off`, `noauto` | no |
| `compression` | `lz4`, `zstd`, `off` | yes |
| `recordsize` | `4K`, `8K`, … `1M` (powers of two) | yes |
| `atime`, `readonly` | `on`, `off` | yes |
| `acltype` | `posix`, `off` | yes |
| `xattr` | `sa`, `dir`, `off` | yes |
| `dnodesize` | `auto`, `legacy` | yes |
| `quota`, `reservation`, `refquota`, `refreservation` | `none` or a whole number with the unit `K`, `M`, `G`, `T` or `P`, e.g. `500M` | no |
| `sync`, `copies`, `encryption`, `keystatus` | shown only | |

- Sizes are converted to bytes by the server. The unit is required, because `500` would mean 500 bytes.
- zfs shows `xattr=sa` as `on`, so the page does, too. The form has it as `sa`.
- A value that hamstor does not offer (e.g. `recordsize=16M` or `compression=gzip`, set from the console) is shown and stays unless it is changed itself; changing another property does not touch it.
- Every compression value is shown exactly as zfs returns it, e.g. `zstd-3`, `zstd-fast-10` or `lzjb`. Only `on` gets an addition: "on (lz4)" if the pool has the feature `lz4_compress` enabled or active. If the feature is disabled or its state is not known at the moment, the page shows plain `on`.
- The source is "set here", "inherited from …", "default", "received" or "mount option". zfs reports the mountpoint as "default" if no dataset above has one of its own.

### API

| Endpoint | Purpose |
|---|---|
| `GET /api/datasets` | All datasets |
| `GET /api/datasets/{name}` | One dataset with its properties and their source, e.g. `/api/datasets/tank/docs` |
| `POST /api/datasets/create` | `{"parent":"tank","name":"docs","properties":{"compression":"zstd","quota":"10G"},"confirm":true}` |
| `POST /api/datasets/set` | `{"dataset":"tank/docs","properties":{"quota":"none","atime":"inherit"},"confirm":true}` |
| `POST /api/datasets/destroy` | `{"dataset":"tank/docs","confirm":true,"confirm_name":"tank/docs"}` |

With `"dry_run":true` instead of the confirmation, the answer is a preview: the exact commands, the warnings and the number of datasets below that inherit a change. Nothing runs and nothing is audited.

- **Create** runs one `zfs create -o property=value … <name>`, never with `-p`. A new file system is also created if it cannot be mounted (e.g. below a read-only one); this is reported as success with the message of zfs as `warning`.
- **Set** runs one `zfs set` or `zfs inherit` per property. It stops at the first error; `property` in the answer names the property and `applied` those already changed. A reservation that gets smaller is set before the quota; mountpoint and read-only come last.
- **Destroy** runs `zfs destroy <name>`, never with `-r`, `-R` or `-f`.

### Safety rules

- **Names:** components of the letters a–z and A–Z, digits and `_ - . :`, none of them empty, `.` or `..`, at most 255 characters in total. Existing datasets with a space in the name are shown, but not changed.
- All checks run for the preview and again under the lock of the pool, on data read just then. Pool actions and dataset actions share this lock. A command may take 60 seconds; after that the answer is `504 zfs_action_timeout`, and the pool stays locked until the command ends.
- The pool must be writable and not suspended, the parent a file system whose key is loaded.
- **Mountpoint:** for a new or moved file system, the directory must not exist or be empty, nothing else may be mounted there, and it must be outside the system directories. This also applies to an inherited mountpoint.
- **The running system:** `mountpoint`, `canmount` and `readonly` cannot be changed for a dataset if it or one below it holds `/`, `/boot`, `/usr`, `/var`, `/etc/hamstor` or `/var/lib/hamstor`, and such a dataset cannot be destroyed. If that cannot be determined, the action is refused (see [Protected pools](#protected-pools)).
- The preview explains the effect of a new mountpoint, `mountpoint=none`, `canmount` and `readonly=on`. After `canmount=on`, zfs does not mount the file system by itself; mounting is not part of hamstor yet (use `zfs mount` or restart).
- A quota below the used space is refused, as zfs does.

Refused by destroy:

| Code | Case |
|---|---|
| `dataset_is_pool_root` | The root dataset of a pool |
| `dataset_has_children` | There are datasets below it; the message names up to five |
| `dataset_has_snapshots` | It has snapshots; the message names up to five. The dialog leads to the list, where they can be destroyed one by one |
| `dataset_shared` | It has a network share; the message names it. Delete the share first. The same holds for changing its mountpoint and for `canmount` `off` or `noauto` (see [SHARES.md](SHARES.md#datasets-that-are-shared)) |
| `shares_unknown` | The list of shares cannot be read |
| `dataset_protected` | It holds a part of the running system |
| `protection_unknown` | That could not be determined |
| `volume_not_supported` | It is a volume |
| `pool_read_only`, `pool_suspended` | The pool cannot be written to |
| `dataset_busy` | zfs reports that a program still uses it |
| `confirmation_mismatch` | The typed name is not the full name of the dataset |

Further codes: `invalid_dataset_name`, `dataset_not_found`, `parent_not_found`, `dataset_exists`, `invalid_property`, `invalid_property_value`, `invalid_mountpoint`, `mountpoint_not_empty`, `mountpoint_in_use`, `no_changes`, `quota_below_used`, `no_space`, `key_not_loaded`, `action_in_progress`.

### Audit

The actions are `zfs.dataset.create`, `zfs.dataset.set`, `zfs.dataset.inherit` and `zfs.dataset.destroy`. Every command gets one entry, and so does a request that is refused before the first command. Values that failed their check are not logged.

```
level=INFO msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.dataset.set target=tank/docs quota=10737418240 old_quota=none result=success
level=WARN msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.dataset.destroy target=tank/docs result=refused reason="dataset_has_snapshots: tank/docs@s1"
```

## Snapshots

The "Snapshots" page lists the snapshots of all datasets; the detail page of a dataset has a section with its own. hamstor creates and destroys single snapshots of **file systems** and rolls a file system back to its **newest** snapshot. Snapshots of volumes are only shown, and so are holds and clones.

### Reading

`/usr/sbin/zfs list -j -p -t snapshot -o name,used,referenced,creation,userrefs,clones,org.hamstor:auto,org.hamstor:auto-classes`, in the same reading as the [datasets](#reading).

- Snapshots are ordered by `createtxg`, the transaction they were created in, never by name or time: the clock can be set back. Only the page for several pools orders by creation time, because the transactions of two pools cannot be compared.
- The live event `datasets` carries the number of snapshots and a `snapshot_rev` per dataset. An open page loads `GET /api/snapshots` again when the revision changes, e.g. after `zfs hold` on the console.
- `automatic`, `classes` and `policy` (the ID) tell which snapshots a [policy](#automatic-snapshots) made. They are only set if the [marks](#names-and-marks) are right.
- If the snapshots cannot be read, the last list stays greyed out and has no actions.
- Reading takes longer with many snapshots: about one second for 2900 of them on the Claude development VM, every 10 seconds while a browser is connected.

### API

| Endpoint | Runs |
|---|---|
| `GET /api/snapshots`, `GET /api/snapshots?dataset=tank/docs` | nothing else than the reading above; the name is only compared with the list |
| `POST /api/snapshots/create` with `{"dataset":"tank/docs","name":"before-update","confirm":true}` | `zfs snapshot tank/docs@before-update` |
| `POST /api/snapshots/destroy` with `{"snapshot":"tank/docs@old","confirm":true,"confirm_name":"tank/docs@old"}` | `zfs destroy tank/docs@old` |
| `POST /api/snapshots/rollback` with the same fields | `zfs rollback tank/docs@old` |

With `"dry_run":true` instead of the confirmation, the answer is a preview with the command and, for an existing snapshot, its creation time. If a dry run of `create` has no name, the server suggests one: `manual-YYYYMMDD-HHMMSS` in its local time.

**No options are ever passed to these commands,** in particular no `-r`, `-R`, `-f` or `-d`. A snapshot covers only the one file system, not those below it, and a rollback changes only that one.

### Safety rules

- **Names:** letters a–z and A–Z, digits and `_ - . :`, not starting with `-`, at most 255 characters including the dataset. This also keeps out the syntax with which `zfs destroy` takes several snapshots (`a@b,c`, `a@b%c`). Existing snapshots with other names are shown, but not changed. Names that start with `hamstor-auto-` are kept for automatic snapshots and refused for manual ones.
- The checks, the lock of the pool and the audit log are the same as for [datasets](#safety-rules-1). A command may take 15 seconds; after that the answer is `504 zfs_action_timeout`, and the pool stays locked until the command ends.
- **Rollback** discards everything that was written since the snapshot, including new files, and cannot be undone. Open programs keep running, but may have to be restarted, and so may shares.
- Whether a snapshot is the newest is checked again under the lock, right before the command. Should another one appear even after that, zfs itself refuses, because it does not get `-r`. After a refusal, the dialog loads the list again and cannot be confirmed a second time.

| Code | Case |
|---|---|
| `snapshot_not_newest` | Rollback: there are newer snapshots; the message names up to five |
| `newer_bookmarks` | Rollback: zfs reports a newer bookmark (or snapshot). Bookmarks are not listed, so only the command itself finds this; nothing is changed |
| `dataset_protected`, `protection_unknown` | Rollback: the file system holds `/`, `/boot`, `/usr`, `/var`, `/etc/hamstor` or `/var/lib/hamstor`, or that could not be determined |
| `snapshot_has_holds` | Destroy: somebody protected it with `zfs hold`. `zfs holds` shows the tags, `zfs release` removes them |
| `snapshot_has_clones` | Destroy: datasets were made from it; the message names up to five |
| `snapshot_exists`, `snapshot_not_found`, `dataset_not_found` | The name is taken, or nothing has it |
| `volume_not_supported`, `pool_read_only`, `pool_suspended` | As for datasets |
| `snapshot_name_reserved` | Create: the name starts with `hamstor-auto-` |
| `invalid_snapshot_name`, `confirmation_mismatch` | The name is not possible; the typed name is not the full one (`dataset@name`) |

### Audit

The actions are `zfs.snapshot.create`, `zfs.snapshot.destroy` and `zfs.snapshot.rollback`; the target is the full name of the snapshot.

```
level=INFO msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.snapshot.create target=tank/docs@before-update result=success
level=WARN msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.snapshot.rollback target=tank/docs@old result=refused reason="snapshot_not_newest: tank/docs@before-update"
```

## Automatic snapshots

A **policy** makes hamstor create snapshots of one file system at fixed times and delete the old ones it made. Policies are set on the detail page of the dataset, in the section "Automatic snapshots". The scheduler is part of the service: there is no cron job, and no browser has to be open.

A policy is for exactly one file system, **not for those below it**; each of them needs its own. Volumes cannot have one.

### When

For each interval (class), the policy says how many snapshots to keep, from 0 (off) to 999. An active policy needs at least one above 0.

| Class | Created (local time of the server) |
|---|---|
| `hourly` | At every full hour |
| `daily` | At 00:00 |
| `weekly` | On Mondays at 00:00 |
| `monthly` | On the 1st at 00:00 |

- If several classes are due at once, there is **one** snapshot for all of them.
- A class that is switched on starts with its next time, not at once. If hamstor is restarted before that, the class counts as missed and gets its first snapshot at the start (see the next point).
- **Missed times:** if the service was stopped, the clock jumped or a snapshot was not possible, hamstor creates one snapshot for everything that was missed, never a series. It checks this at its start and at every full hour.
- **Change of the clocks:** an hour that does not exist is left out; the hour that comes twice in autumn gets two hourly snapshots. Where midnight does not exist, the daily snapshot is made at the first moment of the day.

**At the start and after switching on.** The rule behind the points above: a class is due when its current period (the hour since the full hour, the day since 00:00, the week since Monday 00:00, the month since the 1st) has no automatic snapshot of this policy yet. hamstor checks this right at its start and then at every full hour.

- Switching on a policy (a new one, one that was off, or a class raised from 0) counts the current period of each of its classes as done. Example: hourly snapshots switched on at 10:20 give the first one at 11:00, not at once; a daily class starts at the next 00:00.
- At the start, hamstor creates **one** snapshot right away for all classes that are due, and no series for the periods that were missed. Example: hamstor was stopped from 08:30 to 10:20. At 10:20 it creates one snapshot for the current hour (and for the day, week or month if their period has none yet); the one for 09:00 is not made up, and the next hourly one follows at 11:00.
- That is why a restart between switching on and the first full hour gives a snapshot at the start: switched on at 10:20 and restarted at 10:40, a new policy gets one snapshot at 10:40 for all its classes.
- If the pool is not imported yet at the start, hamstor tries again every 15 seconds for up to 10 minutes (see [When no snapshot is created](#when-no-snapshot-is-created)).

### Names and marks

Automatic snapshots are named `hamstor-auto-<class>-YYYYMMDD-HHMMSS`, with the highest of their classes and the time they were created. Should that name be taken (e.g. because the clock was set back), the next free second is used. Two ZFS user properties are set together with the snapshot:

| Property | Value |
|---|---|
| `org.hamstor:auto` | ID of the policy |
| `org.hamstor:auto-classes` | All classes the snapshot stands for, e.g. `daily,hourly` |

```
zfs snapshot -o org.hamstor:auto=<id> -o org.hamstor:auto-classes=daily,hourly tank/docs@hamstor-auto-daily-20261214-000000
```

A snapshot counts as automatic only if its name has the prefix **and** `org.hamstor:auto` is set on the snapshot itself (source `local`). A property that is inherited from the dataset or came with `zfs receive` does not count.

### What is deleted

After each creation, at every full hour and when a policy is saved, hamstor deletes what is no longer to be kept. For each class it keeps the newest snapshots that carry this class, as many as the policy says; a snapshot is deleted only if **none** of its classes wants to keep it. So setting a class to 0 also gives up its snapshots. If saving a policy would delete snapshots, the page lists them first and asks.

Only snapshots that meet **all** of these conditions are ever deleted:

- They are automatic as described above, with classes that hamstor knows.
- They belong to this dataset, and their ID is that of **its current policy**.

Everything else is never touched: manual snapshots, look-alikes, snapshots of a removed policy (unless you let the new one [take them over](#taking-over-and-deleting-unmanaged-snapshots)), and those a clone took over with `zfs promote`.

The command is always `zfs destroy <dataset>@<name>` for one snapshot, never with `-r`, `-R`, `-f` or `-d`. At most 50 are deleted in one go; then other actions on the pool get their turn before it continues.

Snapshots with **holds or clones** stay and are shown on the page of the dataset. They are deleted at the next full hour after the hold or clone is gone.

To keep an automatic snapshot for good, protect it with `zfs hold`, or turn it into a manual one with `zfs inherit org.hamstor:auto <dataset>@<name>`.

### Switching off and removing

**Neither ever deletes a snapshot.** While a policy is off, its snapshots stay as they are; when it is switched on again, it manages them again. After removing it they stay, also if the dataset gets a new policy, because that has a new ID. Snapshots without an active policy have the dashed badge "Automatic, no active policy"; the filter "Kind" on the snapshots page can show only these. They can be destroyed like any other snapshot, or be dealt with together as described next; on the snapshots page, the badge leads there.

If the dataset of a policy was destroyed or renamed, or is no longer a file system, the policy stays and is shown as "Dataset missing". Nothing is done for it until a file system with this name exists again. After renaming a dataset, create a new policy for the new name and remove the old one; the new one can take the old snapshots over.

### Taking over and deleting unmanaged snapshots

An automatic snapshot is *unmanaged* if it has the ID of another policy than the current one of its dataset, or if the dataset has none. Nothing ever happens to it by itself. If there are any, the section "Automatic snapshots" on the page of the dataset says how many and offers two actions.

Never included are manual snapshots, look-alikes without the property, snapshots with an inherited or received property, those of other datasets, and those of the current policy, also while that is switched off.

**Take over** gives them the ID of the current policy, which has to be switched on:

```
zfs set org.hamstor:auto=<id of the policy> <dataset>@<name>
```

- From then on the policy counts them and deletes them by its numbers, as if it had made them. The dialog lists what it would delete right away; this list has to be confirmed. The scheduler deletes them a moment later.
- A snapshot without valid classes in `org.hamstor:auto-classes` cannot be taken over, because nobody could say how long to keep it. The dialog lists these.
- If the policy has changed since the list was made, or if more would be deleted than it shows, nothing is done. If one of the snapshots cannot be taken over after all, the policy deletes fewer, never others.

**Delete** destroys a selection of them. All are selected at first, except for those with holds or clones, which cannot be destroyed. The name of the dataset has to be typed.

Both run one command per snapshot, never with `-r`, `-R`, `-f` or `-d`. Everything is read and checked again under the lock of the pool; what does not fit any more is skipped, and the dialog says why. After 5 errors, or if a command hangs, the rest is left alone. 300 snapshots took about 4 seconds on the Claude development VM; the pool is locked meanwhile.

### When no snapshot is created

| Reason | Code |
|---|---|
| The pool is neither `ONLINE` nor `DEGRADED` | `pool_not_online` |
| The pool is imported read-only | `pool_read_only` |
| Less than 5 % of the pool is free. Old snapshots are still deleted | `low_space` |
| The pool is not imported, ZFS is not available, or another action runs on the pool. hamstor tries again every 15 seconds and gives up after 10 minutes | `pool_not_found`, `zfs_unavailable`, `action_in_progress` |
| The datasets could not be read, or `zfs` reported an error | `zfs_command_failed`, or the codes of the snapshot actions |

Free space is what `zpool list` shows. ZFS keeps a reserve of its own; on pools below about 3 GB it is larger than 5 %, so there `zfs` itself refuses first (`no_space`).

The state of the pool, the free space and the snapshots are read again under the lock of the pool right before. The next try follows **at every full hour**, with one snapshot for everything that was missed. A problem raises an alert, see [`NOTIFICATIONS.md`](NOTIFICATIONS.md).

### API

| Endpoint | Purpose |
|---|---|
| `GET /api/snapshot-policies` | All policies with the next time per class, the last run, snapshots that cannot be deleted (`blocked`) and `orphaned`; also the live event `snapshot_policies` |
| `GET /api/snapshot-policies/{dataset}` | One policy; `404 policy_not_found` |
| `PUT /api/snapshot-policies/{dataset}` | Creates or changes it |
| `DELETE /api/snapshot-policies/{dataset}` | Removes it |

```json
{"enabled": true, "keep": {"hourly": 24, "daily": 7, "weekly": 4, "monthly": 12}}
```

All four classes have to be given. With `"dry_run": true`, nothing is saved and the answer lists the snapshots that would be deleted right now (`delete`) and those that cannot be (`blocked`). If there are any to delete, saving needs `"confirm": true`, otherwise the answer is `400 confirmation_required`.

| Code | Case |
|---|---|
| `invalid_keep_count` | Not a number from 0 to 999, or missing; `property` names the class |
| `unknown_snapshot_class` | There is no such class |
| `policy_without_class` | Switched on with 0 for every class |
| `policy_save_failed` | The file could not be written; nothing was changed |
| `dataset_not_found`, `volume_not_supported`, `invalid_dataset_name` | As for datasets |

Unmanaged snapshots:

| Endpoint | Body |
|---|---|
| `POST /api/snapshots/adopt` | `{"dataset", "dry_run": true}` for the preview (`policy`, `adopt`, `refused`, `delete`, `blocked`, `commands`); then `{"dataset", "snapshots", "policy", "delete", "confirm": true}` with `adopt`, `policy` and `delete` from it |
| `POST /api/snapshots/destroy-unmanaged` | `{"dataset", "dry_run": true}` for the list; then `{"dataset", "snapshots", "confirm": true, "confirm_name": "<dataset>"}` |

The answer has `result` (`success`, or `partly` if not all are done), `done`, and with a `code` for each snapshot `skipped` and `failed`.

| Code | Case |
|---|---|
| `policy_not_found`, `policy_disabled` | Take over: the dataset has no policy, or it is switched off |
| `policy_changed` | The policy is not the one of the preview any more; also per snapshot, if it changed meanwhile |
| `preview_outdated` | More would be deleted than `delete` lists |
| `no_snapshots_selected`, `invalid_snapshot_name` | The list is empty, or has a name that is invalid, double or of another dataset |
| `snapshot_classes_invalid`, `snapshot_not_unmanaged`, `snapshot_not_attempted` | Per snapshot: no valid classes; manual or of the current policy; not tried after several errors |

Per snapshot there are also the codes of destroying a single one, e.g. `snapshot_has_holds`.

### Files

Both are in the state directory `/var/lib/hamstor`, with mode 0600. A file that cannot be read is renamed to `<name>.invalid` and logged as an error.

| File | Content |
|---|---|
| `snapshot-policies.json` | The policies. Without it there are none, and all snapshots stay |
| `snapshot-policies-state.json` | The last run of each policy and what it has already done |

### Audit

Changes by a user are `zfs.snapshot.policy.set` (with old and new value) and `zfs.snapshot.policy.delete`. What the scheduler does is recorded for the user `system`:

```
level=INFO msg=audit log_type=audit user=system source_ip="" action=zfs.snapshot.auto.create target=tank/docs@hamstor-auto-daily-20261214-000000 actor=scheduler classes=daily,hourly result=success
level=INFO msg=audit log_type=audit user=system source_ip="" action=zfs.snapshot.auto.destroy target=tank/docs@hamstor-auto-hourly-20261213-000000 actor=scheduler classes=hourly result=success
level=WARN msg=audit log_type=audit user=system source_ip="" action=zfs.snapshot.auto.create target=tank/docs actor=scheduler classes=hourly result=refused reason="low_space: 4"
level=INFO msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.snapshot.policy.set target=tank/docs result=success old_enabled=none old_keep=none new_enabled=true new_keep=hourly:24,daily:7,weekly:4,monthly:12
level=INFO msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.snapshot.adopt target=tank/docs@hamstor-auto-daily-20261214-000000 result=success old_value=0b8a1b14ef60e82e new_value=61c1feadf61808fd
level=INFO msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=zfs.snapshot.adopt target=tank/docs done=5 skipped=0 failed=0 result=success
```

A problem that lasts is recorded once, not at every try; a `zfs` command that ran and failed is recorded every time.

## Live updates

Live data reaches the browser via **Server-Sent Events** on `GET /api/events`:

- While at least one browser is connected, hamstor reads the pool state every `zfs.poll_interval_seconds` (default 5, allowed 2–300, see [`CONFIG.md`](CONFIG.md)). With no browser connected, only the notification check reads the state, every 60 seconds (see [`NOTIFICATIONS.md`](NOTIFICATIONS.md)).
- An event `pools` with the same JSON as `GET /api/pools` (plus the vdev trees) is sent when the stream opens and then **only when the state changed**.
- A comment line is sent every 15 seconds as keep-alive.
- **At most 16 streams** at the same time (constant `events.MaxClients`); more get `503` with `{"error":"too_many_streams"}`. One browser tab holds one stream.
- The session is checked before every event and keep-alive, **without extending it**: an open tab does not keep a session alive. When the session ends (logout, idle timeout, removed from the admin group), the stream sends `event: session_ended` and closes; the UI returns to the login page.
- A client that cannot keep up is disconnected and reconnects. Streams end when hamstor shuts down.
- The browser reconnects automatically after network errors (`retry: 3000`); meanwhile the UI shows "Live connection lost".

## UI

- **Dashboard:** one row per pool with state (icon and text), capacity bar (green; yellow from 80 %, red from 90 %, with an icon above the thresholds), used/size, the last scrub, error counters if there are any, and the root pool badge (see [`DASHBOARD.md`](DASHBOARD.md)).
- **Pools:** table with name, health, size, used, free, fragmentation, scrub status and root pool badge. Columns are sortable; a search field filters by name and a select by health. A click on a row opens the detail page.
- **Pool detail:** properties, scrub/resilver progress with rate and time left, the data error line, the action buttons and the vdev tree per class with state and read/write/checksum error counters. Below the maintenance buttons, "Export pool" opens the typed dialog (explanation, command, text field for the name); for a protected pool the button is disabled with the reason. A read-only pool shows the note that read-only can only be changed by exporting and importing again.
- **Devices:** every device in the vdev table has a menu ("⋮") with "Take offline", "Bring online" and "Replace…"; items that do not fit are disabled with the reason. The replace dialog shows the old device with model, size and serial number, the disks, the command and the name field.
- **Read-only badge:** a lock icon with "Read-only" next to the pool name in the list, on the detail page and on the dashboard.
- **Import:** "Import pool" on the pools page opens a dialog with a "Scan" button, the searched directories (with errors), the pools found (name, state, GUID, notes such as "last used by another system", missing devices or a name conflict), the options "Import read-only" and, only when needed, "Force (-f)" with its warning, then a confirm step with the command (and the name field with force).
- **Datasets:** tree per pool with a pool filter and a search (datasets above a match stay visible, greyed out); see [Datasets](#datasets).
- **Snapshots:** table with name, creation time, used, referenced, holds and clones, newest first, with a filter by pool and dataset and a search; the same table is on the detail page of a dataset, and the number of snapshots in the dataset list leads there. "Roll back" is only offered for the newest snapshot; where "Destroy" is not possible, the row says why. Above 200 rows, the rest is shown on request. See [Snapshots](#snapshots).
- **Automatic snapshots:** the section on the detail page of a file system has the switch, the four numbers with the next time, the last run and what cannot be deleted. The snapshots page lists all policies, marks automatic snapshots with their classes, those without an active policy with a badge of their own, and can filter by manual, automatic, and automatic without an active policy; the dataset list marks datasets with an active policy, with a yellow outline if it has a problem. See [Automatic snapshots](#automatic-snapshots).
- **Create pool:** next to "Import pool" and in the empty list; see [Pool creation](#pool-creation).
- Sizes use binary units (KiB, MiB, GiB, TiB). Terms such as DEGRADED, fragmentation, scrub and resilver have a short tooltip.

## Test fixtures

Fixtures are in [`internal/zfs/testdata/`](https://github.com/hamstor-nas/hamstor/tree/main/internal/zfs/testdata); its README describes each file.

- **Real, captured unmodified** on the Debian 13 VM (`testdata/real/`): healthy mirror plus single-disk pool (`zpool list` and `zpool status`), finished scrub with data, degraded mirror with one disk offline, running scrub, running resilver, running `zpool replace` (`replacing-1` vdev).
- **Real, file-backed** from the Claude development VM: paused scrub, checksum errors repaired by a scrub, a FAULTED file vdev, a pool list with a read-only pool, `zpool list`/`status` with no pools, `zpool import` listings (healthy exported pool, pool with a missing device, pool last used by another system) and `findmnt --target` for the protected paths on ext4.
- **Datasets:** `zfs get` and `zfs list` from the owner's pool and, for a volume, encrypted file systems and snapshots with holds and clones, from the Claude development VM; see [`testdata/real/README.md`](https://github.com/hamstor-nas/hamstor/blob/main/internal/zfs/testdata/real/README.md).
- **Hand-made findmnt answers:** ZFS root, separate boot pool, `/var` dataset, `/var/lib/hamstor` on a data pool.
- **Hand-made:** data errors, raidz with log/cache/spare, UNAVAIL.

Points to verify against real output:

- ~~The shape of `properties` in `zpool list`~~: confirmed by the real output (`pools → <name> → properties → <property> → value`). `-o` together with `-j` works as well (checked on the Claude development VM with OpenZFS 2.3.9: the API showed the file-backed pools with sizes from `zpool list -j --json-int -p -o ...`).
- ~~The name of the data error counter~~: confirmed as `error_count` (integer) by the sample from the owner's test VM.
- ~~The format of `scan_stats` times~~: confirmed as Unix seconds by the sample of a finished scrub from the owner's test VM. A running scrub and a running resilver are confirmed as `SCRUB`/`RESILVER` with state `SCANNING` and `end_time` 0 (shown as no end time). A paused scrub is confirmed on the Claude development VM (OpenZFS 2.3.9): state `SCANNING` with non-zero `scrub_pause`, shown as "paused" (file-backed sample `real/status-scrub-paused.json`).
- **Progress compared with `zpool status`:** hamstor uses `issued / (to_examine − skipped)`. The owner compared the UI with the text output of `zpool status tank` during a running (throttled) scrub on the owner's test VM: **percentage and rate match**. The time left (`… to go`) was shown truncated to whole minutes ("4 min" for 00:04:38); it is now rounded and shown with seconds below 10 minutes ("4 min 38 s"). Repeat the comparison after changes to the formula.
- Where log, special, dedup, cache and spare vdevs appear (expected: own keys `logs`, `special`, `dedup`, `l2cache`, `spares`; vdevs with such a `class` under the root are sorted into their group as well).

## Manual test in a Debian VM

Do this in a test VM with ZFS installed (`apt install zfs-dkms zfsutils-linux` from `contrib`) and **only with file-backed test pools or spare virtual disks**, never with real pools. The commands below are run by hand to create test situations; the write actions of hamstor are tested from the UI.

```sh
# Test pools on files
sudo truncate -s 1G /var/tmp/d1 /var/tmp/d2 /var/tmp/d3
sudo zpool create testmirror mirror /var/tmp/d1 /var/tmp/d2
sudo zpool create testsingle /var/tmp/d3
sudo dd if=/dev/urandom of=/testmirror/fill bs=1M count=600   # data for a visible scrub

make build
sudo ./bin/hamstor --config-dir /tmp/hamstor-manual/config --state-dir /tmp/hamstor-manual/state
```

Log in (see [`AUTH.md`](AUTH.md)) and check:

| Step | Expected |
|---|---|
| Dashboard | Rows for `testmirror` and `testsingle`, ONLINE with a green icon, capacity bars |
| Pools page: sort by each column, search `single`, filter by health | Table reorders and filters |
| Click `testmirror` | Detail page with `mirror-0` and both files, error counters 0, "No known data errors" |
| `sudo zpool offline testmirror /var/tmp/d2` | Within `poll_interval_seconds`, without reload: DEGRADED with a yellow icon on dashboard, list and detail; `d2` OFFLINE in the vdev tree |
| `sudo zpool online testmirror /var/tmp/d2` | Back to ONLINE (a short resilver may show) |
| `sudo zpool scrub testmirror` | Scrub progress with percent, rate and time left on the detail page, then "finished" with time and 0 errors. While it runs, compare the percentage and time left with `zpool status testmirror` ("… done", "… to go") |
| Fill a pool above 80 % and 90 % (`dd` into it) | Capacity bar turns yellow, then red, with an icon |
| Root filesystem on ZFS (only if the VM boots from ZFS) | That pool shows the "Root pool" badge |
| Open five tabs, close them | Polling stops when the last tab is closed (no `zpool` processes, e.g. `pgrep zpool` while watching) |
| Stop hamstor while a tab is open, then start it again | "Live connection lost" hint, then the login page (a restart ends all sessions) |
| Logged in, wait for the idle timeout without clicking | The page returns to the login screen even though the stream is open |
| `sudo zpool export testmirror testsingle; sudo rmmod zfs` (no other pools in use), restart hamstor | One WARN `ZFS is not available ... reason=module_not_loaded`; the UI shows "ZFS not available" with the reason, no error |
| `sudo modprobe zfs; sudo zpool import -d /var/tmp testmirror` | Pools appear again without restarting hamstor |

Clean up: `sudo zpool destroy testmirror; sudo zpool destroy testsingle; sudo rm /var/tmp/d1 /var/tmp/d2 /var/tmp/d3`.

With `curl` (cookie jar from the login, see `AUTH.md`):

```sh
curl -k -b jar https://localhost:8443/api/pools
curl -k -b jar https://localhost:8443/api/pools/testmirror
curl -k -b jar https://localhost:8443/api/pools/mirror      # 400 invalid_pool_name (reserved)
curl -k -b jar https://localhost:8443/api/pools/nosuchpool  # 404 pool_not_found
curl -k -N -b jar https://localhost:8443/api/events         # stream; Ctrl-C to stop
```

Please send the real output of `zpool list -j --json-int -p -o name,size,allocated,free,fragmentation,capacity,health,readonly,feature@lz4_compress` and `zpool status -j --json-int -p` for the situations above (healthy, degraded, scrub running, resilver, with errors), so the fixtures can be replaced.
