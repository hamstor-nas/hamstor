#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-only
#
# Builds the Debian package with dpkg-deb (no debhelper).
# Layout: the program in /usr/lib/hamstor, the PAM file, the systemd unit and
# the documents. /etc/hamstor and /var/lib/hamstor are not in the package:
# postinst and the systemd unit create them (root:root, 0700), postrm
# removes them on purge.
# Usage: packaging/deb/build.sh <version> <binary> <output dir> <maintainer> [<homepage>]
# The maintainer and the homepage are set in one place: the Makefile.
# Run from the repository root (make deb does that).
set -eu

VERSION=$1
BINARY=$2
OUT=$3
MAINTAINER=$4
HOMEPAGE=${5:-}

PKG=hamstor
ROOT="$OUT/build/${PKG}_${VERSION}_amd64"
DEB="$OUT/${PKG}_${VERSION}_amd64.deb"
DOC="$ROOT/usr/share/doc/$PKG"

rm -rf "$ROOT"
mkdir -p "$ROOT/DEBIAN" "$ROOT/usr/lib/$PKG" "$ROOT/etc/pam.d" \
	"$ROOT/usr/lib/systemd/system" "$DOC" "$ROOT/usr/share/lintian/overrides"

# Files. Modes are set explicitly; owner and group become root:root via
# dpkg-deb --root-owner-group, so no fakeroot is needed.
install -m 0755 "$BINARY" "$ROOT/usr/lib/$PKG/hamstor"
install -m 0644 packaging/pam.d/hamstor "$ROOT/etc/pam.d/hamstor"
install -m 0644 packaging/systemd/hamstor.service "$ROOT/usr/lib/systemd/system/hamstor.service"
# The user documents: README, the third-party notices and docs/, flat in
# $DOC, without the developer documents REQUIREMENTS.md and RELEASING.md.
install -m 0644 README.md THIRD_PARTY_NOTICES.md "$DOC/"
for f in docs/*.md; do
	case ${f#docs/} in
	REQUIREMENTS.md | RELEASING.md) ;;
	*) install -m 0644 "$f" "$DOC/" ;;
	esac
done
install -m 0644 packaging/deb/lintian-overrides "$ROOT/usr/share/lintian/overrides/$PKG"
# The release public key, so that later updates can be checked with it
# (docs/REQUIREMENTS.md, "Signing key"); not while it is the placeholder.
PUBKEY=packaging/release/hamstor-minisign.pub
if ! grep -q PLACEHOLDER "$PUBKEY"; then
	install -D -m 0644 "$PUBKEY" "$ROOT/usr/share/$PKG/hamstor-minisign.pub"
fi
gzip -9n -c CHANGELOG.md >"$DOC/changelog.gz"
# Minimal Debian changelog: one entry for this build, dated with the
# commit time (reproducible). The changes are in changelog.gz.
COMMIT=$(git rev-parse --short=7 HEAD)
DATE=$(LC_ALL=C date -u -R -d "@${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct)}")
printf '%s (%s) unstable; urgency=medium\n\n  * Built from git commit %s. Changes: see changelog.gz.\n\n -- %s  %s\n' \
	"$PKG" "$VERSION" "$COMMIT" "$MAINTAINER" "$DATE" | gzip -9n >"$DOC/changelog.Debian.gz"
chmod 0644 "$DOC/changelog.gz" "$DOC/changelog.Debian.gz"

# Machine-readable copyright file (DEP-5) with the full license texts
# (the AGPL is not in /usr/share/common-licenses) and those of the
# third-party code in the binary.
sh packaging/deb/copyright.sh "$MAINTAINER" "$HOMEPAGE" >"$DOC/copyright"
chmod 0644 "$DOC/copyright"

# Control files.
install -m 0755 packaging/deb/postinst packaging/deb/prerm packaging/deb/postrm "$ROOT/DEBIAN/"
install -m 0644 packaging/deb/conffiles "$ROOT/DEBIAN/conffiles"
# Installed-Size in KiB as dpkg-gencontrol counts it (each file rounded
# up to 1 KiB, 1 KiB per directory), not du: du depends on the file system.
SIZE=$(cd "$ROOT" && find . -path ./DEBIAN -prune -o \( -type f -printf 'f %s\n' \) -o \( -type d -printf 'd\n' \) |
	awk '$1 == "f" { s += int(($2 + 1023) / 1024) } $1 == "d" { s += 1 } END { print s }')
sed -e "s|@VERSION@|$VERSION|" -e "s|@MAINTAINER@|$MAINTAINER|" -e "s|@INSTALLED_SIZE@|$SIZE|" \
	packaging/deb/control.in >"$ROOT/DEBIAN/control"
if [ -n "$HOMEPAGE" ]; then
	# Before Description, whose continuation lines end the file.
	sed -i "/^Description:/i Homepage: $HOMEPAGE" "$ROOT/DEBIAN/control"
fi
chmod 0644 "$ROOT/DEBIAN/control"
(cd "$ROOT" && find . -path ./DEBIAN -prune -o -type f -print | sed 's|^\./||' | LC_ALL=C sort | xargs md5sum) \
	>"$ROOT/DEBIAN/md5sums"
chmod 0644 "$ROOT/DEBIAN/md5sums"

find "$ROOT" -type d -exec chmod 0755 {} +
dpkg-deb --root-owner-group -Zxz --build "$ROOT" "$DEB" >/dev/null

# Debian Policy: nothing under /opt, and the directories of the service are
# made at run time, not shipped.
if dpkg-deb --contents "$DEB" | awk '{print $6}' | grep -E '^\./(opt|etc/hamstor|var)/'; then
	echo "build.sh: the package must not contain the paths above" >&2
	exit 1
fi
echo "$DEB"
