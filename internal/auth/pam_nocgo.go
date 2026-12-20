// SPDX-License-Identifier: AGPL-3.0-only

//go:build !cgo

package auth

// hamstor authenticates via libpam and therefore needs cgo. This file only
// exists to turn a build with CGO_ENABLED=0 into a clear compile error:
//
//	undefined: hamstor_requires_cgo_and_libpam0g_dev
var _ = hamstor_requires_cgo_and_libpam0g_dev
