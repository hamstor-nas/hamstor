// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"net/http"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/secrets"
)

// An account of hamstor cannot sign in although it is in the group, and the
// answer is that for a wrong password. A running session ends.
func TestBlockedAccount(t *testing.T) {
	e := newTestEnv(t)
	blocked := false
	e.svc.cfg.Blocked = func(name string) bool { return blocked && name == "alice" }
	token, _, err := e.svc.Login(t.Context(), "192.0.2.1", "alice", secrets.NewSecret(goodPassword))
	if err != nil {
		t.Fatal(err)
	}
	blocked = true
	rec, wrong := e.login(creds("alice", goodPassword)), e.login(creds("alice", wrongPassword))
	if rec.Code != http.StatusUnauthorized || rec.Body.String() != wrong.Body.String() || len(rec.Result().Cookies()) != 0 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	e.clock.Advance(GroupRecheckInterval)
	sess, ok := e.svc.sessions.Lookup(token)
	if ok && e.svc.recheckGroup(token, sess) {
		t.Error("the session goes on")
	}
}
