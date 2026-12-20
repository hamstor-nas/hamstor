// SPDX-License-Identifier: AGPL-3.0-only

// Package web embeds the built frontend (web/dist, created by "npm run build"
// or "make build") into the binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Dist returns the built frontend with index.html at its root.
func Dist() (fs.FS, error) {
	return fs.Sub(dist, "dist")
}
