// SPDX-License-Identifier: AGPL-3.0-only

package samba

import (
	"errors"
	"maps"
	"os"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/sysexec"
)

func TestParseUsers(t *testing.T) {
	out := "---------------\nUnix username:        alice\nNT username:          \nAccount Flags:        [U          ]\nPassword last set:    Mon, 14 Dec 2026 22:51:11 CET\n" +
		"---------------\nUnix username:        bob\nFull Name:            D: [D]\nAccount Flags:        [DU         ]\n"
	got, err := parseUsers(out)
	if err != nil || !maps.Equal(got, map[string]bool{"alice": true, "bob": false}) {
		t.Errorf("%v %v", got, err)
	}
	for _, bad := range []string{"Unix username: alice\n", "Account Flags: [U ]\n", "Unix username: a\nUnix username: b\nAccount Flags: [U ]\n"} {
		if _, err := parseUsers(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if got, err := parseUsers(""); err != nil || len(got) != 0 {
		t.Errorf("%v %v", got, err)
	}
}

func TestParseSessions(t *testing.T) {
	s, err := parseSessions([]byte(`{"sessions":{"1":{"username":"alice","server_id":{"pid":"1422"}},"2":{"username":"alice","server_id":{"pid":"1422"}},"3":{"username":"bob","server_id":{"pid":"99"}}},
		"tcons":{"a":{"service":"media"},"b":{"service":"IPC$"},"c":{"service":"media"}}}`))
	if err != nil || len(s.PIDs["alice"]) != 1 || s.PIDs["alice"][0] != "1422" || s.Shares["media"] != 2 {
		t.Errorf("%+v %v", s, err)
	}
	// A process number ends up in a command that ends the process.
	for _, pid := range []string{"1", "0", "-5", "smbd", ""} {
		if _, err := parseSessions([]byte(`{"sessions":{"1":{"username":"a","server_id":{"pid":"` + pid + `"}}}}`)); err == nil {
			t.Errorf("%q accepted", pid)
		}
	}
}

func TestParseConf(t *testing.T) {
	data, err := os.ReadFile("testdata/testparm-v.txt")
	if err != nil {
		t.Fatal(err)
	}
	c, err := parseConf(string(data))
	if err != nil || len(c.Shares) != 3 || c.Global.Values["server min protocol"] != "SMB3_00" {
		t.Fatalf("%+v %v", c, err)
	}
	m := c.Share("MEDIA")
	if m == nil || c.Value(m, "valid users") != "+family alice" || True(c.Value(m, "guest ok")) || !True(c.Value(c.Share("old"), "guest ok")) || True(c.Value(c.Share("homes"), "available")) {
		t.Errorf("%+v", c.Shares)
	}
	if _, err := parseConf("Loaded services file OK.\n"); err == nil {
		t.Error("accepted")
	}
}

func TestMessage(t *testing.T) {
	err := &sysexec.CommandError{Err: errors.New("x"), Stderr: "Load smb config files from /x\nWARNING: y\nUnknown parameter encountered: \"a\"\nError loading services.\ntalloc: access after free\nINTERNAL ERROR"}
	if got := Message(err); got != `Unknown parameter encountered: "a" Error loading services.` {
		t.Errorf("%q", got)
	}
}
