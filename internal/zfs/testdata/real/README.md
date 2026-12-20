# Real `zfs` output

Output of `zfs` from OpenZFS 2.3.9 on Debian 13, provided by the project
owner unless noted otherwise. **Unmodified; do not edit.** Checked before adding: no serial numbers,
no WWNs, no by-id names, no host names (the only device-independent IDs in
them are the random `guid` values of the datasets).

| File | Command | Content |
|---|---|---|
| `zfs-version.txt` | `zfs version` | 2.3.9-0+deb13u1, program and kernel module |
| `zfs-list.json` | `zfs list -j -p` (default columns) | pool `tank` with five file systems, two levels deep; local and inherited mountpoints |
| `zfs-get-all.json` | `zfs get -j -p all` for the same pool | every property with its source: local compression, quota, reservation, recordsize, atime and readonly, the rest inherited or default; also one snapshot |
| `zfs-get-volume-encrypted.json` | the command of hamstor (`datasetArgs` in `internal/zfs/datasets.go`) | from the Claude development VM, file-backed pool: a volume, one encrypted file system without its key (not mounted) and one with it, a name with a space, a file system with `mountpoint=none`, `canmount=noauto` and a quota |
| `zfs-get-compression.json` | the command of hamstor (`datasetArgs`) | from the Claude development VM, file-backed pools `new` and `old`: `compression` set to `zstd-3`, `zstd-fast-10`, `gzip-1`, `gzip-6` (zfs itself returns `gzip`), `gzip`, `zle`, `lzjb` and `on` |
| `zfs-snapshots-names.json` | `zfs list -j -p -t snapshot -o name` | the two snapshots of the same pool |
| `zfs-snapshots-details.json` | the command of hamstor (`snapshotArgs` in `internal/zfs/snapshots.go`) | from the Claude development VM, file-backed pool: seven snapshots, one with two holds, one with two clones, one of a volume, one of a locked encrypted file system, one with spaces in the name; `tank/a/b@one` is newer than `tank/a/b@two` |
| `zfs-snapshots-auto.json` | the command of hamstor (`snapshotArgs`) | from the Claude development VM, file-backed pool, for the marks of automatic snapshots: set on the snapshot, set without classes (zfs then prints `-` with the source `LOCAL` of the property before), not set, inherited from `tank/i`, received (`tank/r`, `tank/r2`), on a clone after `zfs promote` (`tank/c`), and on a snapshot without the name prefix; captured again on 2026-12-16 with the same steps after the rename (property `org.hamstor:auto`, prefix `hamstor-auto-`) |
| `zfs-get-snapshots.json` | the command of hamstor (`datasetArgs`) | the datasets of the same pool |
| `zfs-snapshots.json` | `zfs list -j -p -t snapshot` | the one snapshot `tank/docs@s1` |

Seen in these files:

- With `-p`, a quota or reservation that is not set is `0`, not `none`.
- `xattr=sa` is shown as `on`, `acltype=posixacl` as `posix`.
- Properties that do not apply (e.g. `keystatus` without encryption) are missing.
- A snapshot has its `createtxg` next to the properties, also if it is not
  asked for. `clones` is a comma-separated list, `-` without any; `zfs get`
  leaves it out.
- `snapshot_count` is `none` unless a limit is set, so hamstor counts the
  snapshots itself.

The other files in this folder (`zpool`, `findmnt`) are described in
[`../README.md`](../README.md).
