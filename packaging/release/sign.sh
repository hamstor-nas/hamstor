#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-only
#
# Writes dist/SHA256SUMS for one package and its .buildinfo file and signs
# it with minisign (dist/SHA256SUMS.minisig). For the maintainer; see
# docs/RELEASING.md. The .buildinfo file is uploaded with the release, so it
# is checked first for traces of the build machine.
#
# Usage: HAMSTOR_MINISIGN_KEY=<key file> packaging/release/sign.sh <version>
#
# Environment:
#   HAMSTOR_MINISIGN_KEY  secret key (required, there is no default)
#   HAMSTOR_MINISIGN_PUB  public key to check the signature with
#                         (default packaging/release/hamstor-minisign.pub)
#
# The key's passphrase is asked for by minisign itself, on the terminal.
# This script never reads, prints or stores it, and does not redirect
# minisign's input or output. The secret key must not be inside the
# repository.
set -eu

die() {
	echo "sign: $*" >&2
	exit 1
}

[ $# -eq 1 ] || die "usage: HAMSTOR_MINISIGN_KEY=<key file> $0 <version>"
version=$1
printf '%s\n' "$version" | grep -Eq '^[0-9][A-Za-z0-9.+~]*$' || die "invalid version '$version'"

command -v minisign >/dev/null 2>&1 || die "minisign not found (apt install minisign)"
command -v sha256sum >/dev/null 2>&1 || die "sha256sum not found"
top=$(git rev-parse --show-toplevel) || die "not in a git repository"
# Paths from the environment are relative to where the script was started.
KEY=${HAMSTOR_MINISIGN_KEY:-}
[ -z "$KEY" ] || KEY=$(realpath -m -- "$KEY")
PUB=$(realpath -m -- "${HAMSTOR_MINISIGN_PUB:-$top/packaging/release/hamstor-minisign.pub}")
cd "$top"

deb=hamstor_${version}_amd64.deb
# Old results first, so that a refused run leaves nothing to upload.
rm -f dist/SHA256SUMS dist/SHA256SUMS.minisig

[ -n "$KEY" ] || die "no secret key given: set HAMSTOR_MINISIGN_KEY=<key file> (see docs/RELEASING.md)"
[ -f "dist/$deb" ] || die "dist/$deb not found"
info=$deb.buildinfo
# A release (X.Y.Z) must come from the container build of its tag.
if printf '%s\n' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
	[ -f "dist/$info" ] || die "dist/$info not found: build releases with build-in-container.sh"
	grep -qx "tag: v$version" "dist/$info" || die "dist/$info is not from tag v$version"
fi

# The .buildinfo file is published: it may hold only the fields that
# build-in-container.sh writes, and nothing of this machine.
if [ -f "dist/$info" ]; then
	grep -qx "package: $deb" "dist/$info" || die "dist/$info does not belong to $deb"
	grep -qx "sha256: $(sha256sum "dist/$deb" | cut -d' ' -f1)" "dist/$info" ||
		die "dist/$deb is not the file that build-in-container.sh built (sha256 differs from dist/$info)"
	bad=$(grep -nEv \
		-e '^package: hamstor_[0-9][A-Za-z0-9.+~]*_amd64\.deb$' \
		-e '^sha256: [0-9a-f]{64}$' \
		-e '^commit: [0-9a-f]{40}$' \
		-e '^tag: (none|v[0-9]+\.[0-9]+\.[0-9]+)$' \
		-e '^source_date_epoch: [0-9]+$' \
		-e '^base_image: docker\.io/library/debian(:[a-z0-9._-]+)?(@sha256:[0-9a-f]{64})?$' \
		-e '^base_image_digest: sha256:[0-9a-f]{64}$' \
		-e '^build_image_id: [0-9a-f]{64}$' \
		-e '^go version go[0-9.]+ linux/amd64$' \
		-e '^node v[0-9.]+$' \
		-e '^npm [0-9.]+$' \
		-e '^[a-z0-9][a-z0-9.+-]* [0-9][A-Za-z0-9.+~:-]*$' \
		"dist/$info" || true)
	if [ -n "$bad" ]; then
		printf '%s\n' "$bad" >&2
		die "dist/$info has lines that build-in-container.sh does not write (shown above); it is not uploaded like this"
	fi
	# Names of this machine, also where a field could hold them. The base
	# image line is fixed by the pattern above and may contain "debian".
	for trace in "$(hostname -s 2>/dev/null || true)" "$(hostname -f 2>/dev/null || true)" \
		"$(id -un)" "$HOME" "$top" /home/ /root /tmp/; do
		[ -n "$trace" ] || continue
		if grep -v '^base_image: ' "dist/$info" | grep -qiwF -- "$trace"; then
			die "dist/$info contains a trace of this machine ($trace); it is not uploaded like this"
		fi
	done
fi

[ -f "$KEY" ] || die "secret key $KEY not found (see docs/RELEASING.md, one-time key setup)"
keypath=$KEY
case $keypath in
"$top"/*) die "the secret key must not be inside the repository" ;;
esac
mode=$(stat -c %a "$keypath")
case $mode in
600 | 400) ;;
*) die "$KEY has mode $mode; it must be readable by its owner only (chmod 600)" ;;
esac

[ -f "$PUB" ] || die "public key $PUB not found"
if grep -q PLACEHOLDER "$PUB"; then
	die "$PUB is still the placeholder: put the real public key there first (docs/RELEASING.md)"
fi

cd dist
if [ -f "$info" ]; then
	sha256sum "$deb" "$info" >SHA256SUMS
	comment="hamstor $version: SHA256SUMS of $deb and $info"
else
	sha256sum "$deb" >SHA256SUMS
	comment="hamstor $version: SHA256SUMS of $deb"
fi
echo "Signing dist/SHA256SUMS with $KEY; minisign asks for the passphrase."
minisign -S -s "$keypath" -m SHA256SUMS -t "$comment"

# Check the result as a user would.
cd "$top"
minisign -V -q -p "$PUB" -m dist/SHA256SUMS || die "the signature does not verify with $PUB (wrong key?)"
(cd dist && sha256sum -c --strict SHA256SUMS) || die "SHA256SUMS does not match"
echo "dist/$deb"
[ ! -f "dist/$info" ] || echo "dist/$info"
echo "dist/SHA256SUMS"
echo "dist/SHA256SUMS.minisig"
