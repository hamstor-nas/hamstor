// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"bufio"
	"bytes"
	"errors"
	"strconv"
	"strings"
)

// Parser for the text output of `zpool import -d <dir>` (listing mode,
// without a pool argument). OpenZFS 2.3 has no JSON output for it. One
// record per pool:
//
//	   pool: tank
//	     id: 1234567890123456789
//	  state: ONLINE
//	 status: The pool was last accessed by another system.
//	 action: The pool can be imported using its name or numeric identifier and
//		the '-f' flag.
//	    see: https://openzfs.github.io/openzfs-docs/msg/ZFS-8000-EY
//	 config:
//
//		tank        ONLINE
//		  mirror-0  ONLINE
//		    /srv/a  ONLINE
//
// The parser is tolerant: unknown keys are ignored, continuation lines
// (starting with a tab) extend the previous value, and records with an
// invalid pool name or id are skipped. Everything is untrusted text.

// ImportDevice is one line of the config tree of an importable pool.
type ImportDevice struct {
	Name string `json:"name"`
	// State is a health value, or "" for group headers (logs, cache,
	// spares).
	State string `json:"state"`
	// Depth is the indentation level; 0 is the pool itself.
	Depth int `json:"depth"`
	// Note is further text on the line, e.g. "cannot open".
	Note string `json:"note,omitempty"`
}

type importRecord struct {
	name, id, state, status, action, comment string
	devices                                  []ImportDevice
}

// maxImportDevices bounds the config tree of one record.
const maxImportDevices = 512

// maxImportRecords bounds the number of pools in one scan.
const maxImportRecords = 256

var importKeys = map[string]bool{
	"pool": true, "id": true, "state": true, "status": true, "action": true,
	"see": true, "config": true, "comment": true,
}

// ValidGUID reports whether s is a pool GUID in canonical form: a non-zero
// unsigned 64-bit decimal number without sign or leading zeros.
func ValidGUID(s string) bool {
	if s == "" || len(s) > 20 || s[0] == '0' {
		return false
	}
	v, err := strconv.ParseUint(s, 10, 64)
	return err == nil && v != 0 && strconv.FormatUint(v, 10) == s
}

// keyValue splits "  state: ONLINE" into ("state", "ONLINE") for known keys.
func keyValue(line string) (string, string, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if strings.HasPrefix(trimmed, "\t") {
		return "", "", false
	}
	k, v, ok := strings.Cut(trimmed, ":")
	if !ok || !importKeys[k] {
		return "", "", false
	}
	return k, strings.TrimSpace(v), true
}

// errImportOutput is returned for output that has text but no record.
var errImportOutput = errors.New("unrecognized zpool import output")

// parseImport parses the listing. skipped counts records dropped for an
// invalid name or id.
func parseImport(data []byte) (recs []importRecord, skipped int, err error) {
	var cur *importRecord
	key := ""         // the key whose value continuation lines extend
	inConfig := false // inside the config tree
	flush := func() {
		if cur == nil {
			return
		}
		if ValidPoolName(cur.name) && ValidGUID(cur.id) && len(recs) < maxImportRecords {
			recs = append(recs, *cur)
		} else {
			skipped++
		}
		cur = nil
	}

	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	text := false
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), " \r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		text = true
		if k, v, ok := keyValue(line); ok {
			if k == "pool" {
				flush()
				cur = &importRecord{name: v}
				key, inConfig = "", false
				continue
			}
			if cur == nil {
				continue
			}
			inConfig = k == "config"
			key = k
			switch k {
			case "id":
				cur.id = v
			case "state":
				cur.state = v
			case "status":
				cur.status = v
			case "action":
				cur.action = v
			case "comment":
				cur.comment = v
			}
			continue
		}
		if cur == nil || !strings.HasPrefix(line, "\t") {
			continue
		}
		if inConfig {
			if len(cur.devices) < maxImportDevices {
				cur.devices = append(cur.devices, parseImportDevice(line))
			}
			continue
		}
		// Continuation of a multi-line value.
		cont := strings.TrimSpace(line)
		switch key {
		case "status":
			cur.status += "\n" + cont
		case "action":
			cur.action += "\n" + cont
		case "comment":
			cur.comment += " " + cont
		}
	}
	flush()
	if err := sc.Err(); err != nil {
		return nil, 0, err
	}
	if text && len(recs) == 0 && skipped == 0 {
		return nil, 0, errImportOutput
	}
	return recs, skipped, nil
}

// parseImportDevice parses "\t    /srv/a  ONLINE  0 0 0  cannot open".
func parseImportDevice(line string) ImportDevice {
	rest := strings.TrimPrefix(line, "\t")
	indent := len(rest) - len(strings.TrimLeft(rest, " "))
	fields := strings.Fields(rest)
	d := ImportDevice{Depth: indent / 2}
	if len(fields) > 0 {
		d.Name = cleanText(fields[0])
	}
	if len(fields) > 1 {
		d.State = cleanHealth(fields[1])
	}
	if len(fields) > 2 {
		d.Note = cleanText(strings.Join(fields[2:], " "))
	}
	return d
}
