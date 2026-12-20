// SPDX-License-Identifier: AGPL-3.0-only

package shares

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"slices"
	"strings"
	"unicode"
)

// NFS exports (docs/NFS.md). hamstor writes two files of its own and nothing
// else: the exports, and the settings of the server. Like hamstor.conf for
// Samba, the exports file is the only list of exports; each has a comment line
// with the export as JSON, and the rest follows from these lines.
const (
	ExportsPath = "/etc/exports.d/hamstor.exports"
	NFSConfPath = "/etc/nfs.conf.d/hamstor.conf"
	// The files of the admin, only read.
	MainExportsPath = "/etc/exports"
	NFSMainConfPath = "/etc/nfs.conf"
)

// nfsVersion changes with the fixed options and settings below.
const nfsVersion = 1

const exportPrefix = "# hamstor-export: "

// exportOptions are the same for every client, but for rw or ro. The reasons
// are in docs/NFS.md.
var exportOptions = []string{"sync", "secure", "root_squash", "no_all_squash", "no_subtree_check", "sec=sys", "crossmnt"}

// nfsdSettings make the server NFSv4 only, over TCP: no rpcbind, mountd or
// statd is needed by clients, and only port 2049 is used. Not "rdma": its
// value is a port, off by default; rpc.nfsd reads "rdma=n" as a port name
// (checked in nfsProblems instead).
var nfsdSettings = []struct{ key, value string }{
	{"vers2", "n"},
	{"vers3", "n"},
	{"vers4", "y"},
	{"vers4.0", "y"},
	{"vers4.1", "y"},
	{"vers4.2", "y"},
	{"udp", "n"},
	{"tcp", "y"},
	{"port", "2049"},
}

// Export is one NFS export of a ZFS file system.
type Export struct {
	// Dataset is the file system, Path where it was mounted when the export
	// was created.
	Dataset string   `json:"dataset"`
	Path    string   `json:"path"`
	Clients []Client `json:"clients"`
}

// Client is a machine or network with access. Without Write it can only read.
type Client struct {
	// Address is an IPv4 or IPv6 address, or a network in CIDR notation,
	// always in the form of ParseClient.
	Address string `json:"address"`
	Write   bool   `json:"write"`
}

// Why a client is refused.
const (
	ClientInvalid    = "nfs_client_invalid"
	ClientEverybody  = "nfs_client_everybody"
	ClientNotNetwork = "nfs_client_not_network"
	ClientMapped     = "nfs_client_mapped"
	ClientOverlap    = "nfs_client_overlap"
	ClientNone       = "nfs_client_none"
	ClientTooMany    = "nfs_client_too_many"
)

const maxClients = 64

// ParseClient reads an address or network. Host names, wildcards, netgroups and
// options are refused: only hex digits, ".", ":" and "/" can pass. The result
// is the canonical form; a single address has no prefix length. On error, the
// string is the reason (Client*) and the prefix may be a suggestion.
func ParseClient(s string) (string, netip.Prefix, string) {
	if s == "" || len(s) > 64 || strings.ContainsFunc(s, func(r rune) bool { return !strings.ContainsRune("0123456789abcdefABCDEF.:/", r) }) {
		return "", netip.Prefix{}, ClientInvalid
	}
	var p netip.Prefix
	if strings.Contains(s, "/") {
		var err error
		if p, err = netip.ParsePrefix(s); err != nil {
			return "", netip.Prefix{}, ClientInvalid
		}
	} else {
		a, err := netip.ParseAddr(s)
		if err != nil {
			return "", netip.Prefix{}, ClientInvalid
		}
		p = netip.PrefixFrom(a, a.BitLen())
	}
	a := p.Addr()
	switch {
	case a.Is4In6():
		return "", netip.Prefix{}, ClientMapped
	case p.Bits() == 0:
		return "", netip.Prefix{}, ClientEverybody
	case a.IsMulticast() || a.IsUnspecified() && p.IsSingleIP() || a == netip.AddrFrom4([4]byte{255, 255, 255, 255}):
		return "", netip.Prefix{}, ClientInvalid
	case p.Masked() != p:
		return "", p.Masked(), ClientNotNetwork
	}
	if p.IsSingleIP() {
		return a.String(), p, ""
	}
	return p.String(), p, ""
}

// localNets are networks that do not reach the internet.
var localNets = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("::1/128"),
}

// Public reports whether a client is not completely in a private, local or
// loopback network.
func Public(p netip.Prefix) bool {
	return !slices.ContainsFunc(localNets, func(n netip.Prefix) bool { return n.Bits() <= p.Bits() && n.Contains(p.Addr()) })
}

// checkClients checks a list from a request and returns it in canonical form,
// or the reason and the address it is about.
func checkClients(list []Client) ([]Client, string, string) {
	switch {
	case len(list) == 0:
		// A line without a client is an export to everybody.
		return nil, ClientNone, ""
	case len(list) > maxClients:
		return nil, ClientTooMany, ""
	}
	out := make([]Client, 0, len(list))
	var nets []netip.Prefix
	for _, c := range list {
		addr, p, reason := ParseClient(c.Address)
		if reason != "" {
			if reason == ClientNotNetwork {
				return nil, reason, p.String()
			}
			return nil, reason, ""
		}
		for i, q := range nets {
			if p.Overlaps(q) {
				return nil, ClientOverlap, out[i].Address + ", " + addr
			}
		}
		nets = append(nets, p)
		out = append(out, Client{Address: addr, Write: c.Write})
	}
	return sortedClients(out), "", ""
}

