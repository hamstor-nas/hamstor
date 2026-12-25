# Network shares (NFS)

hamstor exports ZFS file systems over NFS for Linux and Unix clients, on the second tab of the page **Shares** (`#/shares/nfs`). SMB is described in [`SHARES.md`](SHARES.md). Like there, hamstor writes only files of its own, shows every change before it is made, and never touches the firewall.

## Quick start

1. Install the server as root: `apt install nfs-kernel-server`. The hamstor package only suggests it.
2. Open **Shares → NFS** and choose **Set up…**. The dialog shows both files and the command.
3. **Create export**: choose a dataset and add the addresses or networks that may mount it, each with "Read" or "Read and write".
4. On a Linux client, as root: `mount -t nfs4 SERVER:/tank/media /mnt/media`.
5. Give the users on the clients the same numbers (UID, GID) as on the NAS. The page lists them.

## Design

### Only NFSv4 over TCP

The server offers NFSv4 (4.0, 4.1 and 4.2) over TCP on port 2049, and nothing else. NFSv2 and NFSv3 are turned off, and so is UDP. A client then needs neither rpcbind (port 111) nor mountd or statd, which use changing ports. A firewall only has to let through **TCP 2049**; hamstor does not change the firewall.

NFSv4.0 stays on: the NFS client of macOS only speaks 4.0.

This is what Debian 13 (nfs-utils 2.8, kernel 6.12) does, as tested on the Claude development VM:

| | after `apt install nfs-kernel-server` | after **Set up…** |
|---|---|---|
| `/proc/fs/nfsd/versions` | `+3 +4 +4.1 +4.2` | `-3 +4 +4.1 +4.2` |
| `/proc/fs/nfsd/portlist` | `tcp 2049`, `udp 2049` | `tcp 2049` |
| rpc.mountd | listens on random TCP and UDP ports | no network port (still needed locally: the kernel asks it about exports) |
| nfs-server, nfs-mountd, nfs-idmapd, nfsdcld | running | running |
| rpcbind (port 111), rpc.statd (random ports) | running | stopped and masked, unless something else uses them (see below) |
| `mount -o vers=3` | works | refused: "requested NFS version or transport protocol is not supported" |
| `mount -t nfs4 -o proto=udp` | refused | refused |

`vers2=n` is needed, too: without it, rpc.mountd keeps listening for the mount protocol of NFSv2. The settings are in the `[nfsd]` section, which nfs-utils also reads for mountd. RDMA is off by default and stays so; `rdma` is documented as a port name or number (nfs.conf(5)), and rpc.nfsd reads `rdma=n` as a port name, so hamstor does not write it and refuses a file of the admin that turns it on (`nfs_setting`).

**rpcbind and rpc.statd.** Debian's `nfs-server.service` wants `rpcbind.socket` and `rpc-statd.service`, so they run and listen (111, and statd on random ports) even though NFSv4 does not use them. Stopping them is not enough: the next start of the server would start them again. The setup therefore masks them, as the last of its steps and shown in its preview:

```
/usr/bin/systemctl mask --now rpcbind.socket rpcbind.service rpc-statd.service
```

The server only *wants* them, so it starts without them: tested on the Claude development VM, also after a reboot. The log of the server then has a line "nfsdctl: lockd configuration failure": nfsdctl stops there, and the server is started by rpc.nfsd instead, as before; lockd is only used by NFSv3.

The setup leaves them alone, says why in the preview, and shows the command to run by hand later, if something else on this machine may use them:

| Reason | Checked by |
|---|---|
| `nfs_helpers_unit`: another unit needs, wants or is bound to one of them, e.g. `ypbind.service` (NIS) | `systemctl show` with `RequiredBy`, `RequisiteOf`, `WantedBy`, `BoundBy`, `UpheldBy`, `ConsistsOf`, `TriggeredBy`; allowed are only the helpers themselves, `nfs-server.service`, `nfs-utils.service`, `sockets.target` and `multi-user.target`, as on Debian 13 |
| `nfs_helpers_mount`: this machine has mounted an NFS export of another server that may use NFSv3 | `/proc/self/mounts`: type `nfs` (NFSv4 mounts have the type `nfs4`) |
| `nfs_helpers_mount`: such a mount is in `/etc/fstab` | type `nfs` without `vers=4` or `nfsvers=4` (a client may fall back to NFSv3) |
| `nfs_helpers_unknown`: one of these could not be read | |

