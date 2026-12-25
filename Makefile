# SPDX-License-Identifier: AGPL-3.0-only
#
# Build, test, run and package hamstor. Requires the Debian packages
# golang-go, nodejs, npm, gcc and libpam0g-dev (and dpkg-deb for "make deb").
# See README.md, section "Building", and docs/INSTALL.md.

GO      ?= go
NPM     ?= npm
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# The PAM login uses cgo and libpam.
export CGO_ENABLED := 1

# Hardening of the binary (it runs as root): position-independent
# executable, full RELRO and bind-now, fortified and stack-protected cgo code.
export CGO_CFLAGS  ?= -g -O2 -D_FORTIFY_SOURCE=2 -fstack-protector-strong
export CGO_LDFLAGS ?= -Wl,-z,relro -Wl,-z,now
GO_BUILD := $(GO) build -trimpath -buildmode=pie
PAM_HEADER := /usr/include/security/pam_appl.h

BIN     := bin/hamstor
LDFLAGS := -s -w -X github.com/hamstor-nas/hamstor/internal/version.Version=$(VERSION)

# Settings for "make run": local config and state directories instead of
# /etc/hamstor and /var/lib/hamstor, so that no root privileges are needed.
# The listen address comes from config.json unless RUN_LISTEN is set.
RUN_CONFIG_DIR ?= $(CURDIR)/.run/config
RUN_STATE_DIR  ?= $(CURDIR)/.run/state
RUN_LISTEN     ?=

# Settings for "make deb". The package version comes from git
# (packaging/deb/version.sh) and is also built into the binary.
# MAINTAINER and HOMEPAGE are set here and nowhere else; packaging/deb/build.sh
# puts them into the control file (Maintainer, Homepage), the Debian
# changelog and debian/copyright (Upstream-Contact, Source).
DIST_DIR   := dist
MAINTAINER ?= hamstor project <hamstor@posteo.org>
HOMEPAGE   ?= https://github.com/hamstor-nas/hamstor

WEB_DIST := web/dist/index.html
WEB_DEPS := web/node_modules/.package-lock.json
WEB_SRC  := $(shell find web/src -type f 2>/dev/null) \
            web/index.html web/vite.config.ts web/svelte.config.js web/tsconfig.json

.PHONY: build test run clean lint linkcheck web check-cgo deb

build: check-cgo $(WEB_DIST)
	$(GO_BUILD) -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/hamstor

web: $(WEB_DIST)

# The Go build embeds web/dist, so tests and vet need it as well.
test: check-cgo $(WEB_DIST)
	$(GO) test ./...
	cd web && $(NPM) test

run: build
	./$(BIN) --config-dir '$(RUN_CONFIG_DIR)' --state-dir '$(RUN_STATE_DIR)' $(if $(RUN_LISTEN),--listen '$(RUN_LISTEN)')

lint: check-cgo $(WEB_DIST) linkcheck
	@unformatted="$$(gofmt -l cmd internal tools web/*.go)"; \
	if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi
	$(GO) vet ./...
	cd web && $(NPM) run check

# Links in the tracked Markdown files: files, anchors and links to this
# repository on GitHub, offline (tools/linkcheck; not part of the package).
linkcheck:
	$(GO) run ./tools/linkcheck

# Debian package dist/hamstor_<version>_amd64.deb, built with dpkg-deb.
deb: check-cgo $(WEB_DIST)
	@command -v dpkg-deb >/dev/null 2>&1 || { echo "error: dpkg-deb not found (make deb needs it)" >&2; exit 1; }
	@v="$$(sh packaging/deb/version.sh)" && \
	echo "building package version $$v" && \
	$(GO_BUILD) -ldflags "-s -w -X github.com/hamstor-nas/hamstor/internal/version.Version=$$v" -o $(BIN) ./cmd/hamstor && \
	sh packaging/deb/build.sh "$$v" $(BIN) $(DIST_DIR) '$(MAINTAINER)' '$(HOMEPAGE)'

# Fail early with a clear message instead of a cgo compiler error.
check-cgo:
	@command -v gcc >/dev/null 2>&1 || { \
		echo "error: gcc not found; the PAM login needs cgo. Install it with: sudo apt install gcc" >&2; exit 1; }
	@test -f $(PAM_HEADER) || { \
		echo "error: libpam headers not found ($(PAM_HEADER)). Install them with: sudo apt install libpam0g-dev" >&2; exit 1; }

clean:
	rm -rf bin dist web/dist web/.test web/node_modules .run

$(WEB_DEPS): web/package.json web/package-lock.json
	cd web && $(NPM) ci
	@touch $@

$(WEB_DIST): $(WEB_DEPS) $(WEB_SRC)
	cd web && $(NPM) run build
