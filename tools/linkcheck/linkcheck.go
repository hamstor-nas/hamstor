// SPDX-License-Identifier: AGPL-3.0-only

// Command linkcheck checks the links in the tracked Markdown files of the
// repository, offline: relative links to files and directories, anchors in
// the same or another Markdown file (GitHub's heading slugs, including the
// numbering of repeated headings), and absolute links to this repository
// (https://github.com/hamstor-nas/hamstor/blob|tree/main/<path>#anchor),
// which are mapped to the local file. Other URLs are not checked.
//
// Run from anywhere in the repository: go run ./tools/linkcheck
// (make linkcheck). It is a development tool and not part of the package.
package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// repoURLs are the prefixes of absolute links that point into this
// repository; the rest of such a link is a path relative to the root.
var repoURLs = []string{
	"https://github.com/hamstor-nas/hamstor/blob/main/",
	"https://github.com/hamstor-nas/hamstor/tree/main/",
}

// Finding is one broken link.
type Finding struct {
	File string
	Line int
	Msg  string
}

func (f Finding) String() string { return fmt.Sprintf("%s:%d: %s", f.File, f.Line, f.Msg) }

var (
	fenceRe    = regexp.MustCompile("^ *(```+|~~~+)")
	atxRe      = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$`)
	setextRe   = regexp.MustCompile(`^ {0,3}(=+|-+)[ \t]*$`)
	inlineRe   = regexp.MustCompile(`!?\[((?:[^\[\]]|\[[^\[\]]*\])*)\]\(\s*(<[^>\n]*>|[^\s()]*(?:\([^\s()]*\)[^\s()]*)*)(?:\s+(?:"[^"]*"|'[^']*'))?\s*\)`)
	refDefRe   = regexp.MustCompile(`(?m)^ {0,3}\[[^\]\n]+\]:[ \t]*(<[^>\n]*>|\S+)`)
	autoRe     = regexp.MustCompile(`<(https?://[^>\s]+)>`)
	htmlIDRe   = regexp.MustCompile(`<a\s[^>]*?\b(?:id|name)\s*=\s*"([^"]+)"`)
	tagRe      = regexp.MustCompile(`<[^>]+>`)
	mdLinkRe   = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	schemeRe   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
	entityRe   = regexp.MustCompile(`&[A-Za-z0-9#]+;`)
	backslashE = regexp.MustCompile(`\\([!-/:-@\[-` + "`" + `{-~])`)
)

// doc is one parsed Markdown file.
type doc struct {
	masked  string          // the text with code blocks and code spans blanked out
	anchors map[string]bool // heading slugs and explicit HTML ids
}

// parse finds the headings of a Markdown file and blanks out its code, so
// that neither headings nor links are taken from code.
func parse(src string) doc {
	lines := strings.Split(src, "\n")
	anchors := map[string]bool{}
	slugs := newSlugger()
	var fence string
	prevText := false
	for i, l := range lines {
		if m := fenceRe.FindStringSubmatch(l); m != nil {
			switch {
			case fence == "":
				fence = m[1]
				lines[i] = ""
				prevText = false
				continue
			case isClosingFence(l, fence):
				fence = ""
				lines[i] = ""
				continue
			}
		}
		if fence != "" {
			lines[i] = ""
			continue
		}
		if m := atxRe.FindStringSubmatch(l); m != nil {
			anchors[slugs.slug(headingText(m[2]))] = true
			prevText = false
			continue
		}
		if prevText && setextRe.MatchString(l) {
			anchors[slugs.slug(headingText(lines[i-1]))] = true
			prevText = false
			continue
		}
		prevText = strings.TrimSpace(l) != "" && !strings.HasPrefix(l, "    ")
	}
	masked := maskCodeSpans(strings.Join(lines, "\n"))
	for _, m := range htmlIDRe.FindAllStringSubmatch(masked, -1) {
		anchors[m[1]] = true
	}
	return doc{masked: masked, anchors: anchors}
}

// isClosingFence reports whether line closes a code block opened with
// fence: only fence characters, at least as many as the opening.
func isClosingFence(line, fence string) bool {
	t := strings.TrimSpace(line)
	return len(t) >= len(fence) && strings.Trim(t, fence[:1]) == ""
}

// maskCodeSpans replaces the content of code spans with spaces (newlines
// are kept, so that line numbers stay right). A backtick run without a
// closing run of the same length is literal text.
func maskCodeSpans(s string) string {
	b := []byte(s)
	for i := 0; i < len(b); {
		if b[i] != '`' {
			i++
			continue
		}
		n := 0
		for i+n < len(b) && b[i+n] == '`' {
			n++
		}
		end := -1
		for j := i + n; j < len(b); {
			if b[j] != '`' {
				j++
				continue
			}
			k := 0
			for j+k < len(b) && b[j+k] == '`' {
				k++
			}
			if k == n {
				end = j
				break
			}
			j += k
		}
		if end < 0 {
			i += n
			continue
		}
		for j := i + n; j < end; j++ {
			if b[j] != '\n' {
				b[j] = ' '
			}
		}
		i = end + n
	}
	return string(b)
}

// headingText approximates the text GitHub renders for a heading: inline
// code keeps its content, links and images their text, HTML tags,
// emphasis markers and escapes go away.
func headingText(s string) string {
	s = strings.ReplaceAll(s, "`", "")
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = tagRe.ReplaceAllString(s, "")
	s = entityRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "*", "")
	s = strings.ReplaceAll(s, "~~", "")
	s = backslashE.ReplaceAllString(s, "$1")
	return strings.TrimSpace(s)
}

// slugger gives the anchors GitHub gives headings: lower case, everything
// but letters, digits, marks, "_", "-" and " " removed, spaces turned into
// "-"; a repeated slug gets "-1", "-2" and so on (as github-slugger does).
type slugger struct{ seen map[string]int }

func newSlugger() *slugger { return &slugger{seen: map[string]int{}} }

func slugify(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (s *slugger) slug(text string) string {
	base := slugify(text)
	result := base
	for {
		if _, ok := s.seen[result]; !ok {
			break
		}
		s.seen[base]++
		result = fmt.Sprintf("%s-%d", base, s.seen[base])
	}
	s.seen[result] = 0
	return result
}

// link is one link target found in a file.
type link struct {
	line   int
	target string
}

func links(masked string) []link {
	var out []link
	add := func(at int, target string) {
		target = strings.TrimSuffix(strings.TrimPrefix(target, "<"), ">")
		out = append(out, link{line: 1 + strings.Count(masked[:at], "\n"), target: target})
	}
	for _, m := range inlineRe.FindAllStringSubmatchIndex(masked, -1) {
		add(m[0], masked[m[4]:m[5]])
	}
	for _, m := range refDefRe.FindAllStringSubmatchIndex(masked, -1) {
		add(m[0], masked[m[2]:m[3]])
	}
	for _, m := range autoRe.FindAllStringSubmatchIndex(masked, -1) {
		add(m[0], masked[m[2]:m[3]])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].line < out[j].line })
	return out
}

