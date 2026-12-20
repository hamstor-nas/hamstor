// SPDX-License-Identifier: AGPL-3.0-only

//go:build cgo

package auth

/*
#cgo LDFLAGS: -lpam
#include <security/pam_appl.h>
#include <stdlib.h>
#include <string.h>

struct hamstor_cred {
	const char *user;
	const char *password;
};

static void hamstor_free_responses(struct pam_response *r, int n) {
	for (int i = 0; i < n; i++) {
		if (r[i].resp != NULL) {
			explicit_bzero(r[i].resp, strlen(r[i].resp));
			free(r[i].resp);
		}
	}
	free(r);
}

// Conversation function: answers the password prompt with the password and
// a username prompt with the user name. Informational messages are ignored.
// libpam frees the responses (after the module has used them).
static int hamstor_conv(int n, const struct pam_message **msg,
                        struct pam_response **resp, void *appdata) {
	struct hamstor_cred *cred = appdata;
	if (n <= 0 || n > PAM_MAX_NUM_MSG) {
		return PAM_CONV_ERR;
	}
	struct pam_response *r = calloc((size_t)n, sizeof(*r));
	if (r == NULL) {
		return PAM_BUF_ERR;
	}
	for (int i = 0; i < n; i++) {
		switch (msg[i]->msg_style) {
		case PAM_PROMPT_ECHO_OFF:
			r[i].resp = strdup(cred->password);
			break;
		case PAM_PROMPT_ECHO_ON:
			r[i].resp = strdup(cred->user);
			break;
		case PAM_ERROR_MSG:
		case PAM_TEXT_INFO:
			continue;
		default:
			hamstor_free_responses(r, n);
			return PAM_CONV_ERR;
		}
		if (r[i].resp == NULL) {
			hamstor_free_responses(r, n);
			return PAM_BUF_ERR;
		}
	}
	*resp = r;
	return PAM_SUCCESS;
}

// Runs pam_authenticate and, on success, pam_acct_mgmt. *stage reports how
// far it got: 0 pam_start, 1 pam_authenticate, 2 pam_acct_mgmt.
static int hamstor_pam_check(const char *service, const char *user,
                             const char *password, int *stage) {
	struct hamstor_cred cred = { user, password };
	struct pam_conv conv = { hamstor_conv, &cred };
	pam_handle_t *h = NULL;

	*stage = 0;
	int rc = pam_start(service, user, &conv, &h);
	if (rc != PAM_SUCCESS) {
		return rc;
	}
	*stage = 1;
	rc = pam_authenticate(h, PAM_SILENT | PAM_DISALLOW_NULL_AUTHTOK);
	if (rc == PAM_SUCCESS) {
		*stage = 2;
		rc = pam_acct_mgmt(h, PAM_SILENT | PAM_DISALLOW_NULL_AUTHTOK);
	}
	pam_end(h, rc);
	return rc;
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/hamstor-nas/hamstor/internal/secrets"
)

// PAMService is the PAM service name; its configuration is
// /etc/pam.d/hamstor (see packaging/pam.d/hamstor).
const PAMService = "hamstor"

// PAMConfigDir is where PAM looks for service files.
const PAMConfigDir = "/etc/pam.d"

// PAM checks credentials with libpam: pam_authenticate followed by
// pam_acct_mgmt for the service PAMService.
type PAM struct {
	service   string
	configDir string
}

// NewPAM returns the production Authenticator.
func NewPAM() *PAM {
	return &PAM{service: PAMService, configDir: PAMConfigDir}
}

// Available implements Authenticator. Without /etc/pam.d/hamstor, PAM
// would fall back to /etc/pam.d/other, whose rules may allow more than
// intended; logins are therefore refused until the file exists. The file
// is checked on every call (one stat), so installing it takes effect
// without a restart. There is deliberately no way to skip this check.
func (p *PAM) Available() error {
	path := filepath.Join(p.configDir, p.service)
	_, err := os.Stat(path)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("PAM service file %s is missing; install packaging/pam.d/%s there: %w", path, p.service, ErrUnavailable)
	default:
		return fmt.Errorf("cannot check PAM service file %s: %v: %w", path, err, ErrUnavailable)
	}
}

// Authenticate implements Authenticator. The password is copied into C
// memory only for the PAM call and wiped (explicit_bzero) and freed
// afterwards. The Go string inside the Secret cannot be wiped; it is never
// logged or stored and is released with the request.
func (p *PAM) Authenticate(_ context.Context, username string, password secrets.Secret) error {
	cService := C.CString(p.service)
	defer C.free(unsafe.Pointer(cService))
	cUser := C.CString(username)
	defer C.free(unsafe.Pointer(cUser))

	pw := password.Reveal()
	cPassword := C.CString(pw)
	defer func() {
		C.explicit_bzero(unsafe.Pointer(cPassword), C.size_t(len(pw)))
		C.free(unsafe.Pointer(cPassword))
	}()

	var stage C.int
	rc := C.hamstor_pam_check(cService, cUser, cPassword, &stage)
	return pamResult(int(rc), int(stage))
}

// pamResult maps a PAM return code to nil, ErrDenied or a *PAMError.
func pamResult(rc, stage int) error {
	switch rc {
	case C.PAM_SUCCESS:
		return nil
	case C.PAM_AUTH_ERR, C.PAM_USER_UNKNOWN, C.PAM_CRED_INSUFFICIENT, C.PAM_MAXTRIES,
		C.PAM_ACCT_EXPIRED, C.PAM_NEW_AUTHTOK_REQD, C.PAM_PERM_DENIED, C.PAM_AUTHTOK_EXPIRED:
		return ErrDenied
	default:
		return &PAMError{Code: rc, Stage: pamStages[stage]}
	}
}

var pamStages = map[int]string{0: "pam_start", 1: "pam_authenticate", 2: "pam_acct_mgmt"}

// PAMError is a PAM failure that is not a plain denial, e.g. a missing or
// broken PAM configuration. It never contains user name or password.
type PAMError struct {
	Code  int
	Stage string
}

func (e *PAMError) Error() string {
	return fmt.Sprintf("PAM error %d in %s (check /etc/pam.d/%s)", e.Code, e.Stage, PAMService)
}
