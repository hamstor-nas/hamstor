// SPDX-License-Identifier: AGPL-3.0-only

package shares

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/nfs"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

func TestParseClient(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.10":    "192.0.2.10",
		"192.0.2.10/32": "192.0.2.10",
		"192.0.2.0/24":  "192.0.2.0/24",
		"10.0.0.0/8":    "10.0.0.0/8",
		"2001:DB8::1":   "2001:db8::1",
		"2001:db8::/32": "2001:db8::/32",
		"fd00::/8":      "fd00::/8",
		"::1":           "::1",
		"127.0.0.1":     "127.0.0.1",
	} {
		if got, _, reason := ParseClient(in); got != want || reason != "" {
			t.Errorf("%q: %q %s, want %q", in, got, reason, want)
		}
	}
	for in, want := range map[string]string{
		"":                               ClientInvalid,
		"*":                              ClientInvalid,
		"0.0.0.0/0":                      ClientEverybody,
		"::/0":                           ClientEverybody,
		"10.0.0.1/24":                    ClientNotNetwork,
		"2001:db8::1/32":                 ClientNotNetwork,
		"::ffff:192.0.2.1":               ClientMapped,
		"::ffff:192.0.2.0/120":           ClientMapped,
		"host.example":                   ClientInvalid,
		"nas":                            ClientInvalid,
		"@trusted":                       ClientInvalid,
		"*.example.org":                  ClientInvalid,
		"192.0.2.*":                      ClientInvalid,
		"192.0.2.1(rw,no_root_squash)":   ClientInvalid,
		"10.0.0.1(rw,no_root_squash)":    ClientInvalid,
		"192.0.2.1 *(rw)":                ClientInvalid,
		"192.0.2.1\n/ *(rw)":             ClientInvalid,
		"192.0.2.1\t":                    ClientInvalid,
		" 192.0.2.1":                     ClientInvalid,
		"-o":                             ClientInvalid,
		"192.0.2.1,192.0.2.2":            ClientInvalid,
		"192.0.2.0/24/24":                ClientInvalid,
		"010.0.0.1":                      ClientInvalid,
		"192.0.2.256":                    ClientInvalid,
		"192.0.2":                        ClientInvalid,
		"192.0.2.0/33":                   ClientInvalid,
		"192.0.2.0/-1":                   ClientInvalid,
		"192.0.2.0/ 24":                  ClientInvalid,
		"fe80::1%eth0":                   ClientInvalid,
		"[2001:db8::1]":                  ClientInvalid,
		"0.0.0.0":                        ClientInvalid,
		"::":                             ClientInvalid,
		"224.0.0.1":                      ClientInvalid,
		"ff02::1":                        ClientInvalid,
		"255.255.255.255":                ClientInvalid,
		"１９２.0.2.1":                      ClientInvalid,
		strings.Repeat("1", 65):          ClientInvalid,
		"2001:db8:0:0:0:0:0:1:2":         ClientInvalid,
		"192.0.2.1\x00":                  ClientInvalid,
		"gss/krb5":                       ClientInvalid,
		"192.0.2.1/24\"":                 ClientInvalid,
		"10.0.0.0/8#":                    ClientInvalid,
		"10.0.0.0/8\\":                   ClientInvalid,
		"0.0.0.0/1":                      "", // not everybody, but nearly: a warning
		"2001:db8::1/128 2001:db8::2/12": ClientInvalid,
	} {
		got, p, reason := ParseClient(in)
		if reason != want || reason != "" && got != "" {
			t.Errorf("%q: %q %q, want %q", in, got, reason, want)
		}
		if reason == ClientNotNetwork && p.String() != map[string]string{"10.0.0.1/24": "10.0.0.0/24", "2001:db8::1/32": "2001:db8::/32"}[in] {
			t.Errorf("%q: suggestion %s", in, p)
		}
	}
}

func TestPublic(t *testing.T) {
	for in, want := range map[string]bool{
		"192.168.1.0/24": false, "10.0.0.0/8": false, "172.16.0.0/12": false, "172.0.0.0/11": true, "127.0.0.1": false,
		"fd12:3456::/48": false, "fe80::/64": false, "::1": false, "192.0.2.0/24": true, "2001:db8::/32": true, "8.8.8.8": true, "0.0.0.0/1": true,
		"100.64.0.0/10": true,
	} {
		_, p, reason := ParseClient(in)
		if reason != "" || Public(p) != want {
			t.Errorf("%s: %v %s", in, Public(p), reason)
		}
	}
}

