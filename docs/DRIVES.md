# Drives and S.M.A.R.T.

The Drives module lists the physical drives, their S.M.A.R.T. health and the ZFS pools that use them. It can also [wipe a drive](#wiping-a-drive) that is not in use, so that it can be used for a new pool. It starts no self-tests and does not configure `smartd`. Reading never wakes up a sleeping drive; opening the wipe dialog does.

## Commands

hamstor runs these commands with an absolute path, a fixed argument list, no shell, `LC_ALL=C` and a timeout of 30 s per call (reading a failing drive can be slow):

| Command | Purpose |
|---|---|
| `/usr/bin/lsblk -J -b -o NAME,PATH,TYPE,SIZE,MODEL,SERIAL,ROTA,TRAN,FSTYPE,MOUNTPOINTS,PKNAME,PTTYPE,RO,LOG-SEC,LABEL,PARTTYPE,PARTUUID` | Drives, sizes in bytes, partitions and stacked devices (LUKS, LVM) |
| `/usr/sbin/smartctl --scan -j` | Device names and types as smartctl lists them (e.g. `sat`, `scsi`, `nvme`); SATA drives can be listed as `scsi`, see [Device type](#device-type) |
| `/usr/sbin/smartctl -a -j -n standby [-d TYPE] DEVICE` | All S.M.A.R.T. data of one drive as JSON; `-n standby` skips a drive in standby or sleep instead of waking it |

`DEVICE` and `TYPE` come only from the scan (validated: `/dev/` plus a kernel name, a simple type word); RAID controller types such as `megaraid,N` are skipped. A drive without a scan entry is queried by its lsblk path. An NVMe namespace (`nvme0n1`) is queried through its controller (`/dev/nvme0`) as the scan names it.

### Device type

`smartctl --scan` does not open the drives and can list SATA drives as `scsi` (seen on a machine with two SATA SSDs). With `-d scsi`, smartctl does not use SAT and reports a healthy SATA drive as one without S.M.A.R.T. support. Therefore:

- `-d TYPE` is passed only for types smartctl has to be told: `sat`, `nvme`, `usb…` and `snt…` (USB bridges). For `scsi` and everything else `-d` is left out, and smartctl detects the type itself.
- If the answer to a query **with** `-d` has no S.M.A.R.T. support, no data or is a read error, the drive is asked once more without `-d`, again with `-n standby`. If that fails (e.g. an unknown USB bridge), the first answer stands. A read error is also kept if the second answer is "no S.M.A.R.T. support", so that the warning does not disappear.
- A sleeping drive is never asked again, nor is a drive for which smartctl gave no answer at all (e.g. a timeout).

**Drives** are the top-level lsblk devices of type `disk`; `loop`, `ram`, `zram`, `nbd`, `sr` (optical), `fd` and `md` devices are not listed. Partitions, LUKS and LVM devices below a drive are walked recursively; lsblk's `pkname` is not used (for LVM it names `dm-N`, which matches no device name).

**Addressing:** the API addresses a drive by its kernel name (`sda`, `nvme0n1`). The name is checked against a pattern and only compared with the names from lsblk; nothing from a request reaches a command. Wiping uses another, opaque ID, see [Wiping a drive](#wiping-a-drive).

The same module also lists the disks that can replace a pool device (only lsblk, no smartctl); see [ZFS.md](ZFS.md#candidates-for-the-new-disk).

## Cache and load

- S.M.A.R.T. data of a drive is reused for `drives.smart_cache_seconds` (default 60, see [CONFIG.md](CONFIG.md)); the scan result too. lsblk runs on every request (it is cheap and reads no drive).
- At most **2 smartctl processes** run at once (constant `drives.MaxConcurrentSmartctl`), and concurrent requests share a running query of the same drive, so a page load never starts many smartctl processes.
- The live view (event `drives`) polls every `drives.smart_cache_seconds`, never faster than the cache.
- The detail page loads `GET /api/drives/{id}`, which is answered from the same cache.

## smartctl results

smartctl's exit status is a **bit mask**, not a success flag: for example 24 means "S.M.A.R.T. status failing" plus "attributes at threshold", with complete JSON. hamstor always parses the JSON and derives the state from it:

| State | When |
|---|---|
| `ok` | S.M.A.R.T. data was read; the health follows the rules below |
| `standby` | exit bit 1 set, a message about STANDBY or SLEEP and no data: the drive sleeps; no values are shown ("Asleep") |
| `unsupported` | the device says so: `smart_support.available` is false or a message such as "lacks SMART capability" (e.g. QEMU virtual disks) |
| `no_data` | valid JSON without anything to judge the health by, and the device does not say that it lacks S.M.A.R.T. (e.g. S.M.A.R.T. is disabled). Shown as "Unknown (no data)" |
| `error` | no JSON at all, the command line error bit, or "device open failed" without data (permission or read error) |

`no_data` and `error` have the health `unknown`, shown with the warning icon and a hint on the detail page: nobody watches these drives. They are never shown as healthy.

The exit status is shown on the detail page for reference.

## Health classification

The health is `ok`, `warning`, `critical` or `unknown` (no data: standby, unsupported, no_data, error). It is the worst of these conservative rules:

| Rule | Result |
|---|---|
| Overall assessment `smart_status.passed` is false | critical |
| An ATA attribute with `when_failed` "now" (at or below its threshold now) | critical |
| An ATA attribute with `when_failed` "past" | warning |
| ATA 5 Reallocated_Sector_Ct, 197 Current_Pending_Sector, 198 Offline_Uncorrectable or 199 UDMA_CRC_Error_Count with a raw value above 0 | warning (199 is often a cable) |
| NVMe `critical_warning` not 0 | critical |
| NVMe `media_errors` above 0 | warning |
| NVMe `percentage_used` ≥ 90 / ≥ 100 | warning / critical |
| NVMe `available_spare` ≤ `available_spare_threshold` (threshold above 0) | critical |
| Temperature at or above the warning / critical limit (below) | warning / critical |

Not used for the health:

- **NVMe `num_err_log_entries`.** It counts entries in the controller's error log, which are often harmless (a real healthy drive reports 2398 "Invalid Field in Command" entries). It is shown on the detail page.
- **Power-on hours.** They are shown only.
- **Low temperatures.** A USB bridge reported 8 °C; such values are shown but never change the state. Values above 150 °C are treated as implausible and ignored.
- **Raw values that are packed numbers** (e.g. attribute 194 Temperature_Celsius, whose raw value contains the current, minimum and maximum temperature). The UI shows smartctl's raw string (e.g. `8 (Min/Max 0/33)`), never the packed number; the temperature comes from `temperature.current`.

### Temperature limits

Per drive type, as in [REQUIREMENTS.md](https://github.com/hamstor-nas/hamstor/blob/main/docs/REQUIREMENTS.md):

| Type | Warning | Critical |
|---|---|---|
| HDD | 45 °C | 55 °C |
| SATA SSD | 60 °C | 70 °C |
| NVMe | 70 °C | 80 °C, or the drive's own limits if reported (`temperature.op_limit_max` = WCTEMP, `temperature.critical_limit_max` = CCTEMP) |

The field names of the NVMe drive's own limits are taken from smartctl's documented JSON and are **unverified on real hardware** (neither of the two real NVMe samples reports them). If they are missing, the per-type defaults above apply.

The limits are fixed in this version. Configurable limits are still open. For notifications, see [`NOTIFICATIONS.md`](NOTIFICATIONS.md).

### Drive type

- **NVMe:** from the transport, the device name or the protocol.
- **SSD or HDD:** from smartctl's `rotation_rate`: above 0 means HDD; 0 means SSD only for ATA devices. For SCSI devices smartctl's JSON also reports 0 when the rate is not reported (seen with QEMU disks that the kernel lists as rotational), so lsblk's `rota` decides there. This rule will be revisited with real SAS samples. Otherwise lsblk's `rota` is only the fallback, because it is wrong for some flash devices (a real USB stick behind a SAT bridge reports `rota` true and `rotation_rate` 0).

`info_name` "… [SAT]" means smartctl detected a SAT bridge itself; hamstor does not guess device types.

## USB drives

Drives with transport `usb` get a **USB** badge in the list and a note on the detail page: S.M.A.R.T. data from USB bridges can be unreliable. A real USB stick reported 0 power-on hours and 8 °C while its overall assessment was FAILED. Its health is still classified (it shows as critical).

## Observations on real drives

From the real samples in `internal/drives/testdata/real/` (smartctl 7.4 on Debian 13). The classification does not use these points yet.

### SATA SSD (Phison controller)

- **Temperature** is reported (`temperature.current`, attribute 194). The raw value of 194 is packed; its string is e.g. `34 (Min/Max 12/55)`.
- **No attributes 5, 197 and 198.** Of the counters hamstor checks, the drive has only 199. Related counters have other IDs: 181 Program_Fail_Count, 187 Reported_Uncorrect, 196 Reallocated_Event_Count. One of the two SSDs has one program failure and one reallocation event and is classified `ok`.
- **Wear indicator:** attribute 231 SSD_Life_Left counts **down** from 100 (here 97), the opposite of NVMe `percentage_used`. It is shown in the attribute table only.
- **The same ID means different things:** 232 is Read_Fail_Count here and Perc_Avail_Resrvd_Space on the USB stick of the first samples. A rule for such attributes has to check the name, not only the ID.
- **Thresholds are 0** for all attributes except 170 (10), so `when_failed` hardly ever triggers on this model.
- **Packed raw values** also appear in 170 Bad_Blk_Ct_Lat/Erl (`1/204`) and 173 MaxAvgErase_Ct (`181 (Average 117)`).

### NVMe SSD

- No temperature limits of its own in the JSON, so the defaults per type apply.
- 179 error log entries on a healthy drive, again "Invalid Field in Command".
- The self-test log has no `table` if no self-test was ever run.

### USB drives

Two WD HDDs and a Samsung T7 (NVMe) were read over USB without problems:

- The scan knows these bridges: `sat` for the HDDs, `sntasmedia` for the T7. hamstor passes both types on. The T7 returns the complete NVMe health log, so it is classified like any NVMe drive.
- **Rotation rate** is reported (5400 and 5200), so the HDDs are recognized as such. lsblk's `rota` agrees.
- The HDDs have all counters hamstor checks (5, 197, 198, 199).
- **Size:** the WD bridges hide some sectors; lsblk reports slightly less than smartctl. hamstor shows lsblk's size, which is what can be used.
- **"Warning: This result is based on an Attribute check."** One HDD returns this message with exit status 0. smartctl could not get the drive's own overall assessment and derived "passed" from the attribute thresholds. It is no error: the data counts, and the message is shown on the detail page.
- **Wrong device type:** the T7 asked with `-d sat` answers with exit status 2, no data and no message. On its own this is a "Read error"; hamstor then asks once more without `-d` and gets the data. This does not happen with the type from the scan.

### SATA drives behind an HBA

Tested with two SATA hard disks behind an LSI SAS2008 HBA with IT firmware:

- They work like directly attached drives: S.M.A.R.T. attributes, temperature, power-on hours and the self-test log are shown, and pools use their `wwn-` names under `/dev/disk/by-id/`. `lsblk` lists their transport as `sas`.
- **A drive that is unplugged is not listed** on the Drives page, because the device is gone. If it belongs to a pool, the alert of the pool is the only sign.
- An HBA with **RAID firmware** is not tested; it may hide the drives.

### `-n standby`

- **Asleep:** an HDD put to sleep with `hdparm -y` answers with exit status 2 and the message "Device is in STANDBY mode", without any data. hamstor shows "Asleep" and does not ask again before the cache expires; every query has `-n standby`.
- **Awake:** a SATA SSD answers with exit status 0 and the same data as without the option; the JSON does not mention the power state.

## Pool mapping

The vdev paths from `zpool status` (e.g. `/dev/disk/by-id/ata-…-part1`, `/dev/mapper/…`) are resolved with `filepath.EvalSymlinks` and matched against the paths of each drive and all devices below it (partitions, LUKS, LVM). The list shows the pool per drive; the detail page shows pool, class (data, log, cache, spare, …), top-level vdev, the vdev name and its state.

- **File-backed vdevs** (paths outside `/dev`) are not drives and are not listed.
- **Unavailable paths** (missing devices) are skipped.
- **Stale pool data** (while reading the pool state fails) is not used.

## Unavailable cases

| Case | What happens |
|---|---|
| smartctl not installed | API: `{"available": false, "reason": "smartctl_not_found", "drives": []}`; the page shows only the notice (no search, no filters). One WARN at startup and on change. |
| Drive without S.M.A.R.T. support | State `unsupported`, shown as "No S.M.A.R.T. support"; one WARN per drive on change |
| No data readable | State `no_data`, shown as "Unknown (no data)" with the warning icon; one WARN per drive on change |
| Permission or read error | State `error`, shown as "Read error"; one WARN per drive on change |
| lsblk fails | `"error": "list_failed"`, notice; one ERROR until it works again |

Logs name devices only (`device=sda`), **never serial numbers**.

## API

All endpoints require a session.

| Endpoint | Answer |
|---|---|
| `GET /api/drives` | `200` with `{available, reason?, error?, drives: [...]}`, without details |
| `GET /api/drives/{id}` | `200` with one drive including `detail`; `400 invalid_drive_id`, `404 drive_not_found`, `503 smart_unavailable` with `reason`, `500 drive_list_failed` |
| `POST /api/drives/{id}/wipe` | Wipes a drive; `{id}` is `wipe.id` of the drive, see [Wiping a drive](#wiping-a-drive) |

A drive has `id`, `path`, `model`, `serial`, `size` (bytes), `type`, `transport`, `usb`, `temperature` (°C or null), `power_on_hours` (null if missing; 0 is a real value), `smart` (`state`, `passed`, `exit_status`, `checked_at`), `health` (`state`, `reasons` with `code`, `severity`, `value`, `limit`, `attribute`), `pools` and `wipe` (`id`, `allowed`, `reason`, `detail`, `found`, `empty`; see [Empty drives](#empty-drives)). `detail` adds protocol, model family, firmware, rotation rate, attributes, the NVMe health log, the error log count, the self-test log and smartctl's messages.

## Wiping a drive

"Wipe…" on the Drives page, or next to a disk with old data in the "Create pool" dialog, removes what an earlier use left on a drive: partition tables, file system, RAID, LVM and LUKS signatures, and ZFS labels. Afterwards lsblk shows no partitions and no signature, `zpool import` finds nothing on the drive, and it can be used for a new pool.

> **This is not a secure erase.** Only the signatures and the first and last 16 MiB are removed. Everything in between stays on the drive and can be recovered. It is not enough before giving a drive away. There is no `blkdiscard` and no overwriting of the whole drive (see [REQUIREMENTS.md](https://github.com/hamstor-nas/hamstor/blob/main/docs/REQUIREMENTS.md), Future extensions).

The dialog shows the model, size and kernel name, what will be removed (with the pool name of a ZFS label, if libblkid knows it), and the exact commands. The kernel name (e.g. `sda`) must be typed; a USB drive needs an extra checkbox. A drive on which nothing was found can be wiped too.

### Empty drives

The Drives page shows **Empty** in the column Pool, and the drive page in the section Pool, when lsblk shows no partition table, no partition, no file system or other signature and nothing on top of the drive (such as device-mapper), and the drive is in no pool (`wipe.empty` in the API). This is the state right now, as lsblk reports it; hamstor keeps no history per drive. **Empty does not mean that old data was overwritten:** after a wipe a drive is empty, but everything between the first and last 16 MiB is still there. A drive without a medium, or while the drives or the pools cannot be read, is never shown as empty.

Being empty does not change whether, or how, a drive can be wiped. If the drive list shows a drive as empty and the preview of the wipe (which also asks `wipefs`) finds nothing either, the dialog says that the drive looks empty already and that wiping is usually not needed. The full confirmation stays on purpose (typed kernel name, the checkbox for USB drives, `confirm_name` in the API): "empty" only means that no known signature was found, and that cannot prove that there is no data on the drive.

### Refused drives

Checked for the drive, its partitions and everything on top of them, when the list is built and again **under the lock, right before the first command**. The first matching reason is shown:

| Reason | Meaning |
|---|---|
| `system_disk` | Holds `/`, `/boot`, `/efi`, `/usr`, `/var`, `/opt`, `/etc` (or something below) |
| `swap` | Used as swap |
| `in_pool` | Member of an imported pool (`detail`: its name) |
| `mounted` | Something on it is mounted |
| `in_use` | An active LVM, md, LUKS or other device-mapper device sits on it (`detail`: the kind), or the kernel reports it as busy |
| `efi_partition` | Has the EFI partition this system starts from |
| `efi_unknown` | Has an EFI partition, and it is not known which one this system starts from |
| `state_unknown` | The drives or the pools could not be read |
| `read_only`, `no_medium`, `too_small_to_wipe` | Write-protected; size 0 (card reader); smaller than 32 MiB |
| `no_by_id` | The drive or one of its partitions has no usable name in `/dev/disk/by-id` |

- **EFI partition.** A drive with a *mounted* EFI partition is always refused (`system_disk` for `/boot/efi`, otherwise `mounted`). For one that is not mounted there are three cases:
  - **Not started through UEFI** (no `/sys/firmware/efi`): there is no EFI rule. The rule for the system disk still applies.
  - **Started through UEFI, boot partition known:** the firmware's current boot entry (`BootCurrent` and `BootXXXX` in `efivars`) names the partition by its GUID. Only the drive with this partition is refused (`efi_partition`). The EFI partition of another, old installation can be wiped.
  - **Started through UEFI, boot partition not known:** the entry cannot be read, names no GPT partition (e.g. a network boot), or no drive has the partition. Then every drive with an EFI partition is refused (`efi_unknown`). The boot entry is read when hamstor starts.
- **Busy:** right before the first command hamstor also opens the drive exclusively. This finds uses that lsblk does not show, such as the second disk of a mounted btrfs.
- **Not in use** are an exported pool, a deactivated LVM or a stopped RAID. They can be wiped; check the list in the dialog.

### What runs

All programs have a fixed path and fixed arguments, no shell; the drive is addressed by its by-id path from the server's own list:

1. For each partition: `zpool labelclear -f` if it carries a ZFS label, then `wipefs --all`. This comes before the drive itself, because the partitions vanish with the partition table. (The `-f` is needed for the label of a pool that was not exported; an imported pool was ruled out before.)
2. `zpool labelclear -f` on the drive if it carries a label itself, then `wipefs --all` on the drive. wipefs is never forced.
3. `dd` writes zeros to the first and the last 16 MiB.
4. `blockdev --rereadpt` and `udevadm settle`, so that the kernel sees the empty drive.
5. **Check:** the drive is read again with lsblk and `wipefs --json`. If anything is left, the answer is the error `wipe_incomplete` with a list of what is left.

Without ZFS on the system `zpool labelclear` is left out; wipefs removes the signature of the label.

A wipe has 60 seconds. After that the answer is `504 wipe_timeout`, no further command is started, and the drive stays locked until the running command ends. The lock is shared with pool creation and replace. After a wipe the drive and pool data of all open pages is updated at once.

### Request

`POST /api/drives/{id}/wipe`, with the opaque `wipe.id` of the drive (16 hex digits). A kernel name or a path is refused.

```json
{"dry_run": true}
{"confirm": true, "confirm_name": "sdf", "usb_confirmed": false}
```

With `dry_run` the answer is the preview (`device`, `model`, `size`, `usb`, `found`, `commands`); only reading commands (lsblk, `wipefs --json`) run and nothing is audited. Serial numbers and by-id names are not part of any answer, except for the by-id paths in `commands`.

| Status | Code | When |
|---|---|---|
| 200 | | `device`, `result`, `removed` |
| 400 | `invalid_drive_id`, `confirmation_required`, `confirmation_mismatch`, `usb_not_confirmed`, `bad_request` | |
| 404 | `drive_not_found` | No drive with this ID |
| 409 | `drive_not_wipeable` | With `reason` from the table above |
| 409 | `action_in_progress` | The drive is being wiped, or a pool is being created or a device replaced |
| 500 | `drive_list_failed` | The drive could not be read; nothing was changed |
| 500 | `wipe_failed` | A command failed; a part may have been removed already |
| 500 | `wipe_incomplete` | Something is still on the drive (`left`) |
| 504 | `wipe_timeout` | Not finished within 60 seconds |

Every attempt gets one audit entry with the kernel name and the types found, never a serial number or by-id name:

```
level=INFO msg=audit log_type=audit user=nasadmin source_ip=192.0.2.10 action=drive.wipe target=sdf signatures=gpt,zfs_member,partition result=success
```

## smartmontools and smartd

The package recommends `smartmontools` (in Debian main), so `apt install ./hamstor_*.deb` installs it unless `--no-install-recommends` is used. smartmontools also installs and enables the `smartd` service with Debian's default configuration. **hamstor leaves `smartd` as it is:** it neither configures nor uses it in this version. The notifications use hamstor's own checks (see [`NOTIFICATIONS.md`](NOTIFICATIONS.md)), which also explains how to avoid double messages from `smartd`.

## Limits

- **USB bridges and hardware RAID:** no device-type options (`-d sat,…`, `-d megaraid,N`). USB drives are listed with the type smartctl detects itself; drives behind a RAID controller are not queried (see [REQUIREMENTS.md](https://github.com/hamstor-nas/hamstor/blob/main/docs/REQUIREMENTS.md), Future extensions).
- **No self-tests and no scheduled tests** in this version; the self-test log is display only.

## Test fixtures

[`internal/drives/testdata/`](https://github.com/hamstor-nas/hamstor/tree/main/internal/drives/testdata) holds real, sanitized outputs (`real/`) and labeled hand-made ones; its README lists them.

## Manual test in a Debian VM

On a test VM, as root:

```sh
apt install --no-install-recommends ./hamstor_<version>_amd64.deb   # without smartmontools
journalctl -u hamstor | grep 'S.M.A.R.T. is not available'          # one WARN
# Drives page: only the notice "S.M.A.R.T. not available"

apt install smartmontools
# Drives page (within drives.smart_cache_seconds): the virtual disk with
# model, size and type from lsblk and "No S.M.A.R.T. support"
journalctl -u hamstor | grep 'no S.M.A.R.T. support'                 # one WARN per drive

truncate -s 256M /var/tmp/d1 /var/tmp/d2 && zpool create ftest mirror /var/tmp/d1 /var/tmp/d2
# Drives page: no entry for the files, no pool on the virtual disk
```
