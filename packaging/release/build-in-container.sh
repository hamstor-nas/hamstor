#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-only
#
# Builds the Debian package of hamstor in a clean Debian 13 amd64 container
# with podman. See docs/RELEASING.md.
#
# Usage: packaging/release/build-in-container.sh
#
# What is built is always a fresh clone of the committed HEAD, never the
# working tree. On a release tag (vX.Y.Z on HEAD) the working tree must be
# clean, the tag annotated and the real public key in place; the package
# is then dist/hamstor_X.Y.Z_amd64.deb.
# Other commits give the git-based development version.
#
# Network is used only to fetch the base image and the Debian packages
# (podman build) and the npm packages (npm ci). Tests and the build itself
# run with --network=none. SOURCE_DATE_EPOCH is the commit time.
#
# Environment:
#   HAMSTOR_BASE_IMAGE  base image (default docker.io/library/debian:trixie)
#   HAMSTOR_REFRESH=1   build the build image again from scratch (newest
#                       base image and Debian packages); do this for a release
set -eu

die() {
	echo "build-in-container: $*" >&2
	exit 1
}

command -v podman >/dev/null 2>&1 || die "podman not found (apt install podman)"
command -v git >/dev/null 2>&1 || die "git not found"
top=$(git rev-parse --show-toplevel) || die "not in a git repository"
cd "$top"

BASE=${HAMSTOR_BASE_IMAGE:-docker.io/library/debian:trixie}
IMAGE=localhost/hamstor-build:trixie
WORK=dist/container
SRC=$WORK/src

commit=$(git rev-parse HEAD)
tag=$(git describe --exact-match --tags --match 'v[0-9]*' HEAD 2>/dev/null || true)
dirty=$(git status --porcelain)
if [ -n "$tag" ]; then
	printf '%s\n' "$tag" | grep -Eq '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' ||
		die "release tag '$tag' is not vMAJOR.MINOR.PATCH"
	[ "$(git cat-file -t "refs/tags/$tag")" = tag ] || die "release tag '$tag' is not annotated (git tag -a)"
	if [ -n "$dirty" ]; then
		printf '%s\n' "$dirty" >&2
		die "refusing to build release $tag: the working tree is not clean"
	fi
	if grep -q PLACEHOLDER packaging/release/hamstor-minisign.pub; then
		die "refusing to build release $tag: packaging/release/hamstor-minisign.pub is still the placeholder"
	fi
	echo "release build of $tag ($commit)"
else
	[ -z "$dirty" ] || echo "build-in-container: warning: uncommitted changes are NOT built; building commit $commit" >&2
	echo "development build of $commit"
fi
epoch=$(git log -1 --format=%ct "$commit")

# A clean clone with the tags (version.sh needs them).
rm -rf "$WORK"
mkdir -p "$WORK"
git clone --quiet --no-local "$top" "$SRC"
git -C "$SRC" -c advice.detachedHead=false checkout --quiet "$commit"
version=$(cd "$SRC" && sh packaging/deb/version.sh)
if [ -n "$tag" ] && [ "$version" != "${tag#v}" ]; then
	die "version $version does not match tag $tag"
fi
echo "package version $version, SOURCE_DATE_EPOCH=$epoch"

# Build image (network). Without HAMSTOR_REFRESH an existing image is used
# as it is: podman build could pick older cached layers and give another
# image than the one of the previous build.
if [ "${HAMSTOR_REFRESH:-}" = 1 ]; then
	podman build --pull=always --no-cache --build-arg "BASE=$BASE" -t "$IMAGE" -f packaging/release/Containerfile packaging/release
elif podman image exists "$IMAGE"; then
	echo "build image $IMAGE exists; not building it again (HAMSTOR_REFRESH=1 does)"
else
	podman build --pull=missing --build-arg "BASE=$BASE" -t "$IMAGE" -f packaging/release/Containerfile packaging/release
fi
echo "build image $IMAGE, id $(podman image inspect --format '{{.Id}}' "$IMAGE")"

run() {
	podman run --rm --volume "$top/$SRC:/src:Z" --workdir /src \
		--env HOME=/tmp --env TZ=UTC --env LC_ALL=C.UTF-8 \
		--env GOTOOLCHAIN=local --env GOFLAGS=-mod=readonly \
		--env GOCACHE=/tmp/go-cache --env GOPATH=/tmp/go \
		--env npm_config_update_notifier=false --env npm_config_fund=false --env npm_config_audit=false \
		--env "SOURCE_DATE_EPOCH=$epoch" \
		"$@"
}

# npm packages (network), pinned by web/package-lock.json.
run "$IMAGE" make web/node_modules/.package-lock.json

# Tests and package, without network.
run --network=none "$IMAGE" sh -c '
	set -e
	make test
	make deb
	{
		go version
		echo "node $(node --version)"
		echo "npm $(npm --version)"
		dpkg-query -W -f "\${Package} \${Version}\n" golang-go "golang-$(go env GOVERSION | sed "s/^go\([0-9]*\.[0-9]*\).*/\1/")-go" \
			nodejs npm gcc libc6 libc6-dev libpam0g-dev make git binutils dpkg xz-utils tzdata
	} >dist/buildenv.txt
'

deb=hamstor_${version}_amd64.deb
[ -f "$SRC/dist/$deb" ] || die "$SRC/dist/$deb was not built"
cp "$SRC/dist/$deb" "dist/$deb"
{
	echo "package: $deb"
	echo "sha256: $(sha256sum "dist/$deb" | cut -d' ' -f1)"
	echo "commit: $commit"
	echo "tag: ${tag:-none}"
	echo "source_date_epoch: $epoch"
	echo "base_image: $BASE"
	echo "base_image_digest: $(podman image inspect --format '{{.Digest}}' "$BASE")"
	echo "build_image_id: $(podman image inspect --format '{{.Id}}' "$IMAGE")"
	cat "$SRC/dist/buildenv.txt"
} >"dist/$deb.buildinfo"
rm -rf "$WORK"
echo "dist/$deb"
echo "dist/$deb.buildinfo"