func TestCheckClients(t *testing.T) {
	list, reason, _ := checkClients([]Client{{"192.168.1.0/24", false}, {"10.0.0.5", true}, {"FD00::/8", true}})
	if reason != "" || !slices.Equal(list, []Client{{"10.0.0.5", true}, {"192.168.1.0/24", false}, {"fd00::/8", true}}) {
		t.Errorf("%v %s", list, reason)
	}
	for _, c := range []struct {
		in     []Client
		reason string
		detail string
	}{
		{nil, ClientNone, ""},
		{[]Client{}, ClientNone, ""},
		{[]Client{{"192.168.1.0/24", false}, {"192.168.1.7", true}}, ClientOverlap, "192.168.1.0/24, 192.168.1.7"},
		{[]Client{{"10.0.0.1", false}, {"10.0.0.1", true}}, ClientOverlap, "10.0.0.1, 10.0.0.1"},
		{[]Client{{"10.0.0.1", false}, {"10.0.0.1/32", false}}, ClientOverlap, "10.0.0.1, 10.0.0.1"},
		{[]Client{{"10.0.0.1/8", false}}, ClientNotNetwork, "10.0.0.0/8"},
		{[]Client{{"10.0.0.1", false}, {"*", true}}, ClientInvalid, ""},
	} {
		if _, reason, detail := checkClients(c.in); reason != c.reason || detail != c.detail {
			t.Errorf("%v: %s %q", c.in, reason, detail)
		}
	}
	many := make([]Client, maxClients+1)
	for i := range many {
		many[i] = Client{Address: "10.0." + string(rune('0'+i/10)) + string(rune('0'+i%10)) + ".1"}
	}
	if _, reason, _ := checkClients(many); reason != ClientTooMany {
		t.Error(reason)
	}
}

var goldenExports = []Export{
	{Dataset: "tank/media", Path: "/tank/media", Clients: []Client{{"192.168.1.0/24", false}, {"192.168.2.20", true}}},
	{Dataset: "tank/backup", Path: "/tank/backup", Clients: []Client{{"fd00:1234::/64", true}}},
}