Not checked: autofs maps and mount units of systemd that are not mounted. If they mount NFSv3, unmask the helpers. Already masked helpers are left as they are, and nothing is said.

If masking fails, or they still run afterwards, the setup is kept (its files are written and the server runs with NFSv4 only) and the result says so (`nfs_mask_failed`); the page then shows the command. The page also shows them, with the reason, whenever they run.

To undo it:

```
systemctl unmask rpcbind.socket rpcbind.service rpc-statd.service
systemctl start rpcbind.socket rpc-statd.service
```

Deleting exports never changes this, and hamstor never unmasks them.

### Two files of its own

hamstor writes these two files and nothing else, atomically, and only after the preview:

| File | Content |
|---|---|
| `/etc/nfs.conf.d/hamstor.conf` | the settings of the server: `[nfsd]` with `vers2=n`, `vers3=n`, `vers4=y`, `vers4.0=y`, `vers4.1=y`, `vers4.2=y`, `udp=n`, `tcp=y`, `port=2049` |
| `/etc/exports.d/hamstor.exports` | the exports, one line each, with a comment line that holds the export as JSON |

`/etc/exports`, `/etc/nfs.conf` and every other file stay as they are. The ZFS property `sharenfs` is not used: its options would be stored on the dataset, and OpenZFS writes them to a file of its own (`/etc/exports.d/zfs.exports`).

Like `hamstor.conf` for Samba, the exports file is the only list of exports. It is compared byte for byte with what hamstor would write: a file that was changed by hand is never overwritten, and nothing can be changed until it is restored or removed (`nfs_file_modified`). A file of an older version of hamstor is replaced by the setup, after a copy named `<file>.hamstor-<UTC time>`; the server does not read these copies (only `*.conf` and `*.exports`).

### Setup

**Set up…** writes both files and runs `systemctl restart nfs-server.service`: the versions can only change with a restart. Open connections are interrupted, and for about 90 seconds the server only lets clients take up again what they had open (grace period). Afterwards hamstor reads `/proc/fs/nfsd/versions` and `portlist`. If the restart fails or NFSv3 is still on, the old files come back (or are removed) and the server is restarted again; if that fails too, the answer is `nfs_rollback_failed`. Only after a successful restart are rpcbind and statd masked (see above).

The setup is also offered when the files are fine but the running server still offers NFSv3, i.e. it was not restarted since.

### What stops the setup

hamstor merges the configuration as the server does (`nfsconf --file <copy> --dump`, which also reads `nfs.conf.d` in the order of the file names; the last value counts) on a copy, first without its own file and then with it. The setup, creating and changing exports are refused, and nothing is changed, if:

| Problem | Why |
|---|---|
| `nfs_setting` | a file of the admin sets one of the values above differently, e.g. `vers3=y`, `udp=y` or another port, or turns RDMA on: the admin wants something else |
| `nfs_setting_overridden` | a file read after `hamstor.conf` (e.g. `zz.conf`) replaces one of its values |
| `nfs_rootdir` | `[exports] rootdir` moves all exports |
| `nfs_kerberos` | an export of the admin uses `sec=krb5`, `krb5i` or `krb5p`: such a server is beyond what hamstor supports (only `sec=sys`) |
| `nfs_fsid_root` | an export has `fsid=0` or `fsid=root`: with NFSv4 all other paths would be relative to it |
| `nfs_v3_clients` | NFSv3 is on and `/var/lib/nfs/rmtab` lists mounts: these clients would lose access. If the list is outdated, empty the file |
| `nfs_config_invalid` | `nfsconf` reports an error in a file |

Deleting an export is never stopped by these problems: taking access away must always be possible.

### Exports

An export is one mounted ZFS file system, named by its dataset; there is one export per dataset. The path is the mountpoint when the export is created; no free paths. Datasets that are not mounted, encrypted without a loaded key, of the running system or with unusual characters in the mountpoint cannot be exported (the same rules as for SMB). A dataset that is exported in another file is refused (`dataset_exported_elsewhere`).

Every client gets the same options, only `rw` or `ro` differ:

| Option | Why |
|---|---|
| `rw` / `ro` | the right chosen for the client |
| `sync` | a write is on disk before the server confirms it; no data loss when the server crashes |
| `secure` | requests must come from a port below 1024, i.e. from root on the client; the default, written out |
| `root_squash` | root on a client is `nobody` here and gets no rights of root |
| `no_all_squash` | other users keep their numbers; the default, written out |
| `no_subtree_check` | the whole dataset is exported, so the check would only cost time and break renamed files |
| `sec=sys` | the client tells the user numbers; no Kerberos in this version |
| `crossmnt` | datasets below appear as folders, see below |

