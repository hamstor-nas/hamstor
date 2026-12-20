// SPDX-License-Identifier: AGPL-3.0-only

package sysexec

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/secrets"
)

func TestExecRunner(t *testing.T) {
	r := ExecRunner{Timeout: 5 * time.Second}
	out, err := r.Run(context.Background(), "/usr/bin/printf", "%s", "a b;$(x)")
	if err != nil || string(out) != "a b;$(x)" {
		t.Errorf("printf: %q %v (arguments must not go through a shell)", out, err)
	}

	_, err = r.Run(context.Background(), "/bin/sh", "-c", "echo oops >&2; exit 3")
	var ce *CommandError
	if !errors.As(err, &ce) || ce.ExitCode != 3 || ce.Stderr != "oops" {
		t.Errorf("exit code: %#v", err)
	}

	r.Timeout = 100 * time.Millisecond
	start := time.Now()
	_, err = r.Run(context.Background(), "/bin/sleep", "10")
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "timed out") || time.Since(start) > 3*time.Second {
		t.Errorf("timeout: %v after %v", err, time.Since(start))
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (ExecRunner{}).Run(ctx, "/bin/sleep", "10"); err == nil {
		t.Error("canceled context did not stop the command")
	}

	if _, err := r.Run(context.Background(), "/nonexistent/program"); !errors.As(err, &ce) || ce.ExitCode != -1 {
		t.Errorf("missing program: %#v", err)
	}
}

// Without a Timeout the caller's deadline applies, also one beyond
// DefaultTimeout (an import may take 120 s).
func TestExecRunnerTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if d := (ExecRunner{}).timeout(ctx); d < 119*time.Second || d > 2*time.Minute {
		t.Errorf("deadline of the caller: %v", d)
	}
	if d := (ExecRunner{}).timeout(context.Background()); d != DefaultTimeout {
		t.Errorf("no deadline: %v", d)
	}
	if d := (ExecRunner{Timeout: time.Second}).timeout(ctx); d != time.Second {
		t.Errorf("fixed timeout: %v", d)
	}
}

func TestCaptureStderr(t *testing.T) {
	ctx, stderr := CaptureStderr(context.Background())
	if _, err := (ExecRunner{}).Run(ctx, "/bin/sh", "-c", "echo careful >&2"); err != nil || stderr() != "careful" {
		t.Errorf("%q %v", stderr(), err)
	}
}

func TestLimitedBuffer(t *testing.T) {
	b := limitedBuffer{max: 4}
	b.Write([]byte("abc"))
	b.Write([]byte("def"))
	if b.String() != "abcd" || !b.truncated {
		t.Errorf("%q %v", b.String(), b.truncated)
	}
}

// A secret reaches the program, but no error.
func TestRunInput(t *testing.T) {
	r := ExecRunner{Timeout: 5 * time.Second}
	in := secrets.NewSecret("hunter2-hunter2\nhunter2-hunter2\n")
	if out, err := r.RunInput(t.Context(), in, "/bin/cat"); err != nil || string(out) != in.Reveal() {
		t.Errorf("the input did not arrive: %v", err)
	}
	_, err := r.RunInput(t.Context(), in, "/bin/sh", "-c", `read a; echo "bad: $a" >&2; exit 1`)
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Error("the input is in the error")
	}
	_, err = r.RunInput(t.Context(), in, "/bin/sh", "-c", `echo "no such user" >&2; exit 1`)
	if err == nil || !strings.Contains(err.Error(), "no such user") {
		t.Errorf("%v", err)
	}
}