func TestExportsFile(t *testing.T) {
	for i := range goldenExports {
		goldenExports[i].Clients = sortedClients(goldenExports[i].Clients)
	}
	for file, got := range map[string][]byte{"testdata/hamstor.exports": renderExports(goldenExports), "testdata/hamstor-nfs.conf": renderNFSConf()} {
		if *update {
			if err := os.WriteFile(file, got, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if want, err := os.ReadFile(file); err != nil || string(want) != string(got) {
			t.Errorf("differs from %s (%v); check it and run with -update:\n%s", file, err, got)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "hamstor.exports")
	if err := os.WriteFile(path, renderExports(goldenExports), 0o644); err != nil {
		t.Fatal(err)
	}
	list, state, err := readExports(path)
	if err != nil || state != fileOK || len(list) != 2 || list[0].Dataset != "tank/backup" {
		t.Errorf("%v %v %v", list, state, err)
	}
	// Anything else in the file is a change by hand.
	text := string(renderExports(goldenExports))
	for name, changed := range map[string]string{
		"line":         strings.Replace(text, "(ro,", "(rw,", 1),
		"option":       strings.Replace(text, "root_squash,", "no_root_squash,", 1),
		"extra line":   text + "/tank *(rw)\n",
		"other client": strings.Replace(text, `"192.168.2.20"`, `"192.168.2.21"`, 1),
		// JSON that is valid, but not something hamstor writes.
		"injected client": strings.Replace(text, `"192.168.2.20"`, `"192.168.2.20(rw,no_root_squash)"`, 1),
		"world":           strings.Replace(text, `"192.168.2.20"`, `"0.0.0.0/0"`, 1),
		"path":            strings.Replace(text, `"/tank/media"`, `"/tank/media *(rw)\n/etc"`, 1),
		"system path":     strings.Replace(text, `"/tank/media"`, `"/etc"`, 1),
		"no clients":      strings.Replace(text, `"clients":[{"address":"fd00:1234::/64","write":true}]`, `"clients":[]`, 1),
		"unknown field":   strings.Replace(text, `"clients":`, `"options":"no_root_squash","clients":`, 1),
		"twice":           text + strings.Split(text, "\n\n")[1] + "\n",
		"no header":       strings.Replace(text, headerPrefix, "# x: ", 1),
	} {
		if err := os.WriteFile(path, []byte(changed), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, state, _ := readExports(path); state != fileModified {
			t.Errorf("%s: %v", name, state)
		}
	}
	if err := os.WriteFile(path, []byte(strings.Replace(text, headerPrefix+"1", headerPrefix+"0", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, state, _ := readExports(path); state != fileModified {
		t.Errorf("version 0: %v", state)
	}
}

func TestNFSNotInstalled(t *testing.T) {
	e := newNFSEnv(t)
	e.svc.nfsInstalled = func() bool { return false }
	if l := e.list(); l.Installed || l.Service != nil || len(e.calls) > 0 && slices.ContainsFunc(e.calls, func(c string) bool { return strings.Contains(c, "nfs") }) {
		t.Errorf("%+v %v", l, e.calls)
	}
	for _, a := range []string{"setup", "create", "update", "delete"} {
		e.nfsRefused("/"+a, `{"confirm":true,"confirm_name":"tank/media","dataset":"tank/media","clients":[{"address":"192.168.1.0/24"}]}`, CodeNFSNotInstalled)
	}
}

func TestNFSSetup(t *testing.T) {
	e := newNFSEnv(t)
	l := e.list()
	if !l.Installed || l.Setup != SetupNeeded || len(l.Problems) != 0 || l.Service == nil || !l.Service.Running || !slices.Equal(l.Helpers, []string{"rpcbind.socket", "rpc-statd.service"}) {
		t.Errorf("%+v", l)
	}
	for _, a := range []string{"create", "update"} {
		e.nfsRefused("/"+a, `{"confirm":true,"dataset":"tank/media","clients":[{"address":"192.168.1.0/24"}]}`, map[string]string{"create": CodeNFSNotSetUp, "update": CodeExportNotFound}[a])
	}
	p := e.nfsPreview("/setup", `{}`)
	if p.Dataset != "nfs" || p.Config != string(renderNFSConf()) || p.Exports != string(renderExports(nil)) || len(p.Backups) != 0 ||
		!slices.Equal(p.Commands, []string{"/usr/bin/systemctl restart nfs-server.service", "/usr/bin/systemctl mask --now rpcbind.socket rpcbind.service rpc-statd.service"}) || !slices.Equal(p.Files, []string{e.svc.nfs.exports, e.svc.nfs.conf}) {
		t.Errorf("%+v", p)
	}
	if len(e.nfsChanges()) > 0 || e.get("nfs.conf.d/hamstor.conf") != "" {
		t.Error("the preview changed something")
	}
	e.nfsRefused("/setup", `{}`, "confirmation_required")
	e.nfsOK("/setup", `{"confirm":true}`)
	if e.get("nfs.conf.d/hamstor.conf") != string(renderNFSConf()) || e.get("exports.d/hamstor.exports") != string(renderExports(nil)) || e.get("proc/versions") != "-3 +4 +4.1 +4.2\n" || e.get("proc/portlist") != "tcp 2049\n" {
		t.Error(e.files())
	}
	if e.get("nfs.conf") == "" || !strings.Contains(e.get("exports"), "access control list") {
		t.Error("a file of the admin was changed")
	}
	if l := e.list(); l.Setup != SetupOK || len(l.Problems) != 0 {
		t.Errorf("%+v", l)
	}
	if !strings.Contains(e.log.String(), "action=share.nfs.setup target=nfs helpers=masked result=success") {
		t.Error(e.log)
	}
	e.nfsRefused("/setup", `{"confirm":true}`, CodeNFSNothingToDo)

	// Written, but not active: the setup only restarts.
	e.put("proc/versions", "+3 +4 +4.1 +4.2\n")
	if l := e.list(); l.Setup != SetupNeeded {
		t.Errorf("%+v", l)
	}
	e.nfsRefused("/create", `{"confirm":true,"dataset":"tank/media","clients":[{"address":"192.168.1.0/24"}]}`, CodeNFSNotSetUp)
	e.nfsOK("/setup", `{"confirm":true}`)
	// Changed by hand: nothing is written any more, but access can be taken away? No: the list is not known.
	e.put("nfs.conf.d/hamstor.conf", string(renderNFSConf())+"vers3=y\n")
	if l := e.list(); l.Setup != SetupModified {
		t.Errorf("%+v", l)
	}
	e.nfsRefused("/setup", `{"confirm":true}`, CodeNFSModified)
}

// The setup refuses and changes nothing when the configuration of the admin is
// in the way.
func TestNFSConflicts(t *testing.T) {
	for name, c := range map[string]struct {
		change  func(*nfsEnv)
		problem Problem
	}{
		"vers3 in nfs.conf":   {func(e *nfsEnv) { e.put("nfs.conf", "[nfsd]\nvers3=y\n") }, Problem{Code: ProblemNFSSetting, Detail: "vers3=y"}},
		"udp in conf.d":       {func(e *nfsEnv) { e.put("nfs.conf.d/local.conf", "[nfsd]\nudp=yes\n") }, Problem{Code: ProblemNFSSetting, Detail: "udp=yes"}},
		"rdma":                {func(e *nfsEnv) { e.put("nfs.conf.d/r.conf", "[nfsd]\nrdma=20049\n") }, Problem{Code: ProblemNFSSetting, Detail: "rdma=20049"}},
		"rdma on":             {func(e *nfsEnv) { e.put("nfs.conf", "[nfsd]\nrdma=y\n") }, Problem{Code: ProblemNFSSetting, Detail: "rdma=y"}},
		"other port":          {func(e *nfsEnv) { e.put("nfs.conf", "[nfsd]\nport=3049\n") }, Problem{Code: ProblemNFSSetting, Detail: "port=3049"}},
		"rootdir":             {func(e *nfsEnv) { e.put("nfs.conf", "[exports]\nrootdir=/export\n") }, Problem{Code: ProblemNFSRootdir, Detail: "/export"}},
		"kerberos":            {func(e *nfsEnv) { e.put("exports", "/srv/k 192.168.1.0/24(rw,sec=krb5p)\n") }, Problem{Code: ProblemNFSKerberos, Detail: "/srv/k"}},
		"kerberos default":    {func(e *nfsEnv) { e.put("exports.d/k.exports", "/srv/k -sec=sys:krb5 192.168.1.0/24\n") }, Problem{Code: ProblemNFSKerberos, Detail: "/srv/k"}},
		"fsid=0":              {func(e *nfsEnv) { e.put("exports", "/srv 192.168.1.0/24(ro,fsid=0,crossmnt)\n") }, Problem{Code: ProblemNFSRoot, Detail: "/srv"}},
		"fsid=root":           {func(e *nfsEnv) { e.put("exports", "\"/srv/a b\" \\\n  192.168.1.0/24(ro,fsid=root)\n") }, Problem{Code: ProblemNFSRoot, Detail: "/srv/a b"}},
		"v3 clients":          {func(e *nfsEnv) { e.put("rmtab", "192.168.1.5:/srv:0x00000001\n") }, Problem{Code: ProblemNFSv3Clients, Detail: "1"}},
		"invalid nfs.conf":    {func(e *nfsEnv) { e.put("nfs.conf.d/x.conf", "[nfsd\n") }, Problem{Code: ProblemNFSInvalid}},
		"later file wins":     {func(e *nfsEnv) { e.put("nfs.conf.d/zz.conf", "[nfsd]\nvers3=y\n") }, Problem{Code: ProblemNFSSetting, Detail: "vers3=y"}},
		"nfsconf fails":       {func(e *nfsEnv) { e.fail[nfs.NfsconfPath+" --file"] = errors.New("exit status 1") }, Problem{Code: ProblemNFSInvalid}},
		"other export failed": {func(e *nfsEnv) { e.fail[nfs.NfsconfPath+" --file"] = &sysexec.CommandError{Stderr: "nfsconf: bad\n"} }, Problem{Code: ProblemNFSInvalid, Detail: "nfsconf: bad"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newNFSEnv(t)
			c.change(e)
			l := e.list()
			if len(l.Problems) == 0 || l.Problems[0].Code != c.problem.Code || c.problem.Detail != "" && l.Problems[0].Detail != c.problem.Detail {
				t.Errorf("%+v", l.Problems)
			}
			got := e.nfsRefused("/setup", `{"confirm":true}`, CodeNFSConflict)
			if len(got.Problems) == 0 || got.Problems[0] != l.Problems[0] {
				t.Errorf("%+v", got)
			}
			if _, err := os.Stat(e.svc.nfs.conf); err == nil {
				t.Error("written")
			}
		})
	}
	// Ignored: a file of the admin that is not read, and a value that is
	// the same as ours.
	e := newNFSEnv(t)
	e.put("nfs.conf.d/old.conf.bak", "[nfsd]\nvers3=y\n")
	e.put("nfs.conf", "[nfsd]\nvers3=no\ntcp=1\nrdma=n\n")
	e.put("exports", "/srv 192.168.1.0/24(rw,sec=sys)\n")
	e.put("rmtab", "192.168.1.5:/srv:0x00000001\n")
	e.put("proc/versions", "-3 +4 +4.1 +4.2\n")
	e.put("proc/portlist", "tcp 2049\n")
	if l := e.list(); len(l.Problems) != 0 || len(l.Others) != 1 || l.Others[0].Path != "/srv" {
		t.Errorf("%+v", l)
	}
	// A file read after ours, written after the setup.
	e.nfsSetup()
	e.put("nfs.conf.d/zz.conf", "[nfsd]\nvers4=n\n")
	l := e.list()
	if len(l.Problems) != 1 || l.Problems[0] != (Problem{Code: ProblemNFSSetting, Detail: "vers4=n"}) {
		t.Errorf("%+v", l.Problems)
	}
}

func TestExports(t *testing.T) {
	e := newNFSEnv(t).nfsSetup()
	e.put("exports", "/tank 192.168.1.0/24(ro,crossmnt)\n/srv/x *(rw)\n")
	body := `{"confirm":true,"dataset":"tank/media","clients":[{"address":"192.168.1.0/24"},{"address":"2001:DB8::7","write":true}]}`
	p := e.nfsPreview("/create", body)
	if p.Exports != "/tank/media 192.168.1.0/24(ro,sync,secure,root_squash,no_all_squash,no_subtree_check,sec=sys,crossmnt) 2001:db8::7(rw,sync,secure,root_squash,no_all_squash,no_subtree_check,sec=sys,crossmnt)" ||
		!slices.Equal(p.Commands, []string{"/usr/sbin/exportfs -r"}) || len(p.Warnings) != 1 || p.Warnings[0] != (Problem{Code: NoticePublic, Detail: "2001:db8::7"}) ||
		!slices.Equal(p.PublicWrite, []string{"2001:db8::7"}) {
		t.Errorf("%+v", p)
	}
	e.nfsRefused("/create", body, CodePublicWrite)
	body = strings.Replace(body, `{"confirm":true,`, `{"confirm":true,"confirm_public_write":true,`, 1)
	e.nfsOK("/create", body)
	if !strings.Contains(e.get("etab"), "/tank/media\t2001:db8::7(rw,") || !slices.Equal(e.nfsChanges(), []string{"/usr/sbin/exportfs|-r"}) {
		t.Errorf("%s %v", e.get("etab"), e.calls)
	}
	if !strings.Contains(e.log.String(), "action=share.nfs.create target=tank/media result=success old_path=none old_read=none old_write=none new_path=/tank/media new_read=192.168.1.0/24 new_write=2001:db8::7") {
		t.Error(e.log)
	}
	l := e.list()
	if len(l.Exports) != 1 || l.Exports[0].Dataset != "tank/media" || !slices.Equal(l.Exports[0].Public, []string{"2001:db8::7"}) || !slices.Equal(l.Exports[0].Overlaps, []string{"/tank"}) || !l.Exports[0].Mounted {
		t.Errorf("%+v", l.Exports)
	}
	if i := slices.IndexFunc(l.Targets, func(t Target) bool { return t.Dataset == "tank/media" }); l.Targets[i].Reason != ReasonExported {
		t.Errorf("%+v", l.Targets)
	}
	// The datasets module refuses to destroy or move it.
	if list, err := e.svc.Shares(); err != nil || len(list) != 1 || list[0].Name != "NFS /tank/media" || list[0].Dataset != "tank/media" {
		t.Errorf("%v %v", list, err)
	}

	e.nfsRefused("/create", body, CodeNotShareable)
	e.nfsRefused("/update", `{"confirm":true,"dataset":"tank/media","clients":[{"address":"2001:db8::7","write":true},{"address":"192.168.1.0/24"}]}`, CodeExportNoChanges)
	e.nfsOK("/update", `{"confirm":true,"dataset":"tank/media","clients":[{"address":"192.168.1.0/24","write":true}]}`)
	if !strings.Contains(e.get("etab"), "/tank/media\t192.168.1.0/24(rw,") || strings.Contains(e.get("etab"), "2001:db8::7") {
		t.Error(e.get("etab"))
	}
	e.nfsRefused("/delete", `{"confirm":true,"dataset":"tank/media"}`, "confirmation_required")
	e.nfsRefused("/delete", `{"confirm":true,"dataset":"tank/media","confirm_name":"tank"}`, "confirmation_mismatch")
	// Taking access away works also with a conflict.
	e.put("nfs.conf.d/zz.conf", "[nfsd]\nvers3=y\n")
	e.nfsRefused("/update", `{"confirm":true,"dataset":"tank/media","clients":[{"address":"192.168.1.0/24"}]}`, CodeNFSConflict)
	if p := e.nfsPreview("/delete", `{"dataset":"tank/media"}`); p.Confirm != "typed" || p.Exports != "" {
		t.Errorf("%+v", p)
	}
	e.nfsOK("/delete", `{"confirm":true,"dataset":"tank/media","confirm_name":"tank/media"}`)
	if strings.Contains(e.get("etab"), "/tank/media") || e.get("exports.d/hamstor.exports") != string(renderExports(nil)) {
		t.Error(e.files())
	}
	e.nfsRefused("/delete", `{"confirm":true,"dataset":"tank/media","confirm_name":"tank/media"}`, CodeExportNotFound)
}

// Write access for a client outside of private networks needs its own
// confirmation, in the API and not only in the dialog.
func TestExportPublicWrite(t *testing.T) {
	e := newNFSEnv(t).nfsSetup()
	for _, c := range []struct {
		client string
		write  bool
		needed bool
	}{
		{"192.168.1.0/24", true, false},
		{"10.1.2.3", true, false},
		{"127.0.0.1", true, false},
		{"169.254.0.0/16", true, false},
		{"fd12:3456::/48", true, false},
		{"fe80::/64", true, false},
		{"::1", true, false},
		{"192.0.2.7", true, true},
		{"100.64.0.0/10", true, true},
		{"2001:db8::/32", true, true},
		{"2001:db8::7", true, true},
		// Partly outside of a private network counts as outside.
		{"172.0.0.0/11", true, true},
		{"fc00::/6", true, true},
		// Reading is not affected.
		{"192.0.2.7", false, false},
		{"2001:db8::/32", false, false},
	} {
		body := fmt.Sprintf(`{"confirm":true,"dataset":"tank/media","clients":[{"address":%q,"write":%t}]}`, c.client, c.write)
		confirmed := strings.Replace(body, `{"confirm":true,`, `{"confirm":true,"confirm_public_write":true,`, 1)
		p := e.nfsPreview("/create", body)
		if c.needed != (len(p.PublicWrite) == 1) {
			t.Errorf("%s write=%t: public_write %q", c.client, c.write, p.PublicWrite)
		}
		if c.needed {
			e.nfsRefused("/create", body, CodePublicWrite)
		} else {
			e.nfsOK("/create", body)
			e.nfsOK("/delete", `{"confirm":true,"dataset":"tank/media","confirm_name":"tank/media"}`)
		}
		e.nfsOK("/create", confirmed)
		e.nfsOK("/delete", `{"confirm":true,"dataset":"tank/media","confirm_name":"tank/media"}`)
	}
	if !strings.Contains(e.log.String(), "action=share.nfs.create target=tank/media result=refused") || !strings.Contains(e.log.String(), "nfs_public_write_unconfirmed") {
		t.Error(e.log)
	}

	// A change that keeps a public client with write access needs it, too;
	// one that only reads does not.
	e.nfsOK("/create", `{"confirm":true,"confirm_public_write":true,"dataset":"tank/media","clients":[{"address":"192.0.2.7","write":true}]}`)
	e.nfsRefused("/update", `{"confirm":true,"dataset":"tank/media","clients":[{"address":"192.0.2.7","write":true},{"address":"10.0.0.0/8"}]}`, CodePublicWrite)
	e.nfsOK("/update", `{"confirm":true,"dataset":"tank/media","clients":[{"address":"192.0.2.7"},{"address":"10.0.0.0/8","write":true}]}`)
	// Taking access away never needs it.
	e.nfsOK("/delete", `{"confirm":true,"dataset":"tank/media","confirm_name":"tank/media"}`)
}

func TestExportRefused(t *testing.T) {
	e := newNFSEnv(t).nfsSetup()
	e.put("exports.d/zfs.exports", "/tank/media 192.168.1.9(rw)\n")
	for body, code := range map[string]string{
		`{"confirm":true,"dataset":"tank/media","clients":[{"address":"192.168.1.0/24"}]}`:                  CodeExportTaken,
		`{"confirm":true,"dataset":"tank/locked","clients":[{"address":"192.168.1.0/24"}]}`:                 CodeNotShareable,
		`{"confirm":true,"dataset":"tank/off","clients":[{"address":"192.168.1.0/24"}]}`:                    CodeNotShareable,
		`{"confirm":true,"dataset":"tank/a b","clients":[{"address":"192.168.1.0/24"}]}`:                    CodeDatasetNotFound,
		`{"confirm":true,"dataset":"rpool/root","clients":[{"address":"192.168.1.0/24"}]}`:                  CodeNotShareable,
		`{"confirm":true,"dataset":"rpool/log","clients":[{"address":"192.168.1.0/24"}]}`:                   CodeNotShareable,
		`{"confirm":true,"dataset":"tank/nope","clients":[{"address":"192.168.1.0/24"}]}`:                   CodeDatasetNotFound,
		`{"confirm":true,"dataset":"-r","clients":[{"address":"192.168.1.0/24"}]}`:                          CodeDatasetNotFound,
		`{"confirm":true,"dataset":"tank","clients":[]}`:                                                    CodeInvalidClient,
		`{"confirm":true,"dataset":"tank","clients":[{"address":"0.0.0.0/0","write":true}]}`:                CodeInvalidClient,
		`{"confirm":true,"dataset":"tank","clients":[{"address":"10.0.0.1(rw,no_root_squash)"}]}`:           CodeInvalidClient,
		`{"confirm":true,"dataset":"tank","clients":[{"address":"10.0.0.1\n/ *(rw,no_root_squash)"}]}`:      CodeInvalidClient,
		`{"confirm":true,"dataset":"tank","clients":[{"address":"*"}]}`:                                     CodeInvalidClient,
		`{"confirm":true,"dataset":"tank","clients":[{"address":"nas.example"}]}`:                           CodeInvalidClient,
		`{"confirm":true,"dataset":"tank","clients":[{"address":"10.0.0.1","options":"no_root_squash"}]}`:   "bad_request",
		`{"confirm":true,"dataset":"tank","path":"/etc","clients":[{"address":"10.0.0.1"}]}`:                "bad_request",
		`{"confirm":true,"dataset":"tank","clients":[{"address":"10.0.0.1"}],"options":["no_root_squash"]}`: "bad_request",
	} {
		e.nfsRefused("/create", body, code)
	}
	got := e.nfsRefused("/create", `{"confirm":true,"dataset":"tank","clients":[{"address":"10.1.2.3/8"}]}`, CodeInvalidClient)
	if got.Reason != ClientNotNetwork || got.Message != "10.0.0.0/8" {
		t.Errorf("%+v", got)
	}
}

func TestExportRollback(t *testing.T) {
	e := newNFSEnv(t).nfsSetup()
	e.nfsOK("/create", `{"confirm":true,"dataset":"tank","clients":[{"address":"192.168.1.0/24"}]}`)
	before := e.get("exports.d/hamstor.exports")

	// An error in a file of the admin makes exportfs fail: ours comes back.
	e.put("exports", "/srv/y 192.168.1.4(rw,bogus)\n")
	e.calls = nil
	rec := e.do("POST", "/nfs/create", `{"confirm":true,"dataset":"tank/media","clients":[{"address":"192.168.1.0/24"}]}`)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), CodeExportFailed) || !strings.Contains(rec.Body.String(), `unknown keyword`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if e.get("exports.d/hamstor.exports") != before || !slices.Equal(e.nfsChanges(), []string{"/usr/sbin/exportfs|-r", "/usr/sbin/exportfs|-r"}) {
		t.Errorf("%s %v", e.get("exports.d/hamstor.exports"), e.calls)
	}
	// The application log does not name the clients.
	if strings.Contains(e.log.String(), "192.168.1.4") || !strings.Contains(e.log.String(), "error=nfs_export_failed") {
		t.Error(e.log)
	}
	e.put("exports", "")

	// exportfs reports success, but the export is not what was asked.
	e.badEtab = true
	rec = e.do("POST", "/nfs/update", `{"confirm":true,"dataset":"tank","clients":[{"address":"192.168.1.0/24","write":true}]}`)
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), CodeExportFailed) || e.get("exports.d/hamstor.exports") != before {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	e.badEtab = false

	// The old file cannot be written back.
	e.fail[nfs.ExportfsPath+" -r"] = &sysexec.CommandError{Stderr: "exportfs: failed", Err: errors.New("exit status 1")}
	if err := os.Chmod(filepath.Dir(e.svc.nfs.exports), 0o555); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		rec = e.do("POST", "/nfs/delete", `{"confirm":true,"dataset":"tank","confirm_name":"tank"}`)
		// atomicfile could not even write the new file: nothing changed.
		if rec.Code != 500 || !strings.Contains(rec.Body.String(), CodeWriteFailed) {
			t.Errorf("%d %s", rec.Code, rec.Body)
		}
	}
	_ = os.Chmod(filepath.Dir(e.svc.nfs.exports), 0o755)
	rec = e.do("POST", "/nfs/delete", `{"confirm":true,"dataset":"tank","confirm_name":"tank"}`)
	// exportfs fails twice: the old file is back, the error is the first one.
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), CodeExportFailed) || e.get("exports.d/hamstor.exports") != before {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestNFSSetupRollback(t *testing.T) {
	e := newNFSEnv(t)
	e.failRestart = 1
	rec := e.do("POST", "/nfs/setup", `{"confirm":true}`)
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), CodeNFSRestart) || !strings.Contains(rec.Body.String(), "Job for nfs-server.service failed") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(e.svc.nfs.conf); err == nil || e.get("proc/versions") != "+3 +4 +4.1 +4.2\n" || !e.running {
		t.Errorf("not rolled back: %v", e.files())
	}
	if _, err := os.Stat(e.svc.nfs.exports); err == nil {
		t.Error("the exports file stayed")
	}
	// Both restarts fail.
	e.failRestart = 2
	rec = e.do("POST", "/nfs/setup", `{"confirm":true}`)
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), CodeNFSRollback) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}

	// An older version of the files is kept as a backup.
	e = newNFSEnv(t)
	old := strings.Replace(string(renderNFSConf()), headerPrefix+"1", headerPrefix+"0", 1)
	e.put("nfs.conf.d/hamstor.conf", strings.Replace(old, headerPrefix+"0", headerPrefix+"7", 1))
	p := e.nfsPreview("/setup", `{}`)
	if !slices.Equal(p.Backups, []string{e.svc.nfs.conf + ".hamstor-20261214-200000"}) {
		t.Errorf("%+v", p)
	}
	e.nfsOK("/setup", `{"confirm":true}`)
	if !strings.Contains(e.get("nfs.conf.d/hamstor.conf.hamstor-20261214-200000"), headerPrefix+"7") {
		t.Error(e.files())
	}
}

