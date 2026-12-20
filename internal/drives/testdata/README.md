# Drive test fixtures

Fixtures for `lsblk -J -b -o NAME,PATH,TYPE,SIZE,MODEL,SERIAL,ROTA,TRAN,FSTYPE,MOUNTPOINTS,PKNAME`,
`smartctl --scan -j` and `smartctl -a -j -n standby [-d TYPE] DEVICE`. Each
file is marked below as **real** or **hand-made**.

## real/: captured output, do not edit

Raw output, sanitized as described below, otherwise unmodified. Never edit these files; copy a file under
a different name outside `real/` for variations and describe the change here.

| File | Content |
|---|---|
| `real/smart-nvme-healthy.json` | `smartctl -a -j /dev/nvme0`: healthy NVMe SSD; `num_err_log_entries` 2398 ("Invalid Field in Command") |
| `real/smart-sata-critical.json` | `smartctl -a -j /dev/sda`: USB stick behind a SAT bridge (`info_name` "… [SAT]"), exit status 24, `smart_status.passed` false, attribute 232 `when_failed` "now", `rotation_rate` 0, power-on hours 0, 8 °C |
| `real/lsblk-real.json` | `lsblk -J -b -o …`: the same USB stick as `sda` (`tran` usb, `rota` true) and the NVMe drive with partitions, LUKS and LVM (`pkname` dm-0) |

A second machine (Debian 13, smartctl 7.4) with two SATA SSDs of the same
model and an NVMe SSD, captured with read-only commands:

| File | Content |
|---|---|
| `real/scan-sata-ssd-nvme.json` | `smartctl --scan -j`: the SATA SSDs are listed with type **`scsi`**, not `sat` |
| `real/lsblk-sata-ssd-nvme.json` | `lsblk -J -b -o …`: two empty SATA SSDs (`tran` sata) and the NVMe system disk |
| `real/smart-sata-ssd-1.json` | `smartctl -a -j /dev/sda`: healthy SATA SSD, 97 % life left (attribute 231), no attributes 5, 197, 198 |
| `real/smart-sata-ssd-2.json` | `smartctl -a -j /dev/sdb`: same model, one program failure (181) and one reallocation event (196) |
| `real/smart-sata-ssd-1-n-standby.json` | `smartctl -a -j -n standby /dev/sda`: the SSD is awake; same answer as without `-n standby` |
| `real/smart-sata-ssd-1-d-scsi.json` | `smartctl -a -j -n standby -d scsi /dev/sda`, the command hamstor built from the scan before the fix: exit status 4, `smart_support.available` false, temperature 0 |
| `real/smart-nvme-ssd-healthy.json` | `smartctl -a -j /dev/nvme0`: healthy NVMe SSD, 179 error log entries, no own temperature limits, self-test log without a table |

Three USB drives on the same machine (smartctl 7.4), supplied by the owner:

| Drive | Model in smartctl | Bridge, scan type | Recording (CMR/SMR) |
|---|---|---|---|
| `sdc`, WD Elements WDBUZG0010BBK-0B, HDD 2.5", 5400 rpm | WDC WD10SMZW-11Y0TS0 | SAT, `sat` | DM-SMR according to the owner's own research (not checked against a data sheet); reports TRIM |
| `sdd`, WD My Passport Ultra WDBMWV0020BBK-05, HDD, 5200 rpm | WDC WD20NMVW-11AV3S2 | SAT, `sat` | unknown, probably CMR; reports no TRIM |
| `sde`, Samsung Portable SSD T7, NVMe | Samsung Portable SSD T7 | ASMedia USB-NVMe, `sntasmedia` | – |

smartctl does not report the recording type of an HDD.

| File | Content |
|---|---|
| `real/scan-usb.json` | `smartctl --scan -j` with the USB drives: `sat`, `sat`, `sntasmedia`; the internal SATA SSDs stay `scsi` |
| `real/lsblk-usb.json` | `lsblk -J -b -o …` of the same run, all six drives; USB drives have `tran` usb, the HDDs `rota` true |
| `real/smart-usb-hdd-1.json`, `real/smart-usb-hdd-1-d-sat.json` | `sdc` without `-d` and with `-d sat`: healthy, the same kind of answer |
| `real/smart-usb-hdd-1-standby.json` | `smartctl -a -j -n standby /dev/sdc` after `hdparm -y`: **really sleeping**, exit status 2, "Device is in STANDBY mode" |
| `real/smart-usb-hdd-2.json`, `real/smart-usb-hdd-2-d-sat.json` | `sdd` without `-d` and with `-d sat`: healthy, exit status 0 with the message "Warning: This result is based on an Attribute check." |
| `real/smart-usb-nvme-ssd.json` | `sde` without `-d`: complete NVMe data through the bridge |
| `real/smart-usb-nvme-ssd-d-sat.json` | `sde` with the wrong type `-d sat`: exit status 2, no data and no message |

Two identical internal SATA HDDs in another machine, an old PC (Debian 13,
smartctl 7.4), supplied by the owner. Serial numbers, WWN and by-id names are
removed, not replaced, so these files have no such fields:

| Drive | Model in smartctl | Bridge, scan type | Recording (CMR/SMR) |
|---|---|---|---|
| `sda`, `sdb`, WD Red 2.5", HDD, 1 TB, 5400 rpm, 512e (512 logical, 4096 physical) | WDC WD10JFCX-68N6GN0 | none (SATA), `scsi` | CMR according to the owner (not checked against a data sheet); reports no TRIM |

