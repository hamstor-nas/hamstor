# Users and groups

The page **Users** manages users and groups for the files of the NAS: who owns them and who may open them. The accounts are normal Linux accounts; hamstor runs `useradd`, `usermod`, `userdel`, `groupadd`, `groupdel` and `gpasswd` for them. Every dialog shows the exact command first.

## What hamstor changes, and what not

hamstor changes only users and groups that it created itself or that you let it take over.

| Shown as | Which | Can be changed |
|---|---|---|
| hamstor | created or taken over here | yes, unless a reason is shown |
| Not confirmed | looks like one from hamstor, but its mark and the list do not match (see below) | after "Take over" |
| Not from hamstor | all other users and groups with a number from 1000 to 59999 | no (groups can be taken over, one at a time) |
| (not listed) | `root`, system accounts (below 1000), `nobody` | no |

Also a user from hamstor is not changed, and the page says why, if

- it was added to the login group (`auth.admin_group`, normally `hamstor-admin`),
- it was added to any other group that is not from hamstor, e.g. `sudo`,
- its shell, its number or its primary group was changed on the command line,
- you are signed in with it.

Undo that change on the command line, e.g. `gpasswd -d alice sudo`, and the user can be changed here again.

Who may sign in to hamstor is set on the command line only (see [`AUTH.md`](AUTH.md#admin-group)). The page never adds anybody to that group.

## Users

A new user has no password, no shell (`/usr/sbin/nologin`) and no home directory, and gets a group with its own name. It cannot sign in to the system with a password, neither on the console nor over SSH, nor to hamstor. For network shares it can get an SMB password, see below.

- **Name:** lowercase letters, digits, `_` and `-`, at most 32 characters, starting with a letter or `_`. Names of well-known services and groups are refused. The name cannot be changed later.
- **Display name:** optional, at most 64 characters, without `:` and `,`.
- **Number (UID):** the next free one from 10000, or one you enter (1000 to 59999), e.g. to match another NAS.

### Access to network shares

Once Samba is installed and set up on the page **Shares**, a user from hamstor can get an **SMB password** (at least 12 characters). It is separate from the system: it only opens network shares and allows no sign-in. "Lock SMB" takes the access away and keeps the password, "Unlock SMB" gives it back. Locking is also possible for a user that cannot be changed otherwise. Details: [`SHARES.md`](SHARES.md#smb-passwords).

As long as Samba is not set up by hamstor, or works in a domain or with another password database (e.g. `ldapsam`), the buttons are disabled and the page says why. hamstor then neither reads nor changes Samba's passwords, also not when a user is created or deleted. See [`SHARES.md`](SHARES.md#when-passwords-are-possible).

The Linux account itself has no password and no shell, so there is nothing else to lock.

**Sign-in is blocked:** a user from hamstor can never sign in to the web interface, even if somebody sets a password for it and adds it to the login group. What counts is the mark in the account, so it also holds before a user was taken over. If `/etc/passwd` cannot be read, nobody can sign in.

NFS exports do not use passwords or names: an NFS client sends the numbers (UID, GID) of its users, and the NAS trusts them. Create the users on the clients with the same numbers as here; the NFS tab of the page **Shares** lists them. See [`NFS.md`](NFS.md#users-and-numbers).

### Numbers are not used twice

Files belong to a number, not to a name. A new user with the number of a deleted one would own the files that were left behind. So when hamstor chooses the number, it skips

- numbers that a user or group has now,
- numbers of users and groups that were deleted (kept in the list, see below),
- numbers that own files in a ZFS dataset, also in one that is not mounted (`zfs get userused@…,groupused@…`). This also works after the list was lost.

If you enter such a number yourself, the dialog names the problem and asks. It also asks if a dataset does not tell, e.g. because it is encrypted and its key is not loaded. Files outside ZFS are not searched for this.

Plain `useradd` on the command line continues above the highest number in use, so also above 10000. That does no harm.

### Delete a user

Deleting removes the account and its own group. **Files are never deleted.** They then belong to the bare number. The dialog shows before how many files and folders that are:

- in ZFS, from the accounting of every dataset, mounted or not. It can lag a few seconds behind.
- on other local file systems that are mounted (ext4, XFS, Btrfs, F2FS, JFS, bcachefs), by a search of at most 10 seconds. If it does not finish, the dialog says "at least".

Not counted are snapshots, network drives and file systems that are not mounted. Datasets that do not tell are named.

The entry in Samba, if there is one, is removed first, and open connections to shares are closed. If that fails, the user is not deleted. If Samba is not set up by hamstor, its password database is not touched: the dialog says so, the user is deleted, and an entry in Samba stays. A user or group that is named in a share cannot be deleted; change the share first.

A user with running programs cannot be deleted; stop them first. To give the files to somebody else, use `chown` before or after, e.g. `chown -R --from=10001 bob /tank/media`.

## Groups

Groups can be created and deleted, and users from hamstor can be added and removed. Other members are shown, but stay. A group that is the primary group of a user cannot be deleted. The dialog for deleting a group counts the files of the group in the same way.

Programs that are already running notice a changed membership only after they are started again or the user connects again.

## How hamstor recognizes its users

Two things have to match:

1. **The mark** in the comment field of the account: `getent passwd alice` shows `Alice,,,,hamstor=<16 characters>`. It is no secret.
2. **The list** `/var/lib/hamstor/accounts.json` with name, number and mark of the users, name and number of the groups, and the numbers that were used before. It is no copy of the accounts: an entry without a matching account has no effect.

Groups have no field for a mark, so for them only the list counts.

**After a purge** (`apt purge hamstor`) the list is gone, but the users and groups stay on the system. After a new installation

1. take over the groups first, one at a time: nothing on the system shows who created a group, so only take over those you know;
2. then take over the users, which are shown as "Not confirmed". A user in a group that is not from hamstor (any more) cannot be taken over.

**If the list is damaged,** the page shows an error and changes nothing; hamstor never replaces the file by itself. Restore it from a backup, or remove it and take over the groups and users as after a purge:

```sh
mv /var/lib/hamstor/accounts.json /root/
```

## Log

Every attempt is one entry in the audit log: `user.create`, `user.update`, `user.delete`, `user.adopt`, `user.smb_password`, `user.smb_disable`, `user.smb_enable`, `user.smb_remove`, `group.create`, `group.delete`, `group.adopt`, and for each member `group.member.add` or `group.member.remove`. A request that was refused is logged with the reason (changes of members as `group.members`).

```sh
journalctl -u hamstor -g 'action=(user|group)\.'
```

## API

All endpoints need a session; `POST` also the CSRF header (see [`AUTH.md`](AUTH.md)).

| Endpoint | Purpose |
|---|---|
| `GET /api/accounts` | Users and groups |
| `POST /api/accounts/users/{create,update,delete,adopt,smb-password,smb-disable,smb-enable}` | Change a user |
| `POST /api/accounts/groups/{create,members,delete,adopt}` | Change a group |

The body names the account in `name`; the other fields are `display_name`, `number`, `add` and `remove` (members) and `password` (only for `smb-password`). With `"dry_run": true` nothing is changed and the answer is the preview: number, commands, warnings and, for deleting, the files. Otherwise `"confirm": true` is needed, for deleting also the name again in `confirm_name`, and if there were warnings about the number `"number_confirmed": true`. One change runs at a time.

## Not included yet

Home datasets, a password policy, and more; see "Future extensions" in [`REQUIREMENTS.md`](https://github.com/hamstor-nas/hamstor/blob/main/docs/REQUIREMENTS.md).