func TestNFSHints(t *testing.T) {
	e := newNFSEnv(t).nfsSetup()
	e.ok("/setup", `{"confirm":true}`)
	e.ok("/create", `{"confirm":true,"name":"media","dataset":"tank/media","access":[{"type":"user","name":"alice"}]}`)
	p := e.nfsPreview("/create", `{"dataset":"tank/media","clients":[{"address":"192.168.1.0/24"}]}`)
	if !slices.Contains(p.Warnings, Problem{Code: NoticeAlsoSMB, Detail: "media"}) {
		t.Errorf("%+v", p)
	}
	l := e.list()
	if len(l.IDs) != 4 || l.IDs[0] != (ID{TypeUser, "alice", 10000, true}) || l.IDs[3] != (ID{TypeGroup, "media", 1500, false}) {
		t.Errorf("%+v", l.IDs)
	}

	dir := t.TempDir()
	for mode, want := range map[os.FileMode]string{0o755: HintNoWriter, 0o775: "", 0o700: HintNoReader, 0o777: "", 0o750: HintNoWriter} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		r, err := readNFSRoot(Export{Path: dir, Clients: []Client{{"10.0.0.1", true}}})
		if err != nil {
			t.Fatal(err)
		}
		// Only root makes a directory that root owns.
		if os.Geteuid() == 0 && !slices.Equal(r.Hints, slices.DeleteFunc([]string{want}, func(s string) bool { return s == "" })) {
			t.Errorf("%o: %v", mode, r.Hints)
		}
		if os.Geteuid() != 0 && (len(r.Hints) > 0 && mode&0o500 == 0o500) {
			t.Errorf("%o: owner %d can enter: %v", mode, r.UID, r.Hints)
		}
	}
}

