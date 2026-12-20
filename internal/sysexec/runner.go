// SPDX-License-Identifier: AGPL-3.0-only

// Package sysexec runs system programs (zpool, smartctl, lsblk, ...) the
// way all hamstor modules must: absolute path, fixed argument list, no
// shell, fixed environment, timeout and output limit.
package sysexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/secrets"
)

// DefaultTimeout bounds every command whose caller sets no deadline (e.g.
// zpool can hang on a suspended pool); the command is killed when the timeout
// expires.
const DefaultTimeout = 15 * time.Second

// maxOutput limits how much of stdout is kept (16 MiB is far more than the
// JSON of a large pool) and maxStderr how much of stderr ends up in errors.
const (
	maxOutput = 16 << 20
	maxStderr = 1 << 10
)

// Runner runs a program with fixed arguments and returns its stdout. It
// never uses a shell. Tests replace it with a fake.
type Runner interface {
	Run(ctx context.Context, path string, args ...string) ([]byte, error)
}

// InputRunner is a Runner that can also pass a secret to a program. It goes
// through stdin only, never through the arguments or the environment.
type InputRunner interface {
	Runner
	RunInput(ctx context.Context, stdin secrets.Secret, path string, args ...string) ([]byte, error)
}

// CommandError is a command that could not be started, timed out or
// exited with a non-zero code.
type CommandError struct {
	Command  string
	ExitCode int // -1 if the program did not exit normally
	Stderr   string
	Err      error
}

func (e *CommandError) Error() string {
	msg := fmt.Sprintf("%s: %v", e.Command, e.Err)
	if e.Stderr != "" {
		msg += ": " + e.Stderr
	}
	return msg
}

func (e *CommandError) Unwrap() error { return e.Err }

// ExecRunner runs programs with os/exec, without a shell, with a fixed
// environment and a timeout.
type ExecRunner struct {
	// Timeout per command. If zero, the deadline of the context applies,
	// or DefaultTimeout if it has none.
	Timeout time.Duration
}

type stderrKey struct{}

// CaptureStderr returns a context for one Run call and a function that
// returns what the program wrote to stderr (shortened, trimmed), also when it
// succeeded: zpool prints some warnings there and exits 0.
func CaptureStderr(ctx context.Context) (context.Context, func() string) {
	s := new(string)
	return context.WithValue(ctx, stderrKey{}, s), func() string { return *s }
}

// NoteStderr stores stderr for CaptureStderr. Runners call it before Run
// returns.
func NoteStderr(ctx context.Context, stderr string) {
	if s, ok := ctx.Value(stderrKey{}).(*string); ok {
		*s = stderr
	}
}

// timeout returns the limit for one command.
func (r ExecRunner) timeout(ctx context.Context) time.Duration {
	if r.Timeout != 0 {
		return r.Timeout
	}
	if d, ok := ctx.Deadline(); ok {
		return time.Until(d).Round(time.Millisecond)
	}
	return DefaultTimeout
}

// Run implements Runner.
func (r ExecRunner) Run(ctx context.Context, path string, args ...string) ([]byte, error) {
	return r.run(ctx, nil, path, args)
}

// RunInput implements InputRunner. If the program repeats a line of the input
// in its error message, the message is dropped.
func (r ExecRunner) RunInput(ctx context.Context, stdin secrets.Secret, path string, args ...string) ([]byte, error) {
	out, err := r.run(ctx, &stdin, path, args)
	var ce *CommandError
	if errors.As(err, &ce) {
		for line := range strings.Lines(stdin.Reveal()) {
			if line = strings.TrimSpace(line); line != "" && strings.Contains(ce.Stderr, line) {
				ce.Stderr = ""
			}
		}
	}
	return out, err
}

func (r ExecRunner) run(ctx context.Context, stdin *secrets.Secret, path string, args []string) ([]byte, error) {
	timeout := r.timeout(ctx)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, path, args...)
	// A fixed, minimal environment: C locale for stable output.
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	cmd.WaitDelay = 2 * time.Second
	if stdin != nil {
		cmd.Stdin = strings.NewReader(stdin.Reveal())
	}
	var stdout, stderr limitedBuffer
	stdout.max, stderr.max = maxOutput, maxStderr
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	NoteStderr(ctx, strings.TrimSpace(stderr.String()))
	if err == nil && stdout.truncated {
		err = errors.New("output too large")
	}
	if err != nil {
		ce := &CommandError{
			Command:  CommandName(path, args),
			ExitCode: -1,
			Stderr:   strings.TrimSpace(stderr.String()),
			Err:      err,
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			ce.ExitCode = exitErr.ExitCode()
		}
		if ctx.Err() != nil {
			ce.Err = fmt.Errorf("timed out after %s", timeout)
		}
		return stdout.Bytes(), ce
	}
	return stdout.Bytes(), nil
}

// CommandName is the program and its arguments for error messages. All
// arguments are fixed strings of the calling package, never user input.
func CommandName(path string, args []string) string {
	return strings.Join(append([]string{path}, args...), " ")
}

// limitedBuffer keeps at most max bytes and drops the rest.
type limitedBuffer struct {
	bytes.Buffer
	max       int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); room < len(p) {
		b.truncated = true
		if room > 0 {
			b.Buffer.Write(p[:room])
		}
		return len(p), nil
	}
	return b.Buffer.Write(p)
}
