// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
)

// A dataset that is shared is not destroyed, moved or kept from mounting; nor
// is one above moved whose mountpoint it inherits. Everything else works.
func TestSharedDataset(t *testing.T) {
	var err error
	newEnv := func() *actionEnv {
		e := datasetEnv(t)
		e.actions.SetShares(func() ([]Share, error) {
			return []Share{
				{Name: "video", Dataset: "tank/media/video", Path: "/tank/media/video"},
				{Name: "archive", Dataset: "tank/archive", Path: "/tank/archive"},
				// The dataset was renamed since: the path counts.
				{Name: "backup", Dataset: "tank/old", Path: "/srv/backup"},
			}, err
		})
		return e
	}
	for _, tc := range []struct{ action, body, shares string }{
		{"destroy", `{"dataset":"tank/archive","confirm":true,"confirm_name":"tank/archive"}`, "archive"},
		{"destroy", `{"dataset":"tank/archive","dry_run":true}`, "archive"},
		{"destroy", `{"dataset":"tank/backup","dry_run":true}`, "backup"},
		{"set", `{"dataset":"tank/archive","properties":{"mountpoint":"/srv/x"},"confirm":true}`, "archive"},
		{"set", `{"dataset":"tank/archive","properties":{"mountpoint":"none"},"dry_run":true}`, "archive"},
		{"set", `{"dataset":"tank/media","properties":{"mountpoint":"/srv/x"},"dry_run":true}`, "video"},
		{"set", `{"dataset":"tank","properties":{"mountpoint":"/srv/x"},"dry_run":true}`, "archive, backup, video"},
		{"set", `{"dataset":"tank/archive","properties":{"canmount":"off"},"dry_run":true}`, "archive"},
		{"set", `{"dataset":"tank/archive","properties":{"canmount":"noauto"},"dry_run":true}`, "archive"},
	} {
		e := newEnv()
		rec := e.dataset(tc.action, tc.body)
		if b := datasetError(t, rec); rec.Code != http.StatusConflict || b.Error != CodeDatasetShared || b.Message != tc.shares || len(e.zfsWrites()) != 0 {
			t.Errorf("%s: %d %+v, ran %v", tc.body, rec.Code, b, e.zfsWrites())
		}
	}
	for _, body := range []string{
		`{"dataset":"tank/archive","properties":{"compression":"lz4","readonly":"off"},"dry_run":true}`,
		`{"dataset":"tank/media","properties":{"canmount":"off"},"dry_run":true}`, // not inherited
		`{"dataset":"tank/docs","properties":{"mountpoint":"/srv/x"},"dry_run":true}`,
	} {
		if rec := newEnv().dataset("set", body); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	var info ActionInfo
	rec := newEnv().do(http.MethodGet, "/api/pools/tank/actions/export", "")
	if _ = json.Unmarshal(rec.Body.Bytes(), &info); !slices.Equal(info.Shares, []string{"archive", "backup", "video"}) {
		t.Errorf("%s", rec.Body)
	}

	err = errors.New("damaged")
	if b := datasetError(t, newEnv().dataset("destroy", `{"dataset":"tank/archive","dry_run":true}`)); b.Error != CodeSharesUnknown {
		t.Errorf("%+v", b)
	}
}

func TestLockPool(t *testing.T) {
	e := datasetEnv(t)
	unlock, ok := e.actions.LockPool("tank")
	if !ok {
		t.Fatal("not locked")
	}
	if b := datasetError(t, e.dataset("destroy", `{"dataset":"tank/archive","confirm":true,"confirm_name":"tank/archive"}`)); b.Error != CodeActionInProgress {
		t.Errorf("%+v", b)
	}
	unlock()
	if unlock, ok = e.actions.LockPool("tank"); !ok {
		t.Error("still locked")
	}
	unlock()
}
