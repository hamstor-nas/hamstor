#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-only
#
# Prints a Debian-valid package version derived from git:
#   tag vX.Y.Z on HEAD            -> X.Y.Z
#   N commits after tag vX.Y.Z    -> X.Y.Z+N.gHASH
#   no vX.Y.Z tag yet             -> 0.0.0+gitN.gHASH (N = number of commits)
#   uncommitted changes           -> "~dirty" appended (sorts before the clean build)
set -eu

hash=$(git rev-parse --short=7 HEAD)
if desc=$(git describe --tags --long --match 'v[0-9]*' 2>/dev/null); then
	# desc looks like v1.2.3-4-gabcdef0
	base=${desc%-*-g*}
	base=${base#v}
	count=${desc%-g*}
	count=${count##*-}
	if [ "$count" = 0 ]; then
		version=$base
	else
		version="$base+$count.g$hash"
	fi
else
	version="0.0.0+git$(git rev-list --count HEAD).g$hash"
fi
if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
	version="$version~dirty"
fi

# Debian versions: digits first, then letters, digits, . + ~ only.
case $version in
[0-9]*) ;;
*) echo "version.sh: invalid version '$version'" >&2; exit 1 ;;
esac
if printf '%s' "$version" | grep -q '[^A-Za-z0-9.+~]'; then
	echo "version.sh: invalid version '$version'" >&2
	exit 1
fi
printf '%s\n' "$version"
