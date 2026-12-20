// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

func parseFixture(t *testing.T, file string) *datasetSet {
	t.Helper()
	set, err := parseDatasets(fixture(t, file))
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func datasetNames(list []Dataset) []string {
	var out []string
	for _, d := range list {
		out = append(out, d.Name)
	}
	return out
}

func TestParseDatasetsReal(t *testing.T) {
	set := parseFixture(t, "real/zfs-get-all.json")
	// The file also has the snapshot tank/docs@s1; it is not a dataset.
	want := []string{"tank", "tank/archive", "tank/backup", "tank/docs", "tank/media", "tank/media/video"}
	if got := datasetNames(set.list); !reflect.DeepEqual(got, want) || len(set.hidden) != 0 {
		t.Fatalf("datasets %v, hidden %v", got, set.hidden)
	}
	docs := set.find("tank/docs")
	for name, want := range map[string]Property{
		"compression":    {Value: "zstd", Source: SourceLocal},
		"quota":          {Value: "10737418240", Source: SourceLocal},
		"reservation":    {Value: "1073741824", Source: SourceLocal},
		"refquota":       {Value: "none", Source: SourceDefault},
		"recordsize":     {Value: "131072", Source: SourceDefault},
		"encryption":     {Value: "off", Source: SourceDefault},
		"refreservation": {Value: "none", Source: SourceDefault},
	} {
		want.Name = name
		if got := docs.prop(name); got != want {
			t.Errorf("tank/docs %s: %+v, want %+v", name, got, want)
		}
	}
	if docs.Quota != "10737418240" || docs.Used == nil || *docs.Used == 0 || docs.Encrypted || !docs.KeyLoaded || !docs.Mounted {
		t.Errorf("tank/docs: %+v", docs)
	}
	if d := set.find("tank/archive"); !d.ReadOnly {
		t.Error("tank/archive is not read-only")
	}
	if p := set.find("tank/backup").prop("mountpoint"); p.Value != "/srv/backup" || p.Source != SourceLocal {
		t.Errorf("tank/backup mountpoint %+v", p)
	}
	video := set.find("tank/media/video")
	if p := video.prop("recordsize"); p.Value != "1048576" || p.Source != SourceLocal {
		t.Errorf("tank/media/video recordsize %+v", p)
	}
	if p := video.prop("mountpoint"); p.Source != SourceInherited && p.Source != SourceDefault {
		t.Errorf("tank/media/video mountpoint %+v", p)
	}
	// Only the curated properties, nothing else from "get all".
	for _, d := range set.list {
		for _, p := range d.props {
			if !strings.Contains(" "+strings.Join(shownProps, " ")+" ", " "+p.Name+" ") {
				t.Errorf("%s has %s", d.Name, p.Name)
			}
		}
	}
}

func TestParseDatasetsVolumeEncrypted(t *testing.T) {
	set := parseFixture(t, "real/zfs-get-volume-encrypted.json")
	want := []string{"tank", "tank/a", "tank/a/b", "tank/enc", "tank/open", "tank/q", "tank/vol", "tank/with space"}
	if got := datasetNames(set.list); !reflect.DeepEqual(got, want) {
		t.Fatalf("datasets %v", got)
	}
	vol := set.find("tank/vol")
	if vol.Type != TypeVolume || vol.VolSize == nil || *vol.VolSize != 10<<20 || vol.Mountpoint != "" || vol.Quota != "" || vol.Mounted {
		t.Errorf("volume %+v", vol)
	}
	if p := vol.prop("recordsize"); p.Value != "" {
		t.Errorf("volume has a recordsize %+v", p)
	}
	if d := set.find("tank/enc"); !d.Encrypted || d.KeyLoaded || d.Mounted {
		t.Errorf("locked %+v", d)
	}
	if d := set.find("tank/open"); !d.Encrypted || !d.KeyLoaded || !d.Mounted {
		t.Errorf("unlocked %+v", d)
	}
	if d := set.find("tank/q"); d.Mountpoint != "none" || d.prop("canmount").Value != "noauto" || d.Quota != "10485760" {
		t.Errorf("tank/q %+v", d)
	}
}

// compressionValues are all values in real/zfs-get-compression.json that
// hamstor cannot set. zfs returns gzip-6 as gzip.
var compressionValues = map[string]string{
	"new/c-zstd-3": "zstd-3", "new/c-zstd-fast-10": "zstd-fast-10", "new/c-gzip-1": "gzip-1", "new/c-gzip-6": "gzip", "new/c-gzip": "gzip",
	"new/c-zle": "zle", "new/c-lzjb": "lzjb", "new/c-on": "on", "old/on": "on",
}

func TestParseCompressionValues(t *testing.T) {
	set := parseFixture(t, "real/zfs-get-compression.json")
	for name, want := range compressionValues {
		d := set.find(name)
		if d == nil || d.Compression != want || d.prop("compression") != (Property{Name: "compression", Value: want, Source: SourceLocal}) {
			t.Errorf("%s: %+v, want %s", name, d, want)
		}
	}
	// Any other value is passed on as it is, too.
	for _, v := range []string{"gzip-6", "zstd-19", "zstd-fast-1000", "future-9"} {
		out := strings.ReplaceAll(string(fixture(t, "real/zfs-get-compression.json")), `"value":"zstd-3"`, `"value":"`+v+`"`)
		set, err := parseDatasets([]byte(out))
		if err != nil || set.find("new/c-zstd-3").Compression != v {
			t.Errorf("%s: %v", v, err)
		}
	}
}

func TestParseLZ4Feature(t *testing.T) {
	get := func(data []byte) map[string]string {
		pools, _, err := parseList(data)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, p := range pools {
			m[p.Name] = p.LZ4Compress
		}
		return m
	}
	data := fixture(t, "real/list-lz4-feature.json")
	if got := get(data); !reflect.DeepEqual(got, map[string]string{"new": "active", "off": "active", "old": "disabled"}) {
		t.Errorf("%v", got)
	}
	for from, want := range map[string]string{"enabled": "enabled", "-": "unknown", "other": "unknown"} {
		if got := get([]byte(strings.ReplaceAll(string(data), `"value":"disabled"`, `"value":"`+from+`"`))); got["old"] != want {
			t.Errorf("%s: %v", from, got)
		}
	}
	// Without the property nothing is assumed.
	if got := get(fixture(t, "real/list-healthy.json")); got["tank"] != "unknown" {
		t.Errorf("missing: %v", got)
	}
}

func TestParseDatasetsErrors(t *testing.T) {
	ds := func(name, typ, props string) string {
		return `{"datasets":{"` + name + `":{"name":"` + name + `","type":"` + typ + `","pool":"tank","properties":{` + props + `}}}}`
	}
	for name, in := range map[string]string{
		"no JSON":         "cannot open",
		"cut off":         `{"datasets":{"tank":`,
		"no datasets":     `{"output_version":{}}`,
		"rounded used":    ds("tank", "FILESYSTEM", `"used":{"value":"1.5G"}`),
		"rounded quota":   ds("tank", "FILESYSTEM", `"quota":{"value":"10G"}`),
		"negative":        ds("tank", "FILESYSTEM", `"used":{"value":"-1"}`),
		"rounded recsize": ds("tank", "FILESYSTEM", `"recordsize":{"value":"128K"}`),
	} {
		if set, err := parseDatasets([]byte(in)); err == nil {
			t.Errorf("%s: no error, %+v", name, set)
		}
	}
	for _, in := range []string{"", "\n", `{"datasets":{}}`} {
		if set, err := parseDatasets([]byte(in)); err != nil || len(set.list) != 0 {
			t.Errorf("%q: %+v %v", in, set, err)
		}
	}
	// Names that are not shown still count as something below a dataset.
	set, err := parseDatasets([]byte(ds("tank/a/%recv", "FILESYSTEM", "")))
	if err != nil || len(set.list) != 0 || len(set.below("tank/a")) != 1 || len(set.below("tank/b")) != 0 {
		t.Errorf("hidden: %+v %v", set, err)
	}
}

func TestDatasetOrderAndSources(t *testing.T) {
	if compareDatasets("a/b", "a-b") >= 0 || compareDatasets("tank", "tank/a") >= 0 || compareDatasets("tank/a/z", "tank/a-b") >= 0 {
		t.Error("a dataset does not come directly before those below it")
	}
	for in, want := range map[string]string{"LOCAL": SourceLocal, "INHERITED": SourceInherited, "DEFAULT": SourceDefault,
		"RECEIVED": SourceReceived, "TEMPORARY": SourceTemporary, "NONE": SourceNone, "-": SourceNone, "": SourceNone, "NEW": SourceUnknown} {
		if got := propertySource(in); got != want {
			t.Errorf("source %q: %s", in, got)
		}
	}
}

// setDatasets answers the two zfs read commands.
func setDatasets(t *testing.T, s *Service, r *fakeRunner, get, snapshots string) {
	t.Helper()
	r.set(s.zfsPath, datasetArgs, fixture(t, get), nil)
	r.set(s.zfsPath, snapshotArgs, fixture(t, snapshots), nil)
}

func TestDatasetsService(t *testing.T) {
	s, r, log := testService(t, "real/healthy")
	setDatasets(t, s, r, "real/zfs-get-all.json", "zfs-snapshots-tank.json")
	st := s.Datasets(context.Background())
	if !st.Available || st.Error != "" || len(st.Datasets) != 6 {
		t.Fatalf("%+v", st)
	}
	for _, d := range st.Datasets {
		want := uint64(0)
		switch d.Name {
		case "tank/docs":
			want = 1
		case "tank/media":
			want = 4
		}
		if d.Snapshots == nil || *d.Snapshots != want {
			t.Errorf("%s: snapshots %v", d.Name, deref(d.Snapshots))
		}
	}

	// Only the snapshots fail: the list stays, the number is unknown.
	r.set(s.zfsPath, snapshotArgs, nil, errors.New("broken"))
	st = s.Datasets(context.Background())
	if st.Error != "" || len(st.Datasets) != 6 || st.Datasets[0].Snapshots != nil {
		t.Errorf("without snapshots: %+v", st)
	}

	// Everything fails: the last list, marked as stale; logged once.
	r.set(s.zfsPath, datasetArgs, nil, errors.New("broken"))
	for range 3 {
		st = s.Datasets(context.Background())
	}
	if st.Error != ErrorCommandFailed || st.StaleSince == nil || len(st.Datasets) != 6 {
		t.Errorf("stale: %+v", st)
	}
	if n := strings.Count(log.String(), "level=ERROR"); n != 1 {
		t.Errorf("%d errors logged: %s", n, log)
	}
	setDatasets(t, s, r, "real/zfs-get-all.json", "zfs-snapshots-tank.json")
	if st = s.Datasets(context.Background()); st.StaleSince != nil || !strings.Contains(log.String(), "works again") {
		t.Errorf("recovered: %+v, %s", st, log)
	}

	if err := os.Remove(s.zfsPath); err != nil {
		t.Fatal(err)
	}
	if st = s.Datasets(context.Background()); st.Available || st.Reason != ReasonZpoolMissing || st.Datasets == nil {
		t.Errorf("without zfs: %+v", st)
	}
}

// The revision changes with a property that is not in the list itself.
func TestDatasetRev(t *testing.T) {
	const name = "tank/docs"
	a, same := parseFixture(t, "real/zfs-get-all.json").find(name), parseFixture(t, "real/zfs-get-all.json").find(name)
	if a.Rev == "" || a.Rev != same.Rev {
		t.Errorf("rev %q and %q", a.Rev, same.Rev)
	}
	old := string(fixture(t, "real/zfs-get-all.json"))
	changed := strings.ReplaceAll(old, `"recordsize":{"value":"131072"`, `"recordsize":{"value":"65536"`)
	b, err := parseDatasets([]byte(changed))
	if err != nil || changed == old {
		t.Fatal("no change in the fixture", err)
	}
	if b.find(name).Rev == a.Rev {
		t.Error("rev did not change with the recordsize")
	}
}

func TestDatasetHandlers(t *testing.T) {
	s, r, _ := testService(t, "real/healthy")
	setDatasets(t, s, r, "real/zfs-get-volume-encrypted.json", "real/zfs-snapshots-details.json")
	mux := http.NewServeMux()
	s.Routes(mux)
	get := func(target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec
	}
	if rec := get("/api/datasets"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"tank/a/b"`) {
		t.Errorf("list: %d %s", rec.Code, rec.Body)
	}
	rec := get("/api/datasets/tank/a/b")
	var d DatasetDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || d.Name != "tank/a/b" || len(d.Properties) == 0 || d.Snapshots == nil || *d.Snapshots != 2 {
		t.Errorf("detail: %d %s", rec.Code, rec.Body)
	}
	if rec := get("/api/datasets/tank/with%20space"); rec.Code != http.StatusOK {
		t.Errorf("name with a space: %d", rec.Code)
	}
	for target, want := range map[string]int{
		"/api/datasets/tank/nope":     http.StatusNotFound,
		"/api/datasets/tank/a@one":    http.StatusBadRequest,
		"/api/datasets/-r":            http.StatusBadRequest,
		"/api/datasets/tank/a%3Brm":   http.StatusBadRequest,
		"/api/datasets/tank/a%00b":    http.StatusBadRequest,
		"/api/datasets/tank%2Fa%2Fb@": http.StatusBadRequest,
	} {
		if rec := get(target); rec.Code != want {
			t.Errorf("%s: %d, want %d", target, rec.Code, want)
		}
	}
	// Reading never passes a name from the request to zfs.
	for _, c := range r.calls {
		if strings.Contains(c, "tank") {
			t.Errorf("ran %q", c)
		}
	}
}
