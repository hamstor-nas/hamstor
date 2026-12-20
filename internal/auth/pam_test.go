// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/secrets"
)

// Exercises the real cgo/libpam path without any PAM setup: a user that
// does not exist must be rejected, whatever /etc/pam.d/hamstor (or
// /etc/pam.d/other) contains.
func TestPAMRejectsUnknownUser(t *testing.T) {
	if testing.Short() {
		t.Skip("PAM may delay failures by a few seconds")
	}
	const pw = "dummy-pw-not-real"
	err := NewPAM().Authenticate(context.Background(), "hamstor-nonexistent-user", secrets.NewSecret(pw))
	if err == nil {
		t.Fatal("unknown user was accepted")
	}
	var pamErr *PAMError
	if !errors.Is(err, ErrDenied) && !errors.As(err, &pamErr) {
		t.Fatalf("unexpected error type %T", err)
	}
	if strings.Contains(err.Error(), pw) {
		t.Error("error contains the password")
	}
}

func TestPAMResult(t *testing.T) {
	if err := pamResult(0, 2); err != nil {
		t.Errorf("PAM_SUCCESS: %v", err)
	}
	for _, rc := range []int{7, 10, 8, 11, 13, 12, 6, 27} { // AUTH_ERR, USER_UNKNOWN, ...
		if err := pamResult(rc, 1); !errors.Is(err, ErrDenied) {
			t.Errorf("rc %d: err = %v, want ErrDenied", rc, err)
		}
	}
	var pamErr *PAMError
	if err := pamResult(4, 0); !errors.As(err, &pamErr) || pamErr.Stage != "pam_start" { // PAM_SYSTEM_ERR
		t.Errorf("PAM_SYSTEM_ERR: err = %v", err)
	}
}