Not used: `insecure`, `no_root_squash`, `all_squash`, `anonuid`, `anongid`, `async`, `no_wdelay`, `fsid`.

**Datasets below.** With `crossmnt`, mounted file systems below the exported one appear as folders, as with SMB. Tested on ZFS: `tp/data` exported, `tp/data/child` and `tp/data/child/deep` are visible on the client, which mounts each of them by itself as it enters it. `fsid=` is not needed: ZFS gives every file system an ID of its own. Without `crossmnt` the client would only see empty folders. They get the access of the export above, unless they are exported themselves.

### Clients

A client is an IPv4 or IPv6 address or a network in CIDR notation, from a strict parser (`ParseClient`):

- only hex digits, `.`, `:` and `/` can pass, at most 64 characters; host names, wildcards (`*`, `?`), netgroups (`@name`), spaces, line breaks, brackets and options are refused, so `10.0.0.1(rw,no_root_squash)` cannot add an option;
- an address inside a network (`10.0.0.1/24`) is refused with the network as a suggestion (`10.0.0.0/24`);
- `/0` (`0.0.0.0/0`, `::/0`) is refused as "everybody"; so are `0.0.0.0`, `::`, multicast and broadcast addresses, IPv4 addresses written as IPv6 (`::ffff:192.0.2.1`), zones (`fe80::1%eth0`) and leading zeros;
- entries that cover the same machines (`192.168.1.0/24` and `192.168.1.7`) are refused, so that it is clear which right counts;
- at least one entry: a line without a client would export to everybody; at most 64.

A client outside of private, loopback and link-local networks (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `127.0.0.0/8`, `169.254.0.0/16`, `fc00::/7`, `fe80::/10`, `::1`) gets a warning: NFS has no passwords. A network that is only partly inside them counts as outside. Reading is allowed after the warning. **Write access** for such a client needs an extra confirmation: the dialog shows a box that has to be ticked before the button works, because the client sends the user numbers and anyone in that network can then act as any user except root. The server checks it, too (`confirm_public_write`), for a new export and for every change that keeps such a client with write access; deleting an export never needs it.

Host names are not supported: NFS would trust whatever the name resolves to, and a changed address in DHCP would give the access to another machine. Give the clients a fixed address or a DHCP reservation.

### Users and numbers

With `sec=sys` the client sends the numbers of the user and its groups, and the server trusts them. The NAS and the clients must therefore use the same numbers for the same people. The page lists the users and groups with their numbers. By default Linux sends numbers, not names, with `sec=sys` (the module parameter `nfs4_disable_idmapping` on server and client), so `idmapd` and its domain do not matter.

Like for SMB, hamstor shows the owner, group and mode of the exported directory with their numbers and does not change them. It warns if a client may write but nobody except root can (root is `nobody` for clients), or if only root can open the directory.

