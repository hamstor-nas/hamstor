// SPDX-License-Identifier: AGPL-3.0-only

package nfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

type fakeRunner struct {
	out   string
	calls []string
}

func (f *fakeRunner) Run(_ context.Context, path string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, strings.Join(append([]string{path}, args...), " "))
	return []byte(f.out), nil
}

func TestServiceState(t *testing.T) {
	// As systemctl show prints it for several units.
	r := &fakeRunner{out: "Id=nfs-server.service\nActiveState=active\nUnitFileState=enabled\n\nId=rpcbind.socket\nActiveState=active\nUnitFileState=enabled\n\n" +
		"Id=rpcbind.service\nActiveState=inactive\nUnitFileState=indirect\n\nId=rpc-statd.service\nActiveState=active\nUnitFileState=masked\n"}
	s, helpers, err := ServiceState(t.Context(), r)
	if err != nil || !s.Running || !s.Enabled || !slices.Equal(helpers, []string{"rpcbind.socket", "rpc-statd.service"}) {
		t.Errorf("%+v %v %v", s, helpers, err)
	}
	if r.calls[0] != "/usr/bin/systemctl show --property=Id,ActiveState,UnitFileState nfs-server.service rpcbind.socket rpcbind.service rpc-statd.service" {
		t.Error(r.calls)
	}
	r.out = "Id=nfs-server.service\nActiveState=failed\nUnitFileState=disabled\n"
	if s, helpers, _ := ServiceState(t.Context(), r); s.Running || s.Enabled || len(helpers) != 0 {
		t.Errorf("%+v %v", s, helpers)
	}
}

func TestReadConf(t *testing.T) {
	// nfsconf --dump of Debian 13 with the file of hamstor.
	r := &fakeRunner{out: "[general]\n pipefs-directory = /run/rpc_pipefs\n\n[mountd]\n manage-gids = y\n\n[nfsd]\n tcp = y\n udp = n\n vers2 = n\n vers3 = n\n vers4.0 = y\n\n[exportd \"x\"]\n a = b\n"}
	c, err := ReadConf(t.Context(), r, "/etc/nfs.conf")
	if err != nil || c.Get("nfsd", "vers3") != "n" || c.Get("NFSD", "vers3") != "" || c.Get("nfsd", "vers4.0") != "y" || c.Get("mountd", "manage-gids") != "y" || c.Get("nfsd", "port") != "" {
		t.Errorf("%v %v", c, err)
	}
	if r.calls[0] != "/usr/sbin/nfsconf --file /etc/nfs.conf --dump" {
		t.Error(r.calls)
	}
	for v, want := range map[string]int{"y": 1, "Yes": 1, "true": 1, "on": 1, "1": 1, "n": 0, "no": 0, "False": 0, "off": 0, "0": 0, "": -1, "maybe": -1} {
		got, ok := Bool(v)
		if !ok && want != -1 || ok && (want == 1) != got {
			t.Errorf("%q: %v %v", v, got, ok)
		}
	}
}

func TestReadVersions(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ReadVersions(dir); err == nil {
		t.Error("not running, but no error")
	}
	for _, c := range []struct {
		versions, ports string
		old, v4         bool
	}{
		{"+3 +4 +4.1 +4.2\n", "tcp 2049\nudp 2049\n", true, true}, // Debian's default
		{"-3 +4 +4.1 +4.2\n", "tcp 2049\n", false, true},          // set up
		{"-3 +4 +4.1 +4.2\n", "tcp 2049\nudp 2049\n", true, true},
		{"-2 -3 -4 -4.0 -4.1 -4.2\n", "tcp 2049\n", false, false},
	} {
		write("versions", c.versions)
		write("portlist", c.ports)
		if v, err := ReadVersions(dir); err != nil || v.Old != c.old || v.V4 != c.v4 {
			t.Errorf("%q %q: %+v %v", c.versions, c.ports, v, err)
		}
	}
	write("portlist", "")
	if _, err := ReadVersions(dir); err == nil {
		t.Error("no ports, but no error")
	}
}

