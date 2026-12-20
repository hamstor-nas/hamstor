// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseSnapshotsReal(t *testing.T) {
	snaps, err := parseSnapshots(fixture(t, "real/zfs-snapshots-details.json"))
	if err != nil {
		t.Fatal(err)
	}
	// "one" is the newer one of the two.
	b := snaps["tank/a/b"]
	if got := snapshotNames(b); !reflect.DeepEqual(got, []string{"tank/a/b@one", "tank/a/b@two"}) {
		t.Fatalf("order %v", got)
	}
	if !b[0].Newest || b[1].Newest || b[0].Holds != 0 || b[1].Holds != 2 || b[0].CreateTXG != 26 || *b[0].Used != 317440 || *b[0].Referenced != 327680 ||
		b[0].Pool != "tank" || b[0].Dataset != "tank/a/b" || !b[0].Creation.Equal(time.Unix(1797168040, 0)) || b[0].Clones == nil {
		t.Errorf("%+v", b)
	}
	if got := snaps["tank/a"][0].Clones; !reflect.DeepEqual(got, []string{"tank/clone1", "tank/clone2"}) {
		t.Errorf("clones %v", got)
	}
	for _, ds := range []string{"tank", "tank/vol", "tank/enc", "tank/with space"} {
		if len(snaps[ds]) != 1 || !snaps[ds][0].Newest {
			t.Errorf("%s: %+v", ds, snaps[ds])
		}
	}
}

// In the real sample, tank/i has the property itself (so its snapshots inherit
// it), tank/r and tank/r2 were received, tank/c was cloned and promoted.
func TestParseSnapshotsAutomatic(t *testing.T) {
	snaps, err := parseSnapshots(fixture(t, "real/zfs-snapshots-auto.json"))
	if err != nil {
		t.Fatal(err)
	}
	type mark struct {
		policy  string
		classes string
	}
	want := map[string]mark{
		"tank/c@hamstor-auto-monthly-20261201-000000": {"0123456789abcdef", "monthly,daily"},
		"tank/d@hamstor-auto-noclass-1":               {"aa", ""}, // zfs says "-" with the source LOCAL for the classes
		"tank/d@hamstor-auto-hourly-20261201-040000":  {"0123456789abcdef", "hourly"},
	}
	n := 0
	for _, list := range snaps {
		for _, s := range list {
			n++
			m, auto := want[s.Name]
			if s.Automatic != auto || s.Policy != m.policy || strings.Join(s.Classes, ",") != m.classes || s.Classes == nil {
				t.Errorf("%+v, want %+v", s, m)
			}
		}
	}
	if n != 12 {
		t.Errorf("%d snapshots", n)
	}

	// "-" is no value, whatever the source says.
	s := Snapshot{Dataset: "tank/d"}
	j := datasetJSON{Name: "tank/d@hamstor-auto-x", Properties: map[string]datasetValue{autoProp: {Value: "-"}}}
	v := j.Properties[autoProp]
	v.Source.Type = "LOCAL"
	j.Properties[autoProp] = v
	if s.markAutomatic(j); s.Automatic {
		t.Error("automatic without the property")
	}
}

