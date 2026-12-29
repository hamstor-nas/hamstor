# Network shares (SMB)

The page **Shares** makes ZFS datasets available in the network over SMB, for Windows, macOS and Linux. It uses Samba from Debian. NFS exports are on the second tab of the page, see [`NFS.md`](NFS.md).

## Quick start

1. Install Samba, as root:

   ```sh
   apt install samba
   ```

   It does not come with hamstor, because Debian starts it at once with its own settings (ports 139 and 445). hamstor never installs or enables it by itself.
2. Right afterwards: **Shares**, "Set up…". It shows every change to Samba first, then makes it and restarts Samba. Needed once.
3. **Users**: create a user and set an **SMB password**. Create groups if several people share files.
4. **Shares**, "Create share": choose a dataset and who may read or write.
5. Check the column "Rights of the directory" (see [File permissions](#file-permissions)).
6. Connect: Windows `\\nas\media`, macOS `smb://nas/media`, Linux `mount -t cifs //nas/media /mnt -o username=alice`.

A NAS does not show up by itself in the network view of Windows; enter its name or address.

### Notes for Windows

- Connect by name or address, e.g. `\\nas\media`. If the Windows account has another name or password than the user on the NAS, choose "Connect using different credentials" and enter the user of hamstor and its SMB password.
- Windows uses only one account per server at a time. To change to another one, close the open connections first. `net use * /delete` closes **all** network connections of the Windows user, also those to other servers.
- Windows itself removes spaces at the beginning and dots at the end of a file name, also on local disks.
- A file name can have at most 255 **bytes** (in UTF-8), not 255 characters. That is about 127 umlauts or ß, or about 63 emoji. Windows refuses a longer one with a message that the name is invalid or too long.

## What hamstor changes in Samba

| File | What |
|---|---|
| `/etc/samba/hamstor.conf` | written by hamstor: its settings and all shares |
| `/etc/samba/smb.conf` | **one line** is added at the end of `[global]`: `include = /etc/samba/hamstor.conf` |
| `/etc/samba/smb.conf.hamstor-<UTC time>` | copy of `smb.conf` made right before |

The line is at the end of `[global]` because in Samba the last value wins. Nothing else in `smb.conf` is ever changed.

Before anything is written, `testparm` checks a copy of the complete configuration. hamstor then compares the values that Samba would really use with the wanted ones. If `testparm` reports an error, or something in `smb.conf` would replace a setting, nothing is changed and the page says what is in the way. The file is replaced in one step, so Samba never sees half of it.

**The line has to be added by hand** if `smb.conf` is missing, is a link, does not belong to root, has unusual line ends, does not have exactly one `[global]` at its beginning, or takes its settings from the registry or another file. The page then shows the line.

**hamstor refuses to set up** Samba, says why and changes nothing (no file, no line, no backup, no restart), if `smb.conf`

- makes it a member or controller of a domain: `security = ads` or `domain`, any `server role` other than `standalone server` or `auto`, or `domain logons = yes`;
- has another `passdb backend` than plain `tdbsam`, e.g. `ldapsam` or `smbpasswd`;
- has a share that allows guests;
- requires encryption in a way that the line of hamstor would lower (see [Encryption](#encryption)).

Otherwise the settings of hamstor would take Samba out of its domain or away from its passwords. If `smb.conf` is changed like this later, the page shows it and no new share can be created. Deleting a share always stays possible.

**Own shares in `smb.conf`** keep working. They are listed, but not changed, and the settings below apply to them, too. Home shares and printer shares are switched off.

**Do not edit `hamstor.conf`.** It is the only place where the shares are kept. If it was changed by hand, hamstor shows an error and does not overwrite it. Undo the change, or start again without shares (the data stays):

```sh
mv /etc/samba/hamstor.conf /root/
```

It also stays when hamstor is removed or purged, so the shares keep working. To go back to Samba without hamstor, remove the line from `smb.conf` and the file, and restart `smbd`.

## Settings and why

| Setting | Value | Reason |
|---|---|---|
| `server min protocol` | `SMB3_00` | No SMB 1 and 2. Windows 8, macOS 10.10 and Linux 3.12 or newer can do SMB 3. `SMB3` as a minimum would mean 3.1.1 and lock out clients with 3.0 and 3.0.2 without much gain, as signing is needed anyway. |
| `server max protocol` | `SMB3` | The newest version of SMB 3 (3.1.1); clients negotiate it where they can. |
| `server signing` | `mandatory` | Every message is signed, so nobody in the network can change it or take over a connection. Modern processors do this in hardware. |
| `server smb encrypt` | `desired` | Clients that can encrypt do so by themselves; others still connect, signed. See [Encryption](#encryption). |
| `ntlm auth` | `ntlmv2-only` | No NTLMv1 and no LANMAN, which can be broken. Also the default, but `smb.conf` could change it. |
| `map to guest` | `never` | A wrong name or password is refused, never turned into a guest. |
| `restrict anonymous` | `2` | No list of shares or users without signing in. `smbclient -N -L` can still show "Anonymous login successful": only the session is set up, then the access to `IPC$` is refused (`NT_STATUS_ACCESS_DENIED`) and there is no list. |
| `usershare max shares`, `usershare allow guests` | `0`, `no` | Users cannot create shares by themselves. |
| `smb ports`, `disable netbios` | `445`, `yes` | Only one port, no NetBIOS names. |
| `server role`, `passdb backend` | `standalone server`, `tdbsam` | Users and passwords are on this system only. |
| `load printers`, `printing`, `printcap name`, `disable spoolss` | `no`, `bsd`, `/dev/null`, `yes` | No printing. |
| `unix password sync`, `pam password change` | `no` | Debian sets both to `yes`. An SMB password would then also become a password of the Linux account. |
| `allow insecure wide links` | `no` | Links inside a share cannot lead out of it. |
| `[homes]`, `[printers]`, `[print$]` | `available = no` | Shares that Debian sets up. |

### Encryption

With `server smb encrypt = desired`, Samba encrypts every connection of a client that can do it, without any setting on the client: Windows 8 and newer, macOS and Linux with SMB 3. A client that cannot still connects; its connection is signed, so nobody can change it, but it can be read along.

On Windows, `Get-SmbConnection` shows `Signed: False` for an encrypted connection. This is normal: the encryption protects the messages against changes, too. `smbstatus` on the NAS shows both encryption and signing.

To let in only clients that encrypt, add this to `[global]` in `/etc/samba/smb.conf`, **after** the line of hamstor, and restart Samba:

```
   include = /etc/samba/hamstor.conf
   server smb encrypt = required
```

hamstor accepts this value. Before the line it would have no effect, because the last value wins; the page warns about that, and the setup refuses instead of lowering it.

## Shares

- A share is a whole **dataset**, at its mountpoint. Other paths and subfolders are not possible yet. Mounted datasets below it appear in the share as folders.
- Not possible: datasets that are not mounted, encrypted ones without a loaded key, those that belong to the system, mountpoints with unusual characters (such as spaces), and datasets that already have a share.
- **Name:** lowercase letters, digits, `_` and `-`, at most 32 characters. Names with a meaning for Samba or Windows, such as `global`, `homes`, `printers`, `ipc` or `admin`, are refused, and so are names with `$` (`print$`, `ipc$`). Name and dataset cannot be changed later.
- **Deleting** a share removes only the configuration, never data. It needs the typed name.

### Access

Every share names the users and groups of hamstor that may connect. There is **no guest access**, and a share without any user or group is not possible. This is how the choice gets into the configuration; groups have a `+`, so that Samba looks only at groups of this system:

| Choice | `valid users` | `read list` | `write list` |
|---|---|---|---|
| No access | – | – | – |
| Read | yes | yes | – |
| Read and write | yes | – | yes |
| Read and write, but the share is read-only | yes | yes | – |

`read only = yes` is always set; only `write list` allows writing. If a user is named and also in a named group, the higher right counts. hamstor keeps the choice also while the share is read-only.

A change applies at once: Samba reloads its configuration and closes the connections whose rights have changed, and programs on them may lose what is not saved yet.

### File permissions

Samba never allows more than the files themselves. **hamstor does not change owners or rights of files.** The page shows owner, group and mode of the shared directory, and a hint if a chosen user or group cannot do there what the share allows.

A new dataset belongs to `root:root` with mode `0755`, so nobody else can write. If one group has write access, the hint gives the commands for it:

```sh
chown root:family /tank/media
chmod 2770 /tank/media
```

The `2` passes the group on to new files, and the share has `inherit permissions = yes`, so the whole group can also change them. Files that exist already stay as they are. With `2770` only root and that group get in. If the share names others, too, the hint says `2775`: they can read then, but so can every local user of the system.

Only the shared directory and the ones above it are looked at, not the files in it. With an access list (ACL) the page does not say who is blocked.

### Datasets that are shared

On the page **Datasets**, these actions are **refused** for a dataset that has a share, with the names of the shares:

- destroy,
- change the mountpoint, also of a dataset above it that passes its mountpoint on,
- `canmount` `off` or `noauto`.

Otherwise the share would silently show an empty directory of the system disk. Delete the share first. Exporting a pool only warns: it is often done to move the disks, and the shares work again after the import. `zfs` on the command line is not checked; the page **Shares** then says that the dataset is not mounted. Shares that you set up in `smb.conf` yourself are not considered.

### SMB and NFS on the same dataset

A dataset can be an SMB share and an [NFS export](NFS.md) at the same time; both give access to the same files. The NFS tab says so in the dialog and in the list. The two kinds of access work differently:

- **Who a user is.** Over SMB, a user signs in with the SMB password and works as its account on the NAS, with the number (UID) and groups it has there. Over NFS (`sec=sys`) there is no password: the client sends the numbers of its own user and groups, and the NAS trusts them; root on a client is `nobody` (`root_squash`). The same person only has the same rights over both if the user and the groups on the client have the same numbers as on the NAS (see [`USERS.md`](USERS.md) and [Users and numbers](NFS.md#users-and-numbers)).
- **Access is set separately.** The users and groups of the SMB share do not limit the NFS export, and the clients of the export do not limit the SMB share. Taking a user away from the share does not take away NFS access from a client.
- **The rights of the files apply to both**, and hamstor changes neither owners nor modes. A directory for a group, as in [File permissions](#file-permissions) (`chown root:family`, `chmod 2770`), works over NFS, too, if the users on the clients send the number of that group. `inherit permissions = yes` is a setting of Samba only: files created over NFS get their mode from the client.
- Both protect the dataset on the page **Datasets** (see above and [Protection of datasets](NFS.md#protection-of-datasets)).

## SMB passwords

Passwords for shares are separate from those of the system. They are set on the page **Users**, only for users of hamstor, and are kept in Samba's own database (`/var/lib/samba/private/passdb.tdb`). They do not allow signing in to hamstor or the system.

- At least 12 characters, at most 128 (and 250 bytes). There are no other rules yet.
- The password goes to `smbpasswd` over its standard input only: it is in no command line, environment, log, audit entry, answer or error message. It cannot be shown later, only replaced.
- **Lock SMB** takes the access away and keeps the password; **Unlock SMB** gives it back. A new password does not unlock a locked user.
- Locking and a new password close the open connections of the user.
- **Deleting a user** removes the Samba entry first (if Samba is set up by hamstor, see below). If that fails, the user is not deleted and the dialog says so. If the entry is gone but the account cannot be deleted, it says that, too.
- If a name is used again and an old entry is still there, e.g. because the user was deleted with `userdel`, it is removed before the new user is created.
- A user or group that is named in a share cannot be deleted, and no new one can get a name that a share still contains.

### When passwords are possible

Setting a password, locking and unlocking need a Samba that is set up by hamstor. Otherwise the passwords could belong to somebody else, e.g. a directory server. All of this has to be true:

- Samba is installed,
- `smb.conf` contains the line of hamstor, and `hamstor.conf` exists,
- `testparm` accepts the configuration,
- Samba is not in a domain and uses plain `tdbsam`, with and without the line of hamstor.

If not, the buttons on the page **Users** are disabled with the reason, and the API refuses with the code in the table. hamstor does not run `smbpasswd` or `pdbedit` then, not even to read.

| Code | Reason |
|---|---|
| `samba_not_installed` | Samba is missing |
| `samba_not_set_up` | the line or the file is missing |
| `samba_config_conflict` | in `problems`: `server_role` (domain) or `passdb_backend` (e.g. `ldapsam`) |
| `samba_config_invalid` | `testparm` reports an error, see `message` |

**Deleting a user** in this state works, but leaves an entry in Samba where it is. The dialog says so before, the page after it, and the audit entry has `smb_entry="not touched: …"`. Without the Linux account the entry is of no use, but a new user with the same name could get the old password. hamstor prevents that once Samba is set up, by removing the old entry before it creates a user. If a user is created before, the dialog says that this was not checked. By hand, if the passwords are in `tdbsam`: `pdbedit -x -u alice`.

Other problems do not stop locking a user, e.g. a share for guests in `smb.conf`, or an `hamstor.conf` that was changed by hand.

Samba stores the password as an NT hash, which is equivalent to the password for SMB. Only root can read the file, but handle backups of `/var/lib/samba` with care.

## Network

The shares need **TCP port 445**. hamstor does not change the firewall. Do not make the port reachable from the internet; use a VPN. Ports 137 to 139 are not used once Samba is set up.

**nmbd** (the NetBIOS name service, UDP ports 137 and 138) is not needed for the shares of hamstor: its settings allow only SMB 3 (`server min protocol = SMB3_00`) on TCP port 445 and turn NetBIOS off (`disable netbios = yes`), and clients connect by name or address. The Debian package `samba` enables `nmbd`, so it may still show as running; with these settings it does not listen on ports 137 and 138 (seen on Debian 13 with Samba 4.22, also while the shares were in use). hamstor never enables, disables or stops `nmbd`; "Set up…" only restarts it if it is running already (`systemctl try-restart nmbd.service`), so that it reads the new settings. Turning it off is **optional**, if you do not need NetBIOS name browsing (the dialog "Set up…" says so, too):

```sh
systemctl disable --now nmbd
```

## Log

Every attempt is one entry in the audit log: `share.setup`, `share.create`, `share.update`, `share.delete`, `user.smb_password`, `user.smb_disable`, `user.smb_enable` and `user.smb_remove`. Passwords are never in it.

```sh
journalctl -u hamstor -g 'action=(share\.|user\.smb)'
```

Who connected and which files were opened is not recorded; Samba's own log is in `/var/log/samba/`.

## API

All endpoints need a session; `POST` also the CSRF header (see [`AUTH.md`](AUTH.md)).

| Endpoint | Purpose |
|---|---|
| `GET /api/shares` | State of Samba, shares, and what can be shared with whom |
| `POST /api/shares/setup` | Set up Samba |
| `POST /api/shares/create` | `name`, `dataset`, `comment`, `read_only`, `access` (list of `type` `user` or `group`, `name`, `write`) |
| `POST /api/shares/update` | the same without `dataset`; replaces all values |
| `POST /api/shares/delete` | `name` |
| `POST /api/accounts/users/{smb-password,smb-disable,smb-enable}` | `name`, and `password` for the first |

With `"dry_run": true` nothing is changed and the answer is the preview. Otherwise `"confirm": true` is needed, for deleting also the name again in `confirm_name`.

## Tested clients

Tested on 2026-12-29 with the released package 0.1.0 on Debian 13 with Samba 4.22: a ZFS dataset as a share, a user with an SMB password, clients connected by IP address over a network with 1 Gbit/s.

| Client | SMB dialect | Encryption | Result |
|---|---|---|---|
| Windows 11 Pro N 24H2 (build 26100.9711) | 3.1.1 | on: AES-128-GCM, signing AES-128-CMAC (`smbstatus`) | OK |
| Windows 10 Pro 22H2 (build 19045.6456) | 3.1.1 | on (algorithm not recorded) | OK |
| Linux, Debian 13 (kernel 6.12.122+deb13-amd64, `mount.cifs` from cifs-utils 7.4) | 3.1.1 | on: AES-128-GCM, signing AES-128-CMAC | OK |

The server encrypts even when the client does not ask for it: the Linux client was mounted without the option `seal`.

On both Windows clients, unless noted otherwise:

- **Files:** signing in with "Connect using different credentials"; creating, renaming, copying and deleting files and folders; editing and saving a text file.
- **Large file:** an ISO image of about 6 GB, copied to the share and back, with about 112 to 113 MB/s (the limit of the 1 Gbit/s network) and the same SHA-256 before and after.
- **File names:** umlauts, ß, spaces, special characters and a name of 231 characters. A name of 150 umlauts (300 bytes) is refused, see [Notes for Windows](#notes-for-windows).
- **Refused access:** a wrong password and an unknown user get the same message; no guest access; `net view` without signing in gets "Access denied" (system error 5) and no list of shares. A user who is not named in the share is refused (tested with Windows 10 only).
- **Restart of the server** while the drive was connected: access works again afterwards without any action.

On the Linux client, mounted with `mount -t cifs ... -o username=...,vers=3.1.1`:

- **Files:** creating, reading, renaming and deleting a text file.
- **Large file:** an ISO image of about 6 GB, copied to the share, with the same SHA-256 as the source. The speed was limited by the network adapter of the client and is not recorded.

**Not tested:**

- macOS,
- Linux with other kernel versions or other mount options (e.g. other values of `sec=`), and `smbclient` for working with files,
- Windows Home editions, Windows Server and Windows older than 10,
- Windows 10 before version 1607, which would use AES-CCM,
- shares used by several clients or users at the same time.

NFS has not been tested with real clients either, see [`NFS.md`](NFS.md#tested).

## Not included yet

Subfolders, Windows ACLs, a recycle bin, Time Machine, a log of file access, setting the owner of the shared directory, and more; see "Future extensions" in [`REQUIREMENTS.md`](https://github.com/hamstor-nas/hamstor/blob/main/docs/REQUIREMENTS.md).
