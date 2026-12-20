// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import "github.com/hamstor-nas/hamstor/internal/sysexec"

// Absolute paths of the programs hamstor runs. Debian 13 is usr-merged;
// fixed paths avoid any dependence on $PATH of the service.
const (
	ZpoolPath   = "/usr/sbin/zpool"
	FindmntPath = "/usr/bin/findmnt"
)

// The runner lives in internal/sysexec; these aliases keep the package's
// API unchanged.
type (
	Runner       = sysexec.Runner
	CommandError = sysexec.CommandError
	ExecRunner   = sysexec.ExecRunner
)

// DefaultTimeout bounds every command.
const DefaultTimeout = sysexec.DefaultTimeout

func commandName(path string, args []string) string { return sysexec.CommandName(path, args) }