func TestEntries(t *testing.T) {
	list := nfs.ParseEntries("# comment\n/srv/a  192.0.2.1(rw) # note\n\"/srv/b c\" -ro,sec=krb5 \\\n  192.0.2.0/24 host.example(rw,fsid=0)\n/srv/d\\040e *(rw,crossmnt)\n\n")
	if len(list) != 3 || list[0].Path != "/srv/a" || !slices.Equal(list[0].Clients, []string{"192.0.2.1(rw)"}) || list[0].Sec() ||
		list[1].Path != "/srv/b c" || !list[1].Sec() || !list[1].Root() || len(list[1].Clients) != 2 || list[2].Path != "/srv/d e" || !list[2].Crossmnt() {
		t.Errorf("%+v", list)
	}
	if got := overlaps("/tank/media", list); len(got) != 0 {
		t.Error(got)
	}
	if got := overlaps("/srv", list); !slices.Equal(got, []string{"/srv/a", "/srv/b c", "/srv/d e"}) {
		t.Error(got)
	}
}

// The setup masks rpcbind and statd, unless something else on this machine
// may use them.
func TestNFSHelpers(t *testing.T) {
	mask := "/usr/bin/systemctl|mask|--now|rpcbind.socket|rpcbind.service|rpc-statd.service"
	for name, c := range map[string]struct {
		change func(*nfsEnv)
		kept   []Problem // nil: masked
	}{
		"nothing else": {func(*nfsEnv) {}, nil},
		"nfs4 mounts": {func(e *nfsEnv) {
			e.put("mounts", "srv:/a /mnt/a nfs4 rw,vers=4.2 0 0\n")
			e.put("fstab", "srv:/b /mnt/b nfs4 defaults 0 0\nsrv:/c /mnt/c nfs vers=4.1,noauto 0 0\n")
		}, nil},
		"no fstab":           {func(e *nfsEnv) { os.Remove(e.svc.nfs.fstab) }, nil},
		"other unit":         {func(e *nfsEnv) { e.users = []string{"ypbind.service"} }, []Problem{{Code: HelperUnit, Detail: "ypbind.service"}}},
		"odd unit name":      {func(e *nfsEnv) { e.users = []string{"a$b.service"} }, []Problem{{Code: HelperUnit, Detail: "?"}}},
		"nfs3 client mount":  {func(e *nfsEnv) { e.put("mounts", "192.0.2.9:/srv /mnt/old\\040nfs nfs rw,vers=3,proto=tcp 0 0\n") }, []Problem{{Code: HelperMount, Detail: "/mnt/old nfs"}}},
		"nfs in fstab":       {func(e *nfsEnv) { e.put("fstab", "srv:/a /mnt/a nfs defaults,_netdev 0 0\n") }, []Problem{{Code: HelperMount, Detail: "/mnt/a"}}},
		"nfsvers=3 in fstab": {func(e *nfsEnv) { e.put("fstab", "srv:/a /mnt/a nfs nfsvers=3\n") }, []Problem{{Code: HelperMount, Detail: "/mnt/a"}}},
		"mounts unreadable":  {func(e *nfsEnv) { os.Remove(e.svc.nfs.mounts); os.Mkdir(e.svc.nfs.mounts, 0o755) }, []Problem{{Code: HelperUnknown}}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newNFSEnv(t)
			c.change(e)
			p := e.nfsPreview("/setup", `{}`)
			res := e.nfsOK("/setup", `{"confirm":true}`)
			l := e.list()
			calls := strings.Join(e.calls, "\n")
			if c.kept == nil {
				if !slices.Contains(p.Warnings, Problem{Code: NoticeMask}) || len(p.Commands) != 2 || !strings.Contains(calls, mask) ||
					!e.masked || len(l.Helpers) != 0 || len(l.HelpersUsed) != 0 || res["warning"] != nil || !strings.Contains(e.log.String(), "helpers=masked result=success") {
					t.Errorf("%+v\n%+v\n%+v\n%s\n%s", p, res, l, calls, e.log)
				}
				return
			}
			if !slices.Equal(p.Warnings[1:], c.kept) || len(p.Commands) != 1 || strings.Contains(calls, "|mask|") || e.masked ||
				!slices.Equal(l.HelpersUsed, c.kept) || len(l.Helpers) == 0 || res["warning"] != nil || !strings.Contains(e.log.String(), "helpers=kept result=success") {
				t.Errorf("%+v\n%+v\n%+v\n%s\n%s", p, res, l, calls, e.log)
			}
			if strings.Contains(fmt.Sprintf("%+v%+v", p, l), "192.0.2.9") {
				t.Error("the server of a mount is shown")
			}
		})
	}

	// Masked before: nothing to do, and nothing said.
	e := newNFSEnv(t)
	e.masked, e.helpers = true, nil
	if p := e.nfsPreview("/setup", `{}`); len(p.Commands) != 1 || len(p.Warnings) != 1 {
		t.Errorf("%+v", p)
	}

	// Masking fails, or they keep running: the setup stays, with a warning.
	for _, ignored := range []bool{false, true} {
		e := newNFSEnv(t)
		e.maskFails, e.maskIgnored = !ignored, ignored
		res := e.nfsOK("/setup", `{"confirm":true}`)
		if res["warning"] != WarnMaskFailed || e.get("nfs.conf.d/hamstor.conf") != string(renderNFSConf()) || e.list().Setup != SetupOK ||
			!strings.Contains(e.log.String(), `helpers="mask failed" result=success`) || !strings.Contains(e.log.String(), "masking rpcbind and statd failed") {
			t.Errorf("%+v %s", res, e.log)
		}
	}
}
