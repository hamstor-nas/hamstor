// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestValidDatasetName(t *testing.T) {
	long := strings.Repeat("a", 250)
	for _, ok := range []string{"tank", "tank/a", "tank/a/b/c", "tank/A_b-c.d:e", "tank/-x", "tank/1", "tank/" + long} {
		if !ValidDatasetName(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{
		"", "/", "/tank", "tank/", "tank//a", "tank/a/", "-r", "-r/a", "1tank/a", "tank/.", "tank/..", "tank/../a", "tank/a/..",
		"tank/a b", "my tank/a", "tank/a@s", "tank/a#b", "tank/a%b", "tank/a;rm", "tank/$(id)", "tank/`id`", "tank/a\nb", "tank/a\x00",
		"tank/a=b", "tank/a,b", "tank/ä", "tank/a\\b", "tank/a'b", "tank/a\"b", "tank/a*", "tank/{a}", "tank/a\t", "mirror/a", "tank/" + long + "a",
	} {
		if ValidDatasetName(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, bad := range []string{"", ".", "..", "a/b", "/", "a b", "a@b", "a\n"} {
		if ValidDatasetComponent(bad) {
			t.Errorf("component %q accepted", bad)
		}
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]uint64{"1K": 1 << 10, "500M": 500 << 20, "2G": 2 << 30, "1T": 1 << 40, "8191P": 8191 << 50} {
		if got, ok := parseSize(in); !ok || got != want {
			t.Errorf("%s: %d %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "0", "0G", "500", "1g", "1GB", "1GiB", "1.5G", "-1G", "+1G", " 1G", "1G ", "1 G", "01G", "1e3G",
		"8192P", "9999999999999999999P", "99999999999999999999K", "G", "none", "1G\n", "1G;", "0x10G", "１G"} {
		if n, ok := parseSize(bad); ok {
			t.Errorf("%q accepted as %d", bad, n)
		}
	}
}

func TestPropertyValues(t *testing.T) {
	for _, tc := range []struct {
		prop, value, want string
	}{
		{"compression", "lz4", "lz4"}, {"compression", "zstd", "zstd"}, {"compression", "off", "off"}, {"compression", "inherit", "inherit"},
		{"recordsize", "4K", "4096"}, {"recordsize", "128K", "131072"}, {"recordsize", "1M", "1048576"},
		{"atime", "on", "on"}, {"readonly", "off", "off"}, {"readonly", "inherit", "inherit"},
		{"acltype", "posix", "posix"}, {"xattr", "sa", "sa"}, {"dnodesize", "auto", "auto"},
		{"quota", "none", "none"}, {"quota", "10G", strconv.Itoa(10 << 30)}, {"refreservation", "1M", "1048576"},
		{"canmount", "noauto", "noauto"},
		{"mountpoint", "none", "none"}, {"mountpoint", "/srv/data", "/srv/data"}, {"mountpoint", "inherit", "inherit"},
	} {
		p, _ := datasetPropNamed(tc.prop)
		if got, ok := p.argument(tc.value); !ok || got != tc.want {
			t.Errorf("%s=%s: %q %v", tc.prop, tc.value, got, ok)
		}
	}
	hostile := []string{"", " ", "-r", "-o", "--help", "on off", "on\n", "ON", "on;id", "$(id)", "`id`", "on,quota=1", "on\x00", "a=b", "../x", "legacy "}
	for _, p := range datasetProps {
		for _, v := range hostile {
			if got, ok := p.argument(v); ok {
				t.Errorf("%s=%q accepted as %q", p.name, v, got)
			}
		}
	}
	for _, tc := range [][2]string{
		{"compression", "gzip-9"}, {"compression", "zstd-19"}, {"recordsize", "2M"}, {"recordsize", "16M"}, {"recordsize", "512"}, {"recordsize", "3K"},
		{"recordsize", "131072"}, {"recordsize", "none"}, {"quota", "inherit"}, {"quota", "0"}, {"reservation", "inherit"}, {"refquota", "100"},
		{"canmount", "inherit"}, {"xattr", "on"}, {"dnodesize", "16k"},
		{"mountpoint", "/"}, {"mountpoint", "/etc"}, {"mountpoint", "/usr/local"}, {"mountpoint", "srv/data"}, {"mountpoint", "/srv/../etc"},
		{"mountpoint", "/srv//a"}, {"mountpoint", "/srv/a/"}, {"mountpoint", "/srv/a\nb"}, {"mountpoint", "legacy"}, {"mountpoint", "/etc/hamstor"},
	} {
		p, ok := datasetPropNamed(tc[0])
		if !ok {
			t.Fatalf("no property %s", tc[0])
		}
		if got, ok := p.argument(tc[1]); ok {
			t.Errorf("%s=%q accepted as %q", tc[0], tc[1], got)
		}
	}
}

// Every property that can be set is shown, and only those that are safe to
// inherit are marked so (zfs refuses the others).
func TestPropertyTable(t *testing.T) {
	var names, notInheritable []string
	for _, p := range datasetProps {
		names = append(names, p.name)
		if !p.inheritable {
			notInheritable = append(notInheritable, p.name)
		}
		if !strings.Contains(" "+strings.Join(shownProps, " ")+" ", " "+p.name+" ") {
			t.Errorf("%s can be set but is not shown", p.name)
		}
	}
	if len(names) != 13 {
		t.Errorf("properties %v", names)
	}
	if want := []string{"quota", "reservation", "refquota", "refreservation", "canmount"}; !reflect.DeepEqual(notInheritable, want) {
		t.Errorf("not inheritable: %v", notInheritable)
	}
	for _, p := range []string{"sync", "copies", "encryption", "keystatus", "used", "exec", "setuid", "sharenfs", "sharesmb", "user:x", "-o"} {
		if _, ok := datasetPropNamed(p); ok {
			t.Errorf("%s can be set", p)
		}
	}
}

func TestCheckChanges(t *testing.T) {
	changes, code, _ := checkChanges(map[string]string{"readonly": "on", "mountpoint": "/srv/x", "quota": "1G", "atime": "inherit"})
	var got []string
	for _, c := range changes {
		got = append(got, c.name+"="+c.value)
	}
	if want := []string{"atime=inherit", "quota=1073741824", "mountpoint=/srv/x", "readonly=on"}; code != "" || !reflect.DeepEqual(got, want) {
		t.Errorf("%v %s", got, code)
	}
	for _, tc := range []struct {
		props      map[string]string
		code, prop string
	}{
		{map[string]string{"sharenfs": "on"}, CodeInvalidProperty, ""},
		{map[string]string{"atime": "on", "exec": "off"}, CodeInvalidProperty, ""},
		{map[string]string{"sync": "disabled"}, CodeInvalidProperty, ""},
		{map[string]string{"-o": "x"}, CodeInvalidProperty, ""},
		{map[string]string{"quota": "10"}, CodeInvalidPropertyValue, "quota"},
		{map[string]string{"mountpoint": "/etc"}, CodeInvalidMountpoint, "mountpoint"},
	} {
		if _, code, prop := checkChanges(tc.props); code != tc.code || prop != tc.prop {
			t.Errorf("%v: %s %s", tc.props, code, prop)
		}
	}
}

func TestDatasetCommands(t *testing.T) {
	changes := []propChange{{name: "compression", value: "zstd"}, {name: "atime", value: ValueInherit}, {name: "quota", value: "1024"}}
	if got := strings.Join(createDatasetArgs("tank/a", changes), " "); got != "create -o compression=zstd -o quota=1024 tank/a" {
		t.Error(got)
	}
	if got := strings.Join(createDatasetArgs("tank/a", nil), " "); got != "create tank/a" {
		t.Error(got)
	}
	if got := strings.Join(changeArgs("tank/a", changes[0]), " "); got != "set compression=zstd tank/a" {
		t.Error(got)
	}
	if got := strings.Join(changeArgs("tank/a", changes[1]), " "); got != "inherit atime tank/a" {
		t.Error(got)
	}
}

func TestOrderChanges(t *testing.T) {
	order := func(quota, reservation, oldReservation string) string {
		c := []propChange{{name: "atime", value: "on"}, {name: "quota", value: quota}, {name: "reservation", value: reservation, old: oldReservation}}
		orderChanges(c)
		return c[1].name
	}
	if got := order("10", "5", "20"); got != "reservation" {
		t.Errorf("smaller: %s first", got)
	}
	if got := order("10", "none", "20"); got != "reservation" {
		t.Errorf("removed: %s first", got)
	}
	if got := order("30", "25", "20"); got != "quota" {
		t.Errorf("larger: %s first", got)
	}
}

func TestInheritors(t *testing.T) {
	set := parseFixture(t, "real/zfs-get-all.json")
	// tank/backup has its own mountpoint; the other four below tank follow.
	if n := set.inheritors("tank", []propChange{{name: "mountpoint"}}); n != 4 {
		t.Errorf("mountpoint of tank: %d", n)
	}
	if n := set.inheritors("tank", []propChange{{name: "quota"}}); n != 0 {
		t.Errorf("a quota is not inherited: %d", n)
	}
	if n := set.inheritors("tank/media", []propChange{{name: "compression"}}); n != 1 {
		t.Errorf("compression of tank/media: %d", n)
	}
	if n := set.inheritors("tank/media", []propChange{{name: "recordsize"}}); n != 0 {
		t.Errorf("tank/media/video has its own recordsize: %d", n)
	}
}

func TestInheritedMountpoint(t *testing.T) {
	for _, tc := range [][3]string{{"/srv", "tank/a", "/srv/a"}, {"/", "tank/a", "/a"}, {"none", "tank/a", "none"}, {"legacy", "tank/a", "legacy"}} {
		if got := inheritedMountpoint(tc[0], tc[1]); got != tc[2] {
			t.Errorf("%v: %s", tc, got)
		}
	}
}