// Check checks the links of every Markdown file among tracked (paths
// relative to the root of fsys, with "/"). Only tracked files count as
// existing, as on GitHub.
func Check(fsys fs.FS, tracked []string) []Finding {
	files := map[string]bool{}
	dirs := map[string]bool{"": true}
	for _, p := range tracked {
		files[p] = true
		for d := path.Dir(p); d != "." && !dirs[d]; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	docs := map[string]*doc{}
	var findings []Finding
	load := func(p string) (*doc, error) {
		if d, ok := docs[p]; ok {
			return d, nil
		}
		src, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, err
		}
		d := parse(string(src))
		docs[p] = &d
		return &d, nil
	}
	var mds []string
	for _, p := range tracked {
		if isMarkdown(p) {
			mds = append(mds, p)
		}
	}
	sort.Strings(mds)
	for _, p := range mds {
		d, err := load(p)
		if err != nil {
			findings = append(findings, Finding{p, 0, fmt.Sprintf("cannot read: %v", err)})
			continue
		}
		for _, l := range links(d.masked) {
			msg := checkLink(p, l.target, files, dirs, load)
			if msg != "" {
				findings = append(findings, Finding{p, l.line, msg})
			}
		}
	}
	return findings
}

func isMarkdown(p string) bool { return strings.EqualFold(path.Ext(p), ".md") }

// checkLink returns why the link target of a link in file from is broken,
// or "" if it is fine or not checked.
func checkLink(from, target string, files, dirs map[string]bool, load func(string) (*doc, error)) string {
	if target == "" {
		return "empty link"
	}
	rel := ""
	switch {
	case strings.HasPrefix(target, "#"):
		rel = path.Base(from) + target
	case schemeRe.MatchString(target):
		for _, prefix := range repoURLs {
			if strings.HasPrefix(target, prefix) {
				rel = "/" + strings.TrimPrefix(target, prefix)
			}
		}
		if rel == "" {
			return "" // another site: not checked
		}
	default:
		rel = target
	}
	pathPart, fragment, hasFragment := strings.Cut(rel, "#")
	pathPart, _, _ = strings.Cut(pathPart, "?")
	p, err := url.PathUnescape(pathPart)
	if err != nil {
		return fmt.Sprintf("bad link %q: %v", target, err)
	}
	if strings.HasPrefix(p, "/") {
		p = path.Clean(strings.TrimPrefix(p, "/"))
	} else {
		p = path.Join(path.Dir(from), p)
	}
	if p == "." {
		p = ""
	}
	if p == ".." || strings.HasPrefix(p, "../") {
		return fmt.Sprintf("link %q points outside the repository", target)
	}
	if !files[p] && !dirs[p] {
		return fmt.Sprintf("link %q: %s is not a tracked file or directory", target, displayPath(p))
	}
	if !hasFragment || fragment == "" || !files[p] || !isMarkdown(p) {
		return "" // anchors are checked in Markdown files only
	}
	anchor, err := url.PathUnescape(fragment)
	if err != nil {
		return fmt.Sprintf("bad anchor in %q: %v", target, err)
	}
	d, err := load(p)
	if err != nil {
		return fmt.Sprintf("link %q: cannot read %s: %v", target, p, err)
	}
	if !d.anchors[anchor] {
		return fmt.Sprintf("link %q: no heading with anchor #%s in %s", target, anchor, p)
	}
	return ""
}

func displayPath(p string) string {
	if p == "" {
		return "the repository root"
	}
	return p
}

func main() {
	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		fmt.Fprintln(os.Stderr, "linkcheck: not in a git repository:", err)
		os.Exit(2)
	}
	root := strings.TrimSpace(string(top))
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		fmt.Fprintln(os.Stderr, "linkcheck: git ls-files:", err)
		os.Exit(2)
	}
	var tracked []string
	for _, p := range bytes.Split(out, []byte{0}) {
		if len(p) > 0 {
			tracked = append(tracked, string(p))
		}
	}
	findings := Check(os.DirFS(root), tracked)
	for _, f := range findings {
		fmt.Println(f)
	}
	if len(findings) > 0 {
		fmt.Fprintf(os.Stderr, "linkcheck: %d broken link(s)\n", len(findings))
		os.Exit(1)
	}
	fmt.Println("linkcheck: all links in the tracked Markdown files are fine")
}
