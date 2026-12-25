# Installation

hamstor is delivered as a Debian package for Debian 13 "Trixie" on amd64. The package installs the service, the PAM configuration and the systemd unit; it never changes your apt sources. A release consists of the package, its `.buildinfo` file (how it was built), `SHA256SUMS` and its minisign signature `SHA256SUMS.minisig`; check them before you install (see [Verify the download](#verify-the-download)).

## Disclaimer

- hamstor is a hobby project. It is provided "as is", without warranty of any kind, as stated in sections 15 and 16 of the [AGPL-3.0-only](https://github.com/hamstor-nas/hamstor/blob/main/LICENSE). Use it at your own risk.
- **hamstor can irreversibly destroy data**, for example by wiping drives, destroying datasets and snapshots, or rolling a dataset back to a snapshot. Other actions can make data unavailable or open it to others, for example exporting a pool, taking a device offline, or changing shares and exports. Keep tested backups before you use these functions.
- hamstor is not a backup.

## Build the package

On a Debian 13 development machine with the build dependencies from the [README](https://github.com/hamstor-nas/hamstor/blob/main/README.md#building) (`golang-go`, `nodejs`, `npm`, `gcc`, `libpam0g-dev`) and `dpkg-deb` (package `dpkg`, always installed):

```sh
make deb
```

The result is `dist/hamstor_<version>_amd64.deb`. The version comes from git: `X.Y.Z` for a commit tagged `vX.Y.Z`, `X.Y.Z+N.gHASH` for N commits after such a tag, `0.0.0+gitN.gHASH` while there is no tag yet, with `~dirty` appended for uncommitted changes. The same version is built into the binary and shown in the UI.

Inspect it with `dpkg-deb --info` and `dpkg-deb --contents`.

Release packages are built in a clean Debian 13 container with `packaging/release/build-in-container.sh` (podman) and signed by the maintainer; see [RELEASING.md](https://github.com/hamstor-nas/hamstor/blob/main/docs/RELEASING.md).

## Verify the download

The files of a release are on the [releases page](https://github.com/hamstor-nas/hamstor/releases) (the first release, 0.1.0, is marked as a pre-release there). Download them into one directory: `hamstor_<version>_amd64.deb`, `SHA256SUMS` and `SHA256SUMS.minisig`, and optionally `hamstor_<version>_amd64.deb.buildinfo`, which records how the package was built (commit, base image, tool versions). Take the public key `hamstor-minisign.pub` and the script `verify.sh` from the hamstor repository (`packaging/release/`), not from the same place as the download. Then:

```sh
apt install minisign
sh verify.sh -p hamstor-minisign.pub .
```

`verify.sh` first checks the signature of `SHA256SUMS` with the public key, then the checksum of the package and, if you downloaded it, of the `.buildinfo` file (and that it describes this package), and prints `OK: signature and checksum are valid.` Do not install a package if it reports anything else. Without the script, the same check is:

```sh
minisign -V -p hamstor-minisign.pub -m SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
```

The line for the `.deb` must say `OK`; `--ignore-missing` only skips the `.buildinfo` file if you did not download it.

The public key of hamstor, key ID `E83DE8E472B20DA9` (the content of `hamstor-minisign.pub`):

```
untrusted comment: minisign public key E83DE8E472B20DA9
RWSpDbJy5Og96OKwXuvi2I3Sk6nFABCw1D2C6ooio0wxYkvt96MIE0E4
```

It is also published in the [README](https://github.com/hamstor-nas/hamstor/blob/main/README.md#verifying-a-release) and on the [organization profile](https://github.com/hamstor-nas); compare it with one of them. Instead of the file, minisign also takes the key itself: `minisign -V -P RWSpDbJy5Og96OKwXuvi2I3Sk6nFABCw1D2C6ooio0wxYkvt96MIE0E4 -m SHA256SUMS`. The copy inside the package (`/usr/share/hamstor/hamstor-minisign.pub`) is not an independent trust anchor: it comes with the download it would have to check.

## Install

Copy the package to the server and install it with apt (as root):

```sh
apt install ./hamstor_<version>_amd64.deb
```

apt installs the dependencies (`libc6`, `libpam0g`, `libpam-runtime`, `passwd`) from the Debian sources. Two packages are only recommended:

- `smartmontools` (in main) for the S.M.A.R.T. data on the Drives page. apt installs it by default; with `apt install --no-install-recommends` it is left out, and the Drives page shows only a notice until you install it (`apt install smartmontools`, no restart needed). It also installs and enables the `smartd` service with Debian's default configuration; hamstor leaves it as it is (see [DRIVES.md](DRIVES.md#smartmontools-and-smartd)).
- `zfsutils-linux`: without the `contrib` component apt skips it, and hamstor starts anyway and shows "ZFS not available" (see [Install ZFS](#install-zfs) below).

**For network shares (SMB)** install Samba yourself, when you want to use them:

```sh
apt install samba
```

The package only suggests `samba`, so a normal installation of hamstor does not install it, and hamstor never installs, enables or starts it by itself. Debian starts Samba right after its installation with its own settings: ports 139 and 445 are open, and home directories are shared for users with a Samba password (there are none at first). So open the **Shares** page right afterwards and choose "Set up…". See [SHARES.md](SHARES.md). The NetBIOS service `nmbd`, which the package enables, is not needed after that; turning it off is optional and hamstor leaves it enabled (see [SHARES.md](SHARES.md#network)).

**For network shares (NFS)** install the NFS server yourself, when you want to use it:

```sh
apt install nfs-kernel-server
```

The package only suggests it, as for Samba. Debian starts the server right after its installation, with NFSv2/NFSv3 and rpcbind (port 111), but without exports. Open **Shares → NFS** and choose "Set up…": the server then offers only NFSv4 over TCP port 2049, and rpcbind is masked unless something else on this machine uses it. See [NFS.md](NFS.md).

The package installs:

| Path | Content |
|---|---|
| `/usr/lib/hamstor/hamstor` | The program (started by systemd; not in `PATH`) |
| `/etc/pam.d/hamstor` | PAM service file (a conffile: your changes are kept on updates) |
| `/usr/lib/systemd/system/hamstor.service` | systemd unit |
| `/usr/share/doc/hamstor/` | This documentation, changelog, copyright (AGPL-3.0-only) and third-party notices |
| `/usr/share/hamstor/hamstor-minisign.pub` | Public key of the releases, for checking later updates (see [Verify the download](#verify-the-download)) |
| `/usr/share/lintian/overrides/hamstor` | Notes for the package checker `lintian`; not used by hamstor |

During installation the package

- creates the system group `hamstor-admin` if it does not exist. **Nobody is added to it automatically.**
- creates `/etc/hamstor` (configuration: `config.json`, TLS certificate and key) and `/var/lib/hamstor` (state: secret key and everything else the service writes), both root-owned with mode 0700 and filled on the first start (see [CONFIG.md](CONFIG.md)); the systemd unit creates them again if they are missing,
- enables and starts the service `hamstor`,
- prints the first steps, only on a new installation and not on an upgrade,
- prints a warning if ZFS is not installed or its kernel module is not loaded, and if smartmontools is not installed. The installation never fails because of that.

## First login

Only members of `hamstor-admin` can log in (see [AUTH.md](AUTH.md)). Add your personal account, then open the UI:

```sh
usermod -aG hamstor-admin <user>
```

Open `https://<server>:8443` in a browser. The default port is 8443 on all interfaces; change it with `server.port` and `server.bind_address` in `/etc/hamstor/config.json` and `systemctl restart hamstor` (see [CONFIG.md](CONFIG.md)). The browser warns about the self-signed certificate on the first visit (see [Certificate](#certificate)). Log in with the user name and password of the account.

Group changes take effect at the next login; an existing session of a user who leaves the group ends within about a minute.

## Service and logs

```sh
systemctl status hamstor
journalctl -u hamstor            # application and audit log
journalctl -u hamstor | grep 'log_type=audit'
```

The service runs as root (needed for `zpool` and PAM), restarts on failure and starts at boot.

### systemd service

The unit `hamstor.service` sets these hardening options. Each was checked against PAM login, `zpool list`/`zpool status`, `zpool import`/`zpool export`, `findmnt` and writing the config and state directories:

| Option | Why |
|---|---|
| `NoNewPrivileges=yes` | The service never needs to gain privileges via setuid programs (it already runs as root). |
| `RestrictRealtime=yes`, `RestrictSUIDSGID=yes`, `LockPersonality=yes` | Not needed by hamstor or the programs it runs. |
| `UMask=0077` | Files created by the service are readable by root only. |

**Rule:** the unit must not use any option that creates a mount namespace for the service (`PrivateTmp`, `ProtectHome`, `ProtectSystem=strict` and similar, `ProtectKernelModules`, `ProtectControlGroups`, `PrivateMounts`, `ReadOnlyPaths`, `InaccessiblePaths` and the like), because mounts made by hamstor (e.g. by `zpool import`) must be visible on the host.

Deliberately **not** set, because current or planned functions need them:

| Option | Reason |
|---|---|
| `ProtectSystem=` | Planned functions write to `/etc` (users and groups, hostname) and ZFS writes `/etc/zfs/zpool.cache` when pools are created or imported. |
| `PrivateDevices=` | `zpool` needs `/dev/zfs`, S.M.A.R.T. needs the disks. |
| `ProtectKernelTunables=` | ZFS tools read and write under `/proc` and `/sys`. |
| `CapabilityBoundingSet=`, `User=` | ZFS, PAM (`/etc/shadow`) and user management need root with full capabilities. |
| `PrivateTmp=`, `ProtectHome=`, `ProtectKernelModules=`, `ProtectControlGroups=`, `ReadOnlyPaths=`, `InaccessiblePaths=` and other options that give the service **its own mount namespace** | `zpool import` mounts the pool's datasets. In a private mount namespace they would be mounted only inside the service, not on the host (seen on the Claude development VM: `zfs get mounted` said `no` on the host), and datasets mounted on the host would stay mounted in the service's copy and keep the pool busy for `zpool export`. `MountFlags=shared` does not help: systemd turns it into `slave` as soon as one of these options is set. The planned user management also needs to create home directories. Up to version 0.0 (step 7a) the unit set `PrivateTmp=yes`, `ProtectHome=read-only`, `ProtectKernelModules=yes` and `ProtectControlGroups=yes`; they were removed with pool import and export. |

## Certificate

On the first start hamstor creates a self-signed certificate valid for 10 years for `localhost` and the host name, in `/etc/hamstor`: `tls-cert.pem` (mode 0644) and `tls-key.pem` (mode 0600). The journal shows `generated self-signed TLS certificate`. Later starts reuse it.

To use your own certificate (PEM, certificate chain in `tls-cert.pem`, unencrypted private key in `tls-key.pem`):

```sh
install -m 0644 fullchain.pem /etc/hamstor/tls-cert.pem
install -m 0600 privkey.pem   /etc/hamstor/tls-key.pem
systemctl restart hamstor
```

Replace both files together. If only one of them exists, hamstor refuses to start and names the missing file. To return to a self-signed certificate, delete both files and restart.

## Install ZFS

ZFS comes from the Debian `contrib` component, which a default installation does not enable. The hamstor package never changes apt sources; enable `contrib` yourself, as root.

**1. Enable `contrib`.** Check which format your system uses (one of the two paths may not exist):

```sh
ls /etc/apt/sources.list.d/ /etc/apt/sources.list 2>/dev/null
```

- **deb822 format** (`/etc/apt/sources.list.d/debian.sources`, default for new Debian 13 installations from some media, and the result of `apt modernize-sources`, which converts the one-line format and keeps the old file as `/etc/apt/sources.list.bak`): add `contrib` to every `Components:` line, for example `Components: main contrib non-free-firmware`:

  ```sh
  sed -i -E '/^Components:/{/ contrib( |$)/!s/$/ contrib/}' /etc/apt/sources.list.d/debian.sources
  ```

- **One-line format** (`/etc/apt/sources.list`, e.g. after a netinst installation): add `contrib` after `main` on every active `deb` and `deb-src` line, for example `deb http://deb.debian.org/debian/ trixie main contrib non-free-firmware`:

  ```sh
  sed -i -E '/^deb(-src)? /{/ contrib( |$)/!s/ main( |$)/ main contrib\1/}' /etc/apt/sources.list
  ```

Both commands can be run again safely; they never add `contrib` twice. Sources of other projects in separate `.sources` or `.list` files are not changed. Check the result (every active Debian line or `Components:` line must contain `contrib`):

```sh
grep -rs contrib /etc/apt/sources.list /etc/apt/sources.list.d/
```

**2. Install ZFS.** `zfs-dkms` builds the kernel module locally and needs the kernel headers of the running kernel; it pulls in a compiler (`gcc`, `build-essential`) as its own dependency, and the build takes a few minutes. During the installation a notice about the license of ZFS (CDDL) is shown; confirm it.

```sh
apt update
apt install linux-headers-$(uname -r) zfsutils-linux zfs-dkms
modprobe zfs
```

hamstor notices ZFS without a restart (the next request or poll shows the pools). Check with `zpool status` and in the UI.

## Backup

Back up these two directories (as root; both have mode 0700):

| Directory | Content |
|---|---|
| `/etc/hamstor` | `config.json` and its migration backups, the TLS certificate and key |
| `/var/lib/hamstor` | `secret.key`, notification settings (with the encrypted mail password), snapshot policies, the account list, notification state and event log |

For example: `tar -C / -czf hamstor-backup.tar.gz etc/hamstor var/lib/hamstor`. Keep the archive as safe as the TLS key and `secret.key` in it; store `secret.key` apart from `notifications.json` if you can (see [CONFIG.md](CONFIG.md#secrets-and-the-key-file)). To restore, stop the service, unpack the archive to `/` and start the service again.

What hamstor manages but does not keep in these directories is backed up with the system: users and groups (`/etc/passwd`, `/etc/group`), the Samba files (`/etc/samba/hamstor.conf`, the Samba password database under `/var/lib/samba`), the NFS files (`/etc/nfs.conf.d/hamstor.conf`, `/etc/exports.d/hamstor.exports`) and the ZFS pools themselves.

## Uninstalling

`apt remove` and `apt purge` delete the files of the package, this file included. Read this section before you run them; afterwards it is online at [https://github.com/hamstor-nas/hamstor/blob/main/docs/INSTALL.md#uninstalling](https://github.com/hamstor-nas/hamstor/blob/main/docs/INSTALL.md#uninstalling).

```sh
apt remove hamstor    # remove the program; keep configuration and state
apt purge hamstor     # remove the program, the configuration and the state
```

| | `remove` | `purge` |
|---|---|---|
| Service | stopped and disabled | stopped and disabled |
| `/usr/lib/hamstor/hamstor` | deleted | deleted |
| `/etc/hamstor` (`config.json`, certificate and key) | **kept** | **deleted** |
| `/var/lib/hamstor` (secret key, settings made in the UI, snapshot policies, account list, notification state) | **kept** | **deleted** |
| `/etc/pam.d/hamstor` | kept (conffile) | deleted |
| Group `hamstor-admin`, users and their memberships | untouched | untouched |
| Users and groups created on the page "Users" | untouched | untouched, but hamstor no longer knows them (see [`USERS.md`](USERS.md#how-hamstor-recognizes-its-users)) |
| Shares, exports, snapshots, datasets and pools | untouched | untouched |

After `remove`, installing the package again reuses the kept configuration, certificate and state, and the service is enabled again. If the service was disabled on purpose, upgrades keep it disabled.

After `purge`, the snapshot policies, the mail settings with the encrypted password, `secret.key`, the account list and the TLS certificate and key are gone. Back them up first if you may want them again (see [Backup](#backup)).

### What stays after a purge

`apt purge` never deletes shares, exports, users, groups or snapshots, and never touches datasets or pools; it prints a reminder of this. **Shares and exports keep serving data** while hamstor is removed and afterwards, until you remove them with the steps below. Remove only what you no longer need, as root, in this order. Do one step at a time and compare the result with the line "Expected"; if it differs, stop and read the [notes](#notes-on-the-steps).

Before the purge: the purge deletes the account list, and groups have no mark, so afterwards nothing shows which groups hamstor created. Note them first, from `cat /var/lib/hamstor/accounts.json`.

#### 1. Users

See [USERS.md](USERS.md).

**1a.** List the users of hamstor (they carry the mark `hamstor=<16 characters>` at the end of the comment field) and the Samba entries, to decide which ones to remove:

```sh
getent passwd | grep 'hamstor='
pdbedit -L
```

Expected: the users of hamstor, each with the mark; `pdbedit -L` lists the users that have a Samba password.

**1b.** For each user you no longer need, remove the Samba entry first, because `smbpasswd -x` needs the Linux account, then the account. Never add `-r` or `-f` to `userdel`:

```sh
smbpasswd -x <user>
userdel <user>
```

Expected: no error message.

**1c.** Check that the user is gone:

```sh
getent passwd <user>
getent group <user>
pdbedit -L
```

Expected: the two `getent` commands print nothing, and `pdbedit -L` no longer lists the user.

**1d.** Delete the groups you noted before the purge, and the login group `hamstor-admin`, but only if nobody needs the login group any more:

```sh
groupdel <group>
groupdel hamstor-admin
```

Expected: no error message.

#### 2. Samba shares

See [SHARES.md](SHARES.md).

**2a.** Remove the line of hamstor (`include = /etc/samba/hamstor.conf`, the only line it added) from `smb.conf`, so that Samba no longer reads the shares of hamstor, and check that it is gone:

```sh
sed -i '\#^[[:space:]]*include = /etc/samba/hamstor.conf#d' /etc/samba/smb.conf
grep hamstor /etc/samba/smb.conf
```

Expected: `grep` prints nothing.

**2b.** Check the configuration with `testparm`; only if that succeeds, restart Samba and delete `hamstor.conf`, and only if that succeeds, too, delete the copies `smb.conf.hamstor-<UTC time>`, which are the way back if something fails:

```sh
testparm -s >/dev/null && systemctl restart smbd && rm /etc/samba/hamstor.conf && rm -f /etc/samba/smb.conf.hamstor-*
ls /etc/samba
```

Expected: neither `hamstor.conf` nor `smb.conf.hamstor-<UTC time>` in the list. If they are still there, the check or the restart failed: see the [notes](#notes-on-the-steps).

**2c.** Check from a client that the old shares are gone:

```sh
smbclient //<server>/<old share> -U <user>
```

Expected: `NT_STATUS_BAD_NETWORK_NAME`.

#### 3. NFS exports

See [NFS.md](NFS.md).

**3a.** See what hamstor exported, then remove both of its files and reload the exports, so that nothing of hamstor is exported any more:

```sh
cat /etc/exports.d/hamstor.exports
rm /etc/exports.d/hamstor.exports /etc/nfs.conf.d/hamstor.conf
exportfs -ra
```

Expected: `cat` shows the exports of hamstor; the other two commands print no error.

Without `/etc/nfs.conf.d/hamstor.conf`, Debian's defaults apply at the next start of the server: NFSv3 is on again, and it needs rpcbind. The setup of hamstor masked rpcbind and rpc.statd, so **the server does not start until they are unmasked**. Then do **either** 3b **or** 3c.

**3b. Keep the NFS server** (with exports of your own): check what is masked, unmask it, restart the server and check the versions:

```sh
systemctl list-unit-files 'rpcbind*' 'rpc-statd*'
systemctl unmask rpcbind.service rpcbind.socket rpc-statd.service
systemctl restart nfs-server.service
cat /proc/fs/nfsd/versions
```

Expected: the list shows which units are `masked`; `rpc-statd-notify.service` and `rpcbind.target` are `static`, there is nothing to do for them. The last command shows `+3 +4 +4.1 +4.2`.

**3c. No NFS any more:** stop the server, keep it from starting at boot, leave rpcbind and rpc.statd masked, and check:

```sh
systemctl disable --now nfs-server.service
exportfs -v
systemctl is-active nfs-server.service
systemctl is-enabled nfs-server.service
systemctl is-enabled rpcbind.socket
```

Expected: `exportfs -v` prints nothing, then `inactive`, `disabled` and `masked`.

#### 4. Stop Samba (optional)

If you no longer use Samba for anything else, stop it and keep it from starting at boot:

```sh
systemctl disable --now smbd
systemctl is-active smbd
systemctl is-enabled smbd
```

Expected: `inactive` and `disabled`.

#### 5. Automatic snapshots

See [ZFS.md](ZFS.md#automatic-snapshots). Do 5a to 5c for each pool. Never use `-r`, `-R` or a range with `%` with `zfs destroy`: they destroy more than one snapshot.

**5a.** Nothing creates or deletes the automatic snapshots any more. Write the list of one pool (names starting with `hamstor-auto-`, with the ZFS property `org.hamstor:auto`) to a file of your own and count it:

```sh
zfs get -H -s local -t snapshot -o name,value org.hamstor:auto -r <pool> | awk -F'\t' '$1 ~ /@hamstor-auto-/ {print $1}' > /root/hamstor-auto-snapshots.txt
wc -l < /root/hamstor-auto-snapshots.txt
```

Expected: the number of automatic snapshots of the pool. Look at the list in the file before you go on.

**5b.** Do a dry run of the first one, and one of all of them, to see what would be destroyed:

```sh
zfs destroy -nv "$(head -n 1 /root/hamstor-auto-snapshots.txt)"
while IFS= read -r s; do zfs destroy -nv "$s"; done < /root/hamstor-auto-snapshots.txt | grep -c '^would destroy'
```

Expected: the first command shows `would destroy` with the first name of the list; the second prints the same number as 5a.

**5c.** Destroy them, one snapshot per call, check what is left, and remove the file:

```sh
while IFS= read -r s; do zfs destroy "$s"; done < /root/hamstor-auto-snapshots.txt
zfs list -t snapshot -r <pool>
rm /root/hamstor-auto-snapshots.txt
```

Expected: no error message, and no snapshot whose name starts with `hamstor-auto-` in the list. Snapshots with other names stay.

#### Notes on the steps

- **Users (1):** `userdel` also removes the user's own group, unless another account uses it. Files are not deleted: they keep belonging to the number and have no owner name any more; a user created later with the same number would own them. Give them to somebody else first, e.g. `chown -R --from=<number> <other user> <directory>`.
- **Samba check failed (2b):** if `testparm` fails, nothing else happens: run `testparm -s` again and read its messages. The copies `smb.conf.hamstor-<UTC time>` are then the way back: hamstor made them right before it added its line, so they do not contain it, but they also lack changes made to `smb.conf` later. To use one, copy it over the file: `cp /etc/samba/smb.conf.hamstor-<UTC time> /etc/samba/smb.conf`.
- **Samba afterwards (2):** Debian's defaults apply again, and hamstor's hardening (SMB 3 only, signing, encryption, no guests) is gone for any other use of Samba. `[homes]`, `[printers]` and `[print$]` come back; `[homes]` only works for a user with a Samba password **and** an existing home directory (users from hamstor have none). `map to guest = Bad User` stays, so a wrong user name becomes a guest session (hence `BAD_NETWORK_NAME` in 2c, not `LOGON_FAILURE`); since `guest ok = no` is the default, a guest cannot open anything.
- **NFS (3):** copies named `<file>.hamstor-<UTC time>` next to the two files can be deleted. While rpcbind is masked, the server fails to start with `rpc.nfsd: unable to set any sockets for nfsd`. The message `nfsdctl: lockd configuration failure` in the journal also appears when the server works; it is harmless.
- **Snapshots (5):** manual snapshots, datasets and pools are never touched by hamstor.
