# Releasing hamstor

This is the procedure for the maintainer. A release is a git tag `vX.Y.Z` ([Semantic Versioning](https://semver.org/); the first one is `v0.1.0`) and four files on a GitHub Release:

| File | What it is |
|---|---|
| `hamstor_X.Y.Z_amd64.deb` | the Debian package, built in a clean Debian 13 container |
| `hamstor_X.Y.Z_amd64.deb.buildinfo` | how the package was built (commit, base image, tool versions), so that others can check the build; see [The .buildinfo file](#the-buildinfo-file) |
| `SHA256SUMS` | the SHA-256 checksums of the package and the `.buildinfo` file |
| `SHA256SUMS.minisig` | the minisign signature of `SHA256SUMS`, so it covers both |

There is no APT repository for now: users download the package, check it with `verify.sh` and install it with `apt install ./hamstor_X.Y.Z_amd64.deb` (see [INSTALL.md](INSTALL.md#verify-the-download)).

The tools are in `packaging/release/`:

| File | Use |
|---|---|
| `build-in-container.sh` | builds the package in a Debian 13 amd64 container (podman) |
| `Containerfile` | the build environment: Debian 13 with the build tools from Debian |
| `sign.sh` | writes `dist/SHA256SUMS` and signs it with minisign |
| `verify.sh` | checks a download: signature, then checksum (for users) |
| `hamstor-minisign.pub` | the public key, key ID `E83DE8E472B20DA9` |

Everything runs on Debian 13 amd64 with `podman`, `minisign` and `git`:

```sh
sudo apt install podman minisign git
```

## One-time setup: the signing key

Done for the current key (key ID `E83DE8E472B20DA9`); the steps stay here for a new key (see [Rotating the key](#rotating-the-key)).

The secret key is kept offline, passphrase-protected, with a backup. It is never copied into the repository, a VM, a container, a CI system or a cloud folder, and the passphrase is never written into a file, a script or a log. `sign.sh` refuses a key inside the repository or one that others can read. `<key file>` below stands for the secret key, outside of the repository; `sign.sh` takes it from the environment variable `HAMSTOR_MINISIGN_KEY`, has no default for it and stops if it is not set.

1. Create the key pair. minisign asks for the passphrase twice; choose a long one and keep it in a password manager.

   ```sh
   minisign -G -p hamstor-minisign.pub -s <key file>
   chmod 600 <key file>
   ```

   Never use `-W` (a key without a passphrase).

2. Put the public key into the repository: replace `packaging/release/hamstor-minisign.pub` with the new `hamstor-minisign.pub` (two lines: a comment with the key ID, and the key). Commit it on a branch and merge it through a pull request like any other change.

3. Publish the key where users find it independently of the download: in [INSTALL.md](INSTALL.md#verify-the-download) and in the README. Publish the one-line public key in the repository README and on the organization profile, because the copy inside the package is not an independent trust anchor. The package ships it as `/usr/share/hamstor/hamstor-minisign.pub` (`build.sh` leaves out a file containing `PLACEHOLDER`), for checking later updates only.

4. Back it up (the key file is encrypted with the passphrase) and keep the passphrase separate from the backup. Check the backup once: sign a test file with the key from the backup and verify it with the public key:

   ```sh
   echo test >/tmp/t && minisign -S -s <backup of the key file> -m /tmp/t && minisign -V -p hamstor-minisign.pub -m /tmp/t
   ```

### Rotating the key

Rotate the key if it may be compromised (key file or backup lost or stolen, passphrase seen by others), if it is lost, or after some years.

- **Planned rotation, old key still safe:** create a new key pair as above, in a file of its own, sign the new public key with the old key (`minisign -S -s <old key file> -m hamstor-minisign.pub.new`), and publish the new key with that signature in the repository and the release notes. Replace `packaging/release/hamstor-minisign.pub`, INSTALL.md and the README; the next release is signed with the new key and ships it. Then retire the old key and its backups.
- **Key compromised:** stop signing with it at once. Announce in the README, INSTALL.md and on the GitHub Releases page that releases signed with the old key after a given date must not be trusted. Create a new key, publish it through the repository (not through a release), and sign the next release with it. Users have to take the new key from the repository; there is no automatic way to trust it.
- **Key lost, not compromised:** like a compromise, but releases signed before are still fine.

## Before a release

- `main` contains everything for the release, merged through pull requests; `make lint` and `make test` pass.
- `CHANGELOG.md`: rename `## [Unreleased]` to `## [X.Y.Z] - YYYY-MM-DD` and add a new empty `## [Unreleased]` above it (in a pull request, before the tag).
- `Makefile`: `MAINTAINER` (`hamstor project <hamstor@posteo.org>`) and `HOMEPAGE` (`https://github.com/hamstor-nas/hamstor`) are still right. They are set there and nowhere else.
- The GitHub repository is public, so that the homepage and the links in the installed documents work.
- `packaging/release/hamstor-minisign.pub` is the real public key (the container build refuses a release with the placeholder).

## Release steps

In these steps, `X.Y.Z` stands for the version being released.

1. **Clean tree on an up-to-date `main`:**

   ```sh
   git switch main && git pull --ff-only
   git status            # must show nothing to commit, no untracked files
   ```

2. **Tag** (annotated; `git tag -s` for a signed tag is fine, too). Do not push it yet:

   ```sh
   git tag -a vX.Y.Z -m "hamstor X.Y.Z"
   ```

3. **Build in the container.** `HAMSTOR_REFRESH=1` builds the build image again with the newest Debian packages (security updates of the build tools):

   ```sh
   HAMSTOR_REFRESH=1 packaging/release/build-in-container.sh
   ```

   It refuses a tree with changes or untracked files, a tag that is not annotated or not `vMAJOR.MINOR.PATCH`, and the placeholder key. It clones HEAD, runs the Go and frontend tests and builds `dist/hamstor_X.Y.Z_amd64.deb` and `dist/hamstor_X.Y.Z_amd64.deb.buildinfo` (see [What the build does](#what-the-build-does)).

   Optional: run it a second time without `HAMSTOR_REFRESH`; the SHA-256 of the package must be the same as in the `.buildinfo` file. The second run reuses the build image of the first (it does not run `podman build` while the image exists), so `build_image_id` stays the same; the log shows which image ID is used.

4. **Lintian:** `lintian -EvIL +pedantic dist/hamstor_X.Y.Z_amd64.deb` must show nothing but the known notes (see [Lintian](#lintian)).

5. **Install test** on a clean Debian 13 VM (not the build machine): copy the package, `apt install ./hamstor_X.Y.Z_amd64.deb`, check that the service runs (`systemctl status hamstor`, `curl -k https://localhost:8443/api/health` shows the version), sign in with a member of `hamstor-admin`, then `apt purge hamstor` and check that `/etc/hamstor` and `/var/lib/hamstor` are gone.

6. **Sign.** minisign asks for the passphrase in the terminal; type it there and nowhere else. Do not run this under `script`, in a CI job or with its output captured:

   ```sh
   HAMSTOR_MINISIGN_KEY=<key file> packaging/release/sign.sh X.Y.Z
   ```

   Before anything is signed, it checks the `.buildinfo` file and **stops with a clear message** if it does not belong to the package (name or SHA-256), has a line that `build-in-container.sh` does not write, or contains a trace of this machine: its host name (short or full), the user name, the home directory, the repository path, `/home/`, `/root` or `/tmp/` (see [The .buildinfo file](#the-buildinfo-file)). For a release the `.buildinfo` file must be there and name the tag. Old `SHA256SUMS` files are deleted first, so a refused run leaves nothing to upload.

   It then writes `dist/SHA256SUMS` (the package and the `.buildinfo` file) and `dist/SHA256SUMS.minisig` with the trusted comment `hamstor X.Y.Z: SHA256SUMS of hamstor_X.Y.Z_amd64.deb and hamstor_X.Y.Z_amd64.deb.buildinfo`, and checks both with the public key from the repository.

7. **Verify like a user:**

   ```sh
   packaging/release/verify.sh dist
   ```

8. **Push the tag:** `git push origin vX.Y.Z`.

9. **GitHub Release** on `github.com/hamstor-nas/hamstor` (public by then): create a release for the tag `vX.Y.Z`, title `hamstor X.Y.Z`, notes from the `CHANGELOG.md` section of the version, and upload exactly the four files. With the GitHub CLI:

   ```sh
   gh release create vX.Y.Z --verify-tag --prerelease --title "hamstor X.Y.Z" --notes-file notes.md \
       dist/hamstor_X.Y.Z_amd64.deb dist/hamstor_X.Y.Z_amd64.deb.buildinfo \
       dist/SHA256SUMS dist/SHA256SUMS.minisig
   ```

   The flag `--prerelease` applies to versions before 1.0 and is dropped from 1.0 on.

   Upload the `.buildinfo` file exactly as `sign.sh` checked and signed it; do not edit it afterwards (the checksum would no longer match).

10. **Post-release check:** in an empty directory, download the four files from the release page (`curl -LO …`), run `verify.sh -p <public key from the repository> .` (it must show `OK` for the package and the `.buildinfo` file), install the package on a clean Debian 13 VM and check the version in `/api/health`. Check that the tag on GitHub points to the commit in the `.buildinfo` file.

## What the build does

`build-in-container.sh`:

1. builds only the committed HEAD: it clones the repository (with its tags) into `dist/container/src`; uncommitted changes are never part of a package (for development builds it warns about them);
2. builds the image `localhost/hamstor-build:trixie` from `Containerfile` if it does not exist yet or `HAMSTOR_REFRESH=1` is set, and otherwise uses the existing one as it is (base image `docker.io/library/debian:trixie`, override with `HAMSTOR_BASE_IMAGE`; Debian packages: `golang-go`, `nodejs`, `npm`, `gcc`, `libc6-dev`, `libpam0g-dev`, `make`, `git`, `binutils`, `xz-utils`, `ca-certificates`, `tzdata`);
3. fetches the npm packages with `npm ci`, pinned by `web/package-lock.json`;
4. runs `make test` and `make deb` with `--network=none`, `SOURCE_DATE_EPOCH` set to the commit time, `TZ=UTC`, `GOTOOLCHAIN=local` (no Go download) and `GOFLAGS=-mod=readonly`;
5. copies the package to `dist/` and writes the `.buildinfo` file: SHA-256, commit, tag, `SOURCE_DATE_EPOCH`, base image and its digest, build image ID, and the versions of Go, Node.js, npm and the build packages.

**Network** is needed only for step 2 (base image from the registry, Debian packages from deb.debian.org) and step 3 (npm registry). The backend has no Go modules besides the standard library. Tests and the build itself run without network.

**Reproducibility:** with the same commit and the same build image, the package is identical byte for byte (two builds of the same commit gave the same SHA-256). The package version, the Debian changelog date and all file times come from git; Go builds with `-trimpath`; `gzip -n`, `xz` and `ar` are deterministic; `Installed-Size` is counted from the file sizes. A rebuild later with a newer build image (newer Go, Node.js or gcc from Debian) can give a different binary; the `.buildinfo` file records which versions were used. Pinning the base image by digest (`HAMSTOR_BASE_IMAGE=docker.io/library/debian@sha256:…`) does not pin the Debian packages installed on top; an exact rebuild of an old release would need the package versions from snapshot.debian.org, which the script does not do.

**Development builds:** on any commit without a release tag the package gets the git-based version from `packaging/deb/version.sh` (for example `X.Y.Z+3.gabc1234`). `make deb` on the development machine still works for quick tests; release packages come only from the container.

## The .buildinfo file

`build-in-container.sh` writes it next to the package; it is uploaded with the release and covered by the signature. It holds exactly these lines, in this order, and nothing else:

| Line | Example | Meaning |
|---|---|---|
| `package:` | `hamstor_X.Y.Z_amd64.deb` | the package it describes |
| `sha256:` | 64 hex digits | the package's SHA-256 |
| `commit:` | 40 hex digits | the git commit that was built |
| `tag:` | `vX.Y.Z` or `none` | the release tag on that commit |
| `source_date_epoch:` | `1797457166` | the commit time, used for all times in the package |
| `base_image:` | `docker.io/library/debian:trixie` | the base image name |
| `base_image_digest:` | `sha256:…` | the exact base image |
| `build_image_id:` | 64 hex digits | the ID of the local build image (base image plus Debian packages) |
| `go version …` | `go version go1.24.4 linux/amd64` | Go |
| `node …`, `npm …` | `node v20.19.2`, `npm 9.2.0` | Node.js and npm |
| `<package> <version>` | `gcc 4:14.2.0-1` | one line per Debian build package (`binutils`, `dpkg`, `gcc`, `git`, `golang-1.24-go`, `golang-go`, `libc6`, `libc6-dev`, `libpam0g-dev`, `make`, `nodejs`, `npm`, `tzdata`, `xz-utils`) |

There is no host name, user name, path, time of the build or other trace of the build machine in it. `sign.sh` checks every line against these forms (the base image only as `docker.io/library/debian…`, so that a private registry name cannot slip in) and, in addition, looks for the host name, user name, home directory and repository path of the machine it runs on. A user can rebuild the commit with the same base image digest and compare the SHA-256 (see [Reproducibility](#what-the-build-does)); `verify.sh` checks that the `.buildinfo` file belongs to the package when it was downloaded.

## Lintian

`lintian -EvIL +pedantic` on the package shows these, by decision:

| Tag | Level | Handling | Why |
|---|---|---|---|
| `dir-or-file-in-opt`, `missing-intermediate-directory [opt/]` | error, warning | fixed | The package installs nothing under `/opt`: the program is in `/usr/lib/hamstor`, configuration and state in `/etc/hamstor` and `/var/lib/hamstor` ([REQUIREMENTS.md](REQUIREMENTS.md), "Install paths"). `build.sh` stops if anything under `/opt` gets into the package. |
| `executable-in-usr-lib [usr/lib/hamstor/hamstor]` | experimental | overridden | The program is started by systemd, not by users, so it is not in `PATH` (owner's decision). Debian Policy 9.1.1 and the FHS allow internal programs in `/usr/lib/<package>`. |
| `package-contains-upstream-installation-documentation [INSTALL.md]` | warning | overridden | `INSTALL.md` is the operating guide (paths, service, ports, verifying a download, removal), not build instructions; the systemd unit and the install messages point to it. |
| `command-with-path-in-maintainer-script` (2×, `zpool`, `smartctl` in `postinst`) | warning | fixed | `postinst` uses `command -v`. |
| `binary-has-unneeded-section .comment` | info | stays | Compiler notes from the cgo part (PAM); harmless. Removing it would make the binary of `make build` and of the package differ. |
| `spelling-error-in-binary allows to` | experimental | fixed | One English UI text reworded. |
| `spelling-error-in-binary Programm` | experimental | stays | German UI text, correct in German. |
| `spelling-error-in-binary octects` | experimental | stays | In the Go standard library, not in hamstor's code. |

The overrides are in `packaging/deb/lintian-overrides`, each with its reason.

## Package metadata

- `Maintainer` and `Homepage`: the variables `MAINTAINER` and `HOMEPAGE` in the `Makefile`, the only place they are set. `packaging/deb/build.sh` puts them into the control file (`Maintainer`, `Homepage`), the Debian changelog and `debian/copyright` (`Upstream-Contact`, `Source`). If `HOMEPAGE` is set empty, the package has no Homepage and no Source field.
- `debian/copyright` (`/usr/share/doc/hamstor/copyright`) is written by `packaging/deb/copyright.sh` in the DEP-5 format: `AGPL-3.0-only` with the unchanged FSF text from `LICENSE`, and for the binary also the Go standard library (license "Go") and Svelte (MIT), whose texts are taken from the versions used for the build. See [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md).
- `/usr/share/doc/hamstor/` contains the user documents: the README, the files of `docs/` except the developer documents `REQUIREMENTS.md` and `RELEASING.md`, the third-party notices, the changelog and the copyright file. They lie flat in one directory, so links between them are relative (`INSTALL.md`), and everything else (the README's links, the developer documents, source files, `LICENSE`) is linked with an absolute GitHub URL (`https://github.com/hamstor-nas/hamstor/blob/main/...`); these work once the repository is public.
