// SPDX-License-Identifier: AGPL-3.0-only

// Package version holds the program version, injected at build time:
//
//	go build -ldflags "-X github.com/hamstor-nas/hamstor/internal/version.Version=0.1.0"
package version

// Version is the program version. It is "dev" for builds without ldflags.
var Version = "dev"