func sortedClients(list []Client) []Client {
	out := slices.Clone(list)
	slices.SortFunc(out, func(a, b Client) int {
		pa, pb := netip.MustParsePrefix(prefixOf(a.Address)), netip.MustParsePrefix(prefixOf(b.Address))
		return cmp.Or(pa.Addr().Compare(pb.Addr()), cmp.Compare(pa.Bits(), pb.Bits()))
	})
	return out
}

// prefixOf adds the length to a single address.
func prefixOf(addr string) string {
	if strings.Contains(addr, "/") {
		return addr
	}
	if strings.Contains(addr, ":") {
		return addr + "/128"
	}
	return addr + "/32"
}

// valid checks an export of the file.
func (e Export) valid() bool {
	if !validPath(e.Path) || systemPath(e.Path) || e.Dataset == "" || len(e.Dataset) > 255 || strings.ContainsFunc(e.Dataset, unicode.IsControl) {
		return false
	}
	clean, reason, _ := checkClients(e.Clients)
	return reason == "" && slices.Equal(clean, e.Clients)
}

// line is the line of the exports file. Paths and addresses have no characters
// with a meaning there (validPath, ParseClient).
func (e Export) line() string {
	var b strings.Builder
	b.WriteString(e.Path)
	for _, c := range e.Clients {
		right := "ro"
		if c.Write {
			right = "rw"
		}
		b.WriteString(" " + c.Address + "(" + right + "," + strings.Join(exportOptions, ",") + ")")
	}
	return b.String()
}

// entry is the part of the file for one export.
func (e Export) entry() string {
	var line bytes.Buffer
	enc := json.NewEncoder(&line)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(e) // strings and bools; ends with a line break
	return exportPrefix + line.String() + e.line() + "\n"
}

func sortedExports(list []Export) []Export {
	out := slices.Clone(list)
	slices.SortFunc(out, func(a, b Export) int { return cmp.Compare(a.Dataset, b.Dataset) })
	return out
}

// renderExports returns the exports file.
func renderExports(list []Export) []byte {
	var b strings.Builder
	b.WriteString("# NFS exports of hamstor. Do not edit: use the page \"Shares\".\n")
	fmt.Fprintf(&b, "%s%d\n", headerPrefix, nfsVersion)
	for _, e := range sortedExports(list) {
		b.WriteString("\n" + e.entry())
	}
	return []byte(b.String())
}

// renderNFSConf returns the settings of the server.
func renderNFSConf() []byte {
	var b strings.Builder
	b.WriteString("# NFS settings of hamstor. Do not edit: use the page \"Shares\".\n")
	b.WriteString("# NFSv4 over TCP only: clients need port 2049 and nothing else.\n")
	fmt.Fprintf(&b, "%s%d\n", headerPrefix, nfsVersion)
	b.WriteString("\n[nfsd]\n")
	for _, s := range nfsdSettings {
		b.WriteString(s.key + "=" + s.value + "\n")
	}
	return []byte(b.String())
}

// readExports reads the exports of the file.
func readExports(path string) ([]Export, fileState, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fileMissing, nil
	}
	if err != nil {
		return nil, fileModified, err
	}
	list, version, err := parseExports(data)
	if err != nil {
		return nil, fileModified, err
	}
	switch {
	case bytes.Equal(renderExports(list), data):
		return list, fileOK, nil
	case version != nfsVersion:
		return list, fileOutdated, nil
	}
	return list, fileModified, nil
}

var errExports = errors.New("not a list of exports of hamstor")

func parseExports(data []byte) ([]Export, int, error) {
	version := 0
	list := []Export{}
	for line := range strings.Lines(string(data)) {
		line = strings.TrimRight(line, "\r\n")
		if v, ok := strings.CutPrefix(line, headerPrefix); ok {
			if _, err := fmt.Sscanf(v, "%d", &version); err != nil {
				return nil, 0, errExports
			}
			continue
		}
		v, ok := strings.CutPrefix(line, exportPrefix)
		if !ok {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(v))
		dec.DisallowUnknownFields()
		var e Export
		if err := dec.Decode(&e); err != nil || !e.valid() || findExport(list, e.Dataset) != nil || slices.ContainsFunc(list, func(x Export) bool { return x.Path == e.Path }) {
			return nil, 0, errExports
		}
		list = append(list, e)
	}
	if version < 1 {
		return nil, 0, errExports
	}
	return list, version, nil
}

// readNFSConf says whether the settings file is the one of this version.
func readNFSConf(path string) fileState {
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fileMissing
	case err != nil:
		return fileModified
	case bytes.Equal(data, renderNFSConf()):
		return fileOK
	}
	var version int
	for line := range strings.Lines(string(data)) {
		if v, ok := strings.CutPrefix(strings.TrimRight(line, "\n"), headerPrefix); ok {
			if _, err := fmt.Sscanf(v, "%d", &version); err == nil && version != nfsVersion && version > 0 {
				return fileOutdated
			}
		}
	}
	return fileModified
}

func findExport(list []Export, dataset string) *Export {
	for i := range list {
		if list[i].Dataset == dataset {
			return &list[i]
		}
	}
	return nil
}
