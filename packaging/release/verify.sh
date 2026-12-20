#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-only
#
# Checks a downloaded hamstor release before it is installed: first the
# minisign signature of SHA256SUMS, then the checksums of the package and,
# if it was downloaded, of its .buildinfo file.
#
# Usage: verify.sh [-p <public key>] [<directory>]
#
#   <directory>  where hamstor_<version>_amd64.deb, SHA256SUMS and
#                SHA256SUMS.minisig are (default: the current directory);
#                hamstor_<version>_amd64.deb.buildinfo is checked too if it
#                is there (it records how the package was built)
#   -p           the hamstor public key (default: hamstor-minisign.pub
#                next to this script). Take it from the hamstor repository
#                or documentation, never from the same place as the
#                download it is meant to check.
#
# Needs minisign and sha256sum (apt install minisign).
set -eu

die() {
	echo "verify: $*" >&2
	exit 1
}

pub=$(dirname -- "$0")/hamstor-minisign.pub
if [ "${1:-}" = -p ]; then
	[ $# -ge 2 ] || die "usage: $0 [-p <public key>] [<directory>]"
	pub=$2
	shift 2
fi
[ $# -le 1 ] || die "usage: $0 [-p <public key>] [<directory>]"
dir=${1:-.}

command -v minisign >/dev/null 2>&1 || die "minisign not found (apt install minisign)"
command -v sha256sum >/dev/null 2>&1 || die "sha256sum not found"
[ -f "$pub" ] || die "public key $pub not found"
grep -q PLACEHOLDER "$pub" && die "$pub is a placeholder, not the hamstor public key"
pub=$(realpath -- "$pub")
cd -- "$dir" || die "cannot open $dir"
[ -f SHA256SUMS ] || die "SHA256SUMS not found in $dir"
[ -f SHA256SUMS.minisig ] || die "SHA256SUMS.minisig not found in $dir"

# 1. The signature: SHA256SUMS is what the maintainer signed.
minisign -V -p "$pub" -m SHA256SUMS || die "BAD SIGNATURE: do not install"

# 2. Only plain hamstor package and .buildinfo names, so that sha256sum
#    reads nothing else.
if grep -Evq '^[0-9a-f]{64}  hamstor_[0-9][A-Za-z0-9.+~]*_amd64\.deb(\.buildinfo)?$' SHA256SUMS; then
	die "SHA256SUMS has an unexpected line: do not install"
fi
grep -Eq '_amd64\.deb$' SHA256SUMS || die "SHA256SUMS lists no package: do not install"

# 3. Every package listed must be there; a .buildinfo file only if it was
#    downloaded. Everything that is there must match.
while read -r _ name; do
	case $name in
	*.deb) [ -f "$name" ] || die "$name is listed in SHA256SUMS but not here" ;;
	esac
done <SHA256SUMS
sha256sum -c --strict --ignore-missing SHA256SUMS || die "CHECKSUM MISMATCH: do not install"

# 4. A .buildinfo file must describe the package next to it.
while read -r _ name; do
	case $name in
	*.deb.buildinfo)
		[ -f "$name" ] || continue
		deb=${name%.buildinfo}
		grep -qx "package: $deb" "$name" && grep -qx "sha256: $(sha256sum "$deb" | cut -d' ' -f1)" "$name" ||
			die "$name does not describe $deb: do not install"
		;;
	esac
done <SHA256SUMS
echo "OK: signature and checksum are valid."