func TestReadClients(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReadClients(dir); err == nil {
		t.Error("no directory, but no error")
	}
	for id, info := range map[string]string{
		// As the kernel writes it; the name is the host name of the client.
		"3": "clientid: 0x6a0c2b4e6763d0a5\naddress: \"127.0.0.1:713\"\nstatus: confirmed\nseconds from last renew: 4\nname: \"Linux NFSv4.2 client-a\"\nminor version: 2\n",
		"4": "address: \"[2001:db8::7]:833\"\nminor version: 0\n",
		"5": "address: \"x; rm -rf /:1\"\nminor version: 22\n",
		"6": "status: courtesy\n",
	} {
		if err := os.MkdirAll(filepath.Join(dir, "clients", id), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "clients", id, "info"), []byte(info), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadClients(dir)
	if err != nil || !slices.Equal(got, []Client{{"127.0.0.1", "2"}, {"2001:db8::7", "0"}}) {
		t.Errorf("%+v %v", got, err)
	}
}

func TestMessage(t *testing.T) {
	err := &sysexec.CommandError{Stderr: "\nexportfs: /etc/exports:1: unknown keyword \"bogus\"\x1b[0m\n\nline 2\nline 3\nline 4\n", Err: errors.New("exit status 1")}
	if got := Message(err); got != `exportfs: /etc/exports:1: unknown keyword "bogus"[0m line 2 line 3` {
		t.Errorf("%q", got)
	}
	if Message(errors.New("x")) != "" {
		t.Error("not a command")
	}
}

func TestReadHelpers(t *testing.T) {
	// As systemctl show prints it on Debian 13 after installing
	// nfs-kernel-server, with properties that are not asked for left out.
	debian := "Id=rpcbind.socket\nLoadState=loaded\nRequiredBy=rpc-statd.service rpcbind.service\nWantedBy=nfs-server.service sockets.target\nTriggeredBy=\n\n" +
		"Id=rpcbind.service\nLoadState=loaded\nRequiredBy=\nWantedBy=multi-user.target\nTriggeredBy=rpcbind.socket\n\n" +
		"Id=rpc-statd.service\nLoadState=loaded\nWantedBy=nfs-server.service\nConsistsOf=\n"
	r := &fakeRunner{out: debian}
	st, err := ReadHelpers(t.Context(), r)
	if err != nil || st.Masked || len(st.Users) != 0 {
		t.Errorf("%+v %v", st, err)
	}
	if r.calls[0] != "/usr/bin/systemctl show --property=Id,LoadState,RequiredBy,RequisiteOf,WantedBy,BoundBy,UpheldBy,ConsistsOf,TriggeredBy rpcbind.socket rpcbind.service rpc-statd.service" {
		t.Error(r.calls)
	}
	r.out = strings.Replace(debian, "RequiredBy=\n", "RequiredBy=ypbind.service x$y.service\nBoundBy=ypbind.service\n", 1)
	r.out = strings.Replace(r.out, "WantedBy=nfs-server.service\n", "WantedBy=nfs-server.service nfs-client.target\n", 1)
	if st, err := ReadHelpers(t.Context(), r); err != nil || !slices.Equal(st.Users, []string{"?", "nfs-client.target", "ypbind.service"}) {
		t.Errorf("%+v %v", st, err)
	}
	// Other properties do not count.
	r.out = strings.Replace(debian, "LoadState=loaded\n", "LoadState=loaded\nAfter=ypbind.service\nDescription=x y\n", 1)
	if st, _ := ReadHelpers(t.Context(), r); len(st.Users) != 0 {
		t.Errorf("%+v", st)
	}
	r.out = strings.ReplaceAll(debian, "LoadState=loaded", "LoadState=masked")
	if st, _ := ReadHelpers(t.Context(), r); !st.Masked {
		t.Errorf("%+v", st)
	}
	// One masked, two not: still to do.
	r.out = strings.Replace(debian, "LoadState=loaded", "LoadState=masked", 1)
	if st, _ := ReadHelpers(t.Context(), r); st.Masked {
		t.Errorf("%+v", st)
	}
	r.out = "Id=rpcbind.socket\nLoadState=loaded\n"
	if _, err := ReadHelpers(t.Context(), r); err == nil {
		t.Error("output of one unit accepted")
	}
}

func TestOldMounts(t *testing.T) {
	dir := t.TempDir()
	mounts, fstab := filepath.Join(dir, "mounts"), filepath.Join(dir, "fstab")
	write := func(name, s string) {
		if err := os.WriteFile(name, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(mounts, "/dev/sda1 / ext4 rw 0 0\nsrv:/a /mnt/v4 nfs4 rw,vers=4.2 0 0\nsrv:/b /mnt/old\\040one nfs rw,vers=3 0 0\nsrv:/c /mnt/\\033[31mred nfs rw 0 0\n")
	write(fstab, "# srv:/x /mnt/x nfs defaults 0 0\n\nUUID=1 / ext4 defaults 0 1\nsrv:/d /mnt/d nfs defaults 0 0\nsrv:/e /mnt/e nfs vers=4,_netdev 0 0\n"+
		"srv:/f /mnt/f nfs nfsvers=4.1\nsrv:/g /mnt/g nfs vers=3\nsrv:/h /mnt/h nfs\nsrv:/b /mnt/old\\040one nfs vers=3\nsrv:/i /mnt/i nfs4 defaults\n")
	got, err := OldMounts(mounts, fstab)
	want := []string{"/mnt/old one", "/mnt/[31mred", "/mnt/d", "/mnt/g", "/mnt/h"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%q %v", got, err)
	}
	if got, err := OldMounts(mounts, filepath.Join(dir, "none")); err != nil || len(got) != 2 {
		t.Errorf("without fstab: %q %v", got, err)
	}
	if _, err := OldMounts(filepath.Join(dir, "none"), fstab); err == nil {
		t.Error("a missing mount table is no error")
	}
	if _, err := OldMounts(dir, fstab); err == nil {
		t.Error("a directory is no error")
	}
}