A dataset can be shared over SMB and NFS at the same time. The dialog and the list say so: SMB checks users by password, NFS trusts the numbers of the client. What to watch then: [SMB and NFS on the same dataset](SHARES.md#smb-and-nfs-on-the-same-dataset).

### Changes and rollback

Creating, changing and deleting an export write the exports file and run `exportfs -r`, which reads all export files. exportfs exits with an error if a line is wrong or a path is missing, but still exports the rest. hamstor therefore checks both the exit code and `/var/lib/nfs/etab` (the export with the right `rw`/`ro` and `root_squash`). On failure the old file comes back and `exportfs -r` runs again; the answer is `nfs_export_failed` with the message of exportfs. An error in a file of the admin (e.g. `/etc/exports`) blocks changes in the same way until it is fixed.

`exportfs -r` also applies changes the admin made in `/etc/exports` and has not applied yet, and it removes exports that were set by hand with the `exportfs` command (e.g. `exportfs -o ro 192.0.2.5:/srv/x`) and are in no exports file. The preview names the command. Put such exports into `/etc/exports` to keep them.

Everything is checked again under the lock of the accounts and shares and of the pool, right before the files are written.

### Protection of datasets

An exported dataset is protected like an SMB share: it cannot be destroyed or get another mountpoint, and a dataset above it cannot get another mountpoint either; the error names the export (`NFS /tank/media`). hamstor does not offer renaming yet; the check also finds an export whose dataset was renamed outside of hamstor, by its path. Exporting the pool is allowed, and the dialog names the exports that stop working.

### Connected clients

The page shows the addresses of the connected NFSv4 clients and their minor version, from `/proc/fs/nfsd/clients/*/info`. It does not show which export a client uses, and not the host name the client reports.

## The page

- Not installed: the command `apt install nfs-kernel-server`.
- Installed, not set up: **Set up…**, disabled while a problem from the table above is listed.
- The state of `nfs-server.service`, the connected clients, and the helpers that run but are not needed (with the command above).
- The exports with dataset, clients, the directory with owner, group, numbers and mode, and hints.
- The numbers of the users and groups.
- **Other exports of NFS**: those in `/etc/exports` and other files in `/etc/exports.d`, read-only, with their file. An export of hamstor that overlaps with one of them (a path above with `crossmnt` or `nohide`, or a path below) gets a hint.

## Log

Audit actions: `share.nfs.setup` (target `nfs`), `share.nfs.create`, `share.nfs.update` and `share.nfs.delete` (target: the dataset), with old and new path and clients (`read`, `write`). The addresses of clients are part of the configuration and appear in the audit log, as the users of an SMB share do. The application log names only the action, the dataset and the error code, not the message of exportfs, which can contain addresses.

## API

| Request | |
|---|---|
| `GET /api/shares/nfs` | state, exports, other exports, problems, datasets, numbers of users and groups |
| `POST /api/shares/nfs/setup` | `{"dry_run": true}` for the preview, `{"confirm": true}` to run |
| `POST /api/shares/nfs/create` | `{"dataset": "tank/media", "clients": [{"address": "192.168.1.0/24", "write": true}], ...}` |
| `POST /api/shares/nfs/update` | the same, with the new list of clients |
| `POST /api/shares/nfs/delete` | `{"dataset": "tank/media", "confirm": true, "confirm_name": "tank/media"}` |

The preview of `create` and `update` has `public_write`: the clients outside of private networks that may write. If it is not empty, the request needs `"confirm_public_write": true`; otherwise it is refused with `nfs_public_write_unconfirmed` and nothing is changed.

Error codes: `nfs_not_installed`, `nfs_not_set_up`, `nfs_file_modified`, `nfs_config_conflict` (with `problems`), `nfs_already_set_up`, `nfs_exports_unreadable`, `export_not_found`, `dataset_exported_elsewhere`, `invalid_nfs_client` (with `reason`: `nfs_client_invalid`, `nfs_client_everybody`, `nfs_client_not_network` with the network as `message`, `nfs_client_mapped`, `nfs_client_overlap`, `nfs_client_none`, `nfs_client_too_many`), `export_no_changes`, `nfs_export_failed`, `nfs_restart_failed`, `nfs_rollback_failed`, `nfs_public_write_unconfirmed`, plus those of SMB for datasets (`dataset_not_found`, `dataset_not_shareable` with `reason`). Warnings of a result: `nfs_not_running`, `nfs_mask_failed` (setup). The list has `helpers` (the helpers that run) and `helpers_used` (why the setup leaves them alone).

## Not included yet

See "Future extensions" in [`REQUIREMENTS.md`](https://github.com/hamstor-nas/hamstor/blob/main/docs/REQUIREMENTS.md): host names, Kerberos, NFSv3, `all_squash`/`anonuid`, options per export, ID mapping by name.

## Tested

On the Claude development VM (Debian 13, nfs-utils 2.8.3, kernel 6.12, OpenZFS 2.3.9), with a file-backed pool and the client on the same machine (loopback):

- setup, export to `127.0.0.1`, `mount -t nfs4` with 4.2 and 4.0; datasets below visible; root on the client cannot write, a user with the same UID can; the client listed with its minor version;
- `mount -o vers=3` and NFSv4 over UDP refused; `ss` after the setup masked the helpers: only TCP 2049 for NFS;
- after a reboot: only TCP 2049, the server runs, the export is active and the NFSv4 mount works;
- the helpers kept when this machine had an NFSv3 mount listed in `/etc/fstab`, with the reason in the preview;
- a broken line in `/etc/exports`: refused, our file restored; the same path in `/etc/exports`: refused; `vers3=y` in `/etc/nfs.conf`: listed and refused; `0.0.0.0/0` and `10.0.0.1(rw,no_root_squash)`: refused;
- destroy and mountpoint of an exported dataset refused, export of the pool warns; no client address in the application log.

Not tested: real client machines (other Linux, macOS, FreeBSD), clients over a real network, and the physical test machine.