In the file names, `hdd-1` is `sda` and `hdd-2` is `sdb`. `sdc` in the lists is
the system SSD of that machine.

| File | Content |
|---|---|
| `real/scan-sata-hdd.json` | `smartctl --scan -j`: all three drives with type `scsi` |
| `real/lsblk-sata-hdd.json` | `lsblk -J -b` with **other columns than hamstor uses**: name, model, size, rota, tran, phy-sec, log-sec, type; no `path`, so the parser finds no drive in it (see `lsblk-sata-hdd-path.json`) |
| `real/smart-sata-hdd-1.json`, `real/smart-sata-hdd-2.json` | `smartctl -j -a`, after a short self-test: healthy; error log as `summary`, self-test log as `standard` (21 entries, of which 2 and 3 "Interrupted (host reset)", without `passed`) |
| `real/smart-sata-hdd-1-x.json`, `real/smart-sata-hdd-2-x.json` | `smartctl -j -x`: both logs as `extended` (18 self-tests); `temperature.lifetime_min` 0 and 18; `null` entries in the temperature history; SCT ERC 7.0 s, security "frozen", APM level 128 |
| `real/smart-sata-hdd-1-h.json`, `real/smart-sata-hdd-2-h.json` | `smartctl -j -H`: passed |
| `real/smart-sata-hdd-1-scterc.json`, `real/smart-sata-hdd-2-scterc.json` | `smartctl -j -l scterc`: 70 deciseconds for reading and writing |
| `real/smart-sata-hdd-1-standby.json`, `real/smart-sata-hdd-2-standby.json` | `smartctl -j -n standby -a` on a **really sleeping** drive: exit status 2, "Device is in STANDBY mode, exit(2)" |
| `real/smart-sata-hdd-*.exit` | the exit status of the command with the same name, as `exit=N` |

hamstor runs neither `-x` nor `-H` nor `-l scterc`; these files are there for
the formats.

### Sanitizing new samples

Work outside the repository and use kernel names (`/dev/sda`) in the
command, because smartctl's JSON repeats the command line. Replace with jq:
`serial_number`, `logical_unit_id` and the lsblk `serial` by `REDACTED`, the
numbers in `wwn` and `nvme_namespaces[].eui64.ext_id` by 0, and
`smartctl.argv` by `["REDACTED"]` (the first samples still have their
command line; it holds kernel names only). Then `grep` the results for the
real serial numbers, the WWN and EUI numbers (decimal and hex) and the by-id
names; nothing may be found, while the same patterns must match the raw files.
Build the patterns from all raw files, and check that none of them is empty.

## Variations of real files

| File | Copied from | Change |
|---|---|---|
| `lsblk-sata-hdd-path.json` | `real/lsblk-sata-hdd.json` | `path` added to every device (`/dev/` and the name), as hamstor asks for it |

## Hand-made

Built from the documented smartctl and lsblk JSON formats, with obviously
fake serial numbers (`FAKE-0001` …):

| File | Situation |
|---|---|
| `smart-hdd-healthy.json` | SATA HDD, all counters 0, self-test log with two passed tests |
| `smart-hdd-pending.json` | SATA HDD with pending (8) and offline uncorrectable (2) sectors: warning |
| `smart-nvme-critical-warning.json` | NVMe with `critical_warning` 1, spare below threshold, 93 % used, media errors, own temperature limits (`op_limit_max`/`critical_limit_max`), exit status 8 |
| `smart-standby.json` | drive in standby (`-n standby`): exit status 2, message "Device is in STANDBY mode" |
| `smart-qemu-no-smart.json` | QEMU virtual disk: exit status 4, `smart_support.available` false, `rotation_rate` 0 although the disk is rotational, no messages (shape as observed with `smartctl -a -j -d scsi` on the Claude development VM; values hand-written) |
| `smart-exit-bits.json` | healthy HDD with exit status 192 (error log and self-test log bits set) and complete JSON |
| `lsblk-handmade.json` | the hand-made drives plus `loop0`, `sr0` (rom), `zram0`, a virtual disk with LUKS/LVM, `mountpoints` as `[null]` and `[]`, `rota` as `"1"` (older lsblk) |
| `lsblk-candidates-handmade.json` | lsblk with the additional columns `PTTYPE,RO` for the replace candidates: system disk, clean disk, old ZFS label, disk in a pool, no by-id name, partitions, whole-disk ext4, empty GPT, card reader without medium, LUKS, write-protected, multipath |
| `scan-handmade.json` | scan of the hand-made drives plus a `megaraid,0` entry (out of scope, skipped) |

## Real samples still needed

| Sample | How to capture | Verifies |
|---|---|---|
| USB bridge without S.M.A.R.T. passthrough | `smartctl -a -j /dev/sdX` and `smartctl --scan -j` | that such a drive is never shown as healthy (all three real USB bridges pass S.M.A.R.T. through) |
| SAS HDD and SAS SSD | `smartctl -a -j /dev/sdX` | the drive type rule for SCSI devices (`rotation_rate` 0 is trusted only for ATA; a SAS SSD reports rate 1, which smartctl's JSON may also show as 0) |
| NVMe drive that reports WCTEMP/CCTEMP | `smartctl -a -j /dev/nvmeX` | the field names `temperature.op_limit_max` and `temperature.critical_limit_max` (unverified on real hardware; neither real NVMe sample has them) |
