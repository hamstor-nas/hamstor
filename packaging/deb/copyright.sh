#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-only
#
# Prints the machine-readable copyright file (DEP-5) of the package.
# Usage: packaging/deb/copyright.sh <maintainer> [<homepage>]
# The homepage becomes the Source field; without it there is none.
# Run from the repository root after the frontend was built.
#
# The license texts of the third-party code come from the build system
# itself, so that they match the versions in the binary:
#   - the Go standard library: the "Go" license paragraph of Debian's
#     /usr/share/doc/golang-<version>-go/copyright (Go is BSD-3-Clause
#     style; the Debian text adds Go's patent grant);
#   - Svelte, the only package bundled into the frontend (checked with
#     source maps, see THIRD_PARTY_NOTICES.md): web/node_modules/svelte.
# The project's own license is LICENSE, the unchanged FSF text.
set -eu

MAINTAINER=$1
HOMEPAGE=${2:-}

die() {
	echo "copyright.sh: $*" >&2
	exit 1
}

# Continuation lines of a DEP-5 field: one leading space, "." for empty lines.
indent() {
	sed -e 's/^[[:space:]]*$/./' -e 's/^/ /' "$@"
}

goroot=$(go env GOROOT) || die "go not found"
gover=$(basename "$goroot")      # go-1.24
gover=${gover#go-}
godoc="/usr/share/doc/golang-$gover-go/copyright"
[ -f "$godoc" ] || die "$godoc not found (Go from Debian's golang-$gover-go expected)"
# The paragraph "License: Go" followed by its text.
golicense=$(awk 'BEGIN { RS = "" } /^License: Go\n / { print; exit }' "$godoc")
[ -n "$golicense" ] || die "no License: Go text in $godoc"
gocopy=$(printf '%s\n' "$golicense" | sed -n '2s/^ *Copyright *© *//p')
[ -n "$gocopy" ] || die "no Go copyright line in $godoc"

svelte=web/node_modules/svelte
[ -f "$svelte/LICENSE.md" ] || die "$svelte/LICENSE.md not found (run npm ci first)"
sveltever=$(node -p "require('./$svelte/package.json').version") || die "no Svelte version"
# The line is Markdown: "[Svelte Contributors](https://...)" becomes plain text.
sveltecopy=$(sed -n '1s/^Copyright (c) *//p' "$svelte/LICENSE.md" | sed 's/\[\([^]]*\)\](\([^)]*\))/\1 (\2)/')
[ -n "$sveltecopy" ] || die "no Svelte copyright line in $svelte/LICENSE.md"
grep -q 'Permission is hereby granted, free of charge' "$svelte/LICENSE.md" || die "Svelte is no longer MIT licensed?"

cat <<EOF
Format: https://www.debian.org/doc/packaging-manuals/copyright-format/1.0/
Upstream-Name: hamstor
Upstream-Contact: $MAINTAINER
${HOMEPAGE:+Source: $HOMEPAGE
}
Files: *
Copyright: hamstor contributors
License: AGPL-3.0-only

Files: usr/lib/hamstor/hamstor
Copyright: hamstor contributors
 $gocopy
 $sveltecopy
License: AGPL-3.0-only and Go and MIT
Comment: The program is hamstor (AGPL-3.0-only). The binary also contains
 the Go standard library $gover (license "Go", below) and an embedded web
 frontend that bundles Svelte $sveltever (MIT, below). No other third-party
 code is bundled. It links dynamically against the system's libpam, which
 is not part of this package. See THIRD_PARTY_NOTICES.md.

License: AGPL-3.0-only
EOF
indent LICENSE
echo
printf '%s\n' "$golicense"
echo
echo "License: MIT"
indent "$svelte/LICENSE.md"