// Neither the name nor the creation time (the clock can be set back) gives
// the order.
func TestParseSnapshotsOrder(t *testing.T) {
	snaps, err := parseSnapshots(fixture(t, "zfs-snapshots-tank.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"tank/media@a-newest", "tank/media@held", "tank/media@both", "tank/media@z-oldest"}
	media := snaps["tank/media"]
	if got := snapshotNames(media); !reflect.DeepEqual(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
	for i, s := range media {
		if s.Newest != (i == 0) {
			t.Errorf("%s: newest %v", s.Name, s.Newest)
		}
	}
	if media[1].Holds != 2 || len(media[1].Clones) != 0 || media[2].Holds != 1 || len(media[2].Clones) != 1 || len(media[3].Clones) != 2 {
		t.Errorf("holds and clones: %+v", media)
	}

	// Two with the same transaction: none counts as the newest.
	same := strings.Replace(string(fixture(t, "zfs-snapshots-tank.json")), `"createtxg": "400"`, `"createtxg": "420"`, 1)
	if snaps, err = parseSnapshots([]byte(same)); err != nil || snaps["tank/media"][0].Newest || snaps["tank/media"][1].Newest {
		t.Errorf("%v %+v", err, snaps["tank/media"])
	}
}

func TestParseSnapshotsBad(t *testing.T) {
	// What the actions depend on must be there.
	for _, file := range []string{"real/zfs-snapshots-names.json", "real/zfs-snapshots.json"} {
		if _, err := parseSnapshots(fixture(t, file)); err == nil {
			t.Errorf("%s: no error", file)
		}
	}
	ok := string(fixture(t, "zfs-snapshots-tank.json"))
	for _, r := range [][2]string{{`"createtxg": "215"`, `"createtxg": "x"`}, {`"createtxg": "215",`, ``}, {`"1797160681"`, `"-"`}, {`"98304"`, `"96K"`}, {`"clones"`, `"other"`}} {
		bad := strings.Replace(ok, r[0], r[1], 1)
		if bad == ok {
			t.Fatalf("%s is not in the fixture", r[0])
		}
		if _, err := parseSnapshots([]byte(bad)); err == nil {
			t.Errorf("%s: no error", r[1])
		}
	}
	for _, none := range []string{"", `{"datasets":{}}`} {
		if s, err := parseSnapshots([]byte(none)); err != nil || len(s) != 0 {
			t.Errorf("%q: %v %v", none, s, err)
		}
	}
	// A dataset that is not shown does not matter.
	hidden := strings.ReplaceAll(strings.Replace(ok, `"createtxg": "215"`, `"createtxg": "x"`, 1), "tank/docs", "tank/%recv")
	if s, err := parseSnapshots([]byte(hidden)); err != nil || len(s) != 1 {
		t.Errorf("%v %v", s, err)
	}
}

func TestSnapshotRev(t *testing.T) {
	parse := func(old, new string) string {
		out := string(fixture(t, "zfs-snapshots-tank.json"))
		changed := strings.Replace(out, old, new, 1)
		if old != new && changed == out {
			t.Fatalf("%s is not in the fixture", old)
		}
		snaps, err := parseSnapshots([]byte(changed))
		if err != nil {
			t.Fatal(err)
		}
		return snapshotRev(snaps["tank/media"])
	}
	rev := parse("", "")
	if rev == "" || rev != parse("", "") {
		t.Errorf("rev %q", rev)
	}
	for _, r := range [][2]string{{`"value": "2"`, `"value": "3"`}, {"tank/clone1", "tank/other"}, {`"4096"`, `"8192"`}} {
		if parse(r[0], r[1]) == rev {
			t.Errorf("%v does not change the revision", r)
		}
	}
}

func TestHandleSnapshots(t *testing.T) {
	s, r, _ := testService(t, "real/healthy")
	setDatasets(t, s, r, "real/zfs-get-snapshots.json", "real/zfs-snapshots-details.json")
	mux := http.NewServeMux()
	s.Routes(mux)
	get := func(target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec
	}
	names := func(target string) []string {
		var l SnapshotList
		rec := get(target)
		if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil || rec.Code != http.StatusOK || l.Snapshots == nil {
			t.Errorf("%s: %d %s", target, rec.Code, rec.Body)
		}
		return snapshotNames(l.Snapshots)
	}
	if got := names("/api/snapshots"); !reflect.DeepEqual(got, []string{"tank@root", "tank/a@base", "tank/a/b@one", "tank/a/b@two", "tank/enc@locked", "tank/vol@v", "tank/with space@x y"}) {
		t.Errorf("all: %v", got)
	}
	if got := names("/api/snapshots?dataset=tank/a/b"); !reflect.DeepEqual(got, []string{"tank/a/b@one", "tank/a/b@two"}) {
		t.Errorf("one dataset: %v", got)
	}
	if got := names("/api/snapshots?dataset=tank/clone1"); len(got) != 0 {
		t.Errorf("none: %v", got)
	}
	for target, want := range map[string]int{
		"/api/snapshots?dataset=tank/nope":      http.StatusNotFound,
		"/api/snapshots?dataset=":               http.StatusBadRequest,
		"/api/snapshots?dataset=-r":             http.StatusBadRequest,
		"/api/snapshots?dataset=tank/a@base":    http.StatusBadRequest,
		"/api/snapshots?dataset=tank%2Fa%3Brm":  http.StatusBadRequest,
		"/api/snapshots?dataset=tank/a%00":      http.StatusBadRequest,
		"/api/snapshots/tank/a@base":            http.StatusNotFound,
		"/api/snapshots?dataset=tank/a/../../x": http.StatusBadRequest,
	} {
		if rec := get(target); rec.Code != want {
			t.Errorf("%s: %d, want %d", target, rec.Code, want)
		}
	}
	for _, c := range r.calls {
		if strings.Contains(c, "tank") {
			t.Errorf("ran %q", c)
		}
	}
	// An old list is never passed off as the current one.
	for _, args := range [][]string{snapshotArgs, datasetArgs} {
		r.set(s.zfsPath, args, nil, errors.New("broken"))
		if rec := get("/api/snapshots"); rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), CodeCommandFailed) {
			t.Errorf("broken: %d %s", rec.Code, rec.Body)
		}
	}
}
