# Dashboard

The dashboard is the start page. It shows at a glance whether the system is healthy. It is **read-only**: it has no actions; scrub, replace and the like stay on the pool pages with their confirmations.

## Overall status

One line at the top, with icon and text. Problems come from the active alerts (see [`NOTIFICATIONS.md`](NOTIFICATIONS.md)) and the pool states; there is no separate set of rules. "Everything is fine" also needs every source to be available.

| Status | When |
|---|---|
| Critical | a critical alert is active, or a pool is FAULTED, UNAVAIL, REMOVED or SUSPENDED |
| Warning | a warning is active, or a pool is DEGRADED or OFFLINE |
| Status incomplete (grey) | no problem is known, but something is not being monitored: ZFS is not available (not installed, or the kernel module is not loaded), `smartctl` is missing, S.M.A.R.T. data cannot be read from any drive, the alerts, the pool state or the drive list cannot be read, or the live connection is lost |
| Everything is fine | everything above is available, there are no active alerts, and all pools are ONLINE |

- A known problem always wins over "incomplete".
- "Status incomplete" names what is missing, with a link to the notice on the page. It is display only: it raises no alert and sends no mail.
- **No S.M.A.R.T. data:** there is at least one drive, and for every drive it is certain that it gives no data: no S.M.A.R.T. support, no data, or a read error (e.g. only virtual disks). The status links to the Drives page. A drive that is asleep or was not read yet is neutral: as long as there is one, the status does not become incomplete for this reason, neither at night nor right after the start.
- A single drive without S.M.A.R.T. data among others does not make the status incomplete; a drive that can no longer be read raises an alert.
- A pool state counts at once, while its alert is raised only after 30 seconds. So the line can say "Warning" while the list of alerts is still empty.
- Other problems count when their alert is raised: a drive that is too hot shows its state in the drive list at once, but changes the overall status after 10 minutes.

## Cards

1. **Active alerts:** critical ones first, then warnings, the oldest first within each, with the reason and the time since when. If the alerts cannot be loaded, the card says so, keeps showing the ones known from the live stream, and tries again every 10 seconds while the page is open.
2. **Pools:** state, used and total size with a bar, the last scrub or resilver with its result (errors, repaired data), and the read, write and checksum errors if there are any. Pools with problems come first. A row opens the pool.
3. **Drives:** name, model, size, type (USB marked), temperature, S.M.A.R.T. status and pool. Drives with a problem or an active alert come first. A sleeping drive is shown as "Asleep" without values and is not woken. A row opens the drive. Serial numbers are not shown here.
4. **System:** host name, hamstor version, uptime, load average (1, 5 and 15 minutes, with the number of CPUs) and memory. The ZFS cache (ARC) counts as used memory, as Linux reports it.

On a phone everything is in one column.

## Data

The values come from the live stream `GET /api/events` (events `pools`, `drives`, `alerts` and `system`) and from `GET /api/alerts/active`. Nothing is read for the dashboard while no browser is connected.

`GET /api/system` (login needed, read-only) returns the system values; the live event `system` has the same content and is read every 10 seconds. They come from `/proc`; no command is run.

| Field | Meaning |
|---|---|
| `hostname` | Host name; empty if it could not be read |
| `version` | Version of hamstor |
| `uptime_seconds` | Time since boot |
| `load` | Load average over 1, 5 and 15 minutes |
| `cpus` | Number of CPUs |
| `memory` | `total` and `used` in bytes; `used` is the total minus `MemAvailable` |

`uptime_seconds`, `load` and `memory` are `null` if they could not be read; the UI shows "–".

## Not yet included

The history charts (CPU load, memory, temperatures) from the requirements.
