// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"strings"
	"testing"
	"testing/fstest"
)

// run checks the files of a fake repository and returns the findings as
// "file:line: message" lines.
func run(t *testing.T, files map[string]string) []string {
	t.Helper()
	fsys := fstest.MapFS{}
	var tracked []string
	for p, s := range files {
		fsys[p] = &fstest.MapFile{Data: []byte(s)}
		tracked = append(tracked, p)
	}
	var out []string
	for _, f := range Check(fsys, tracked) {
		out = append(out, f.String())
	}
	return out
}

func expectFindings(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d findings, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.Contains(got[i], want[i]) {
			t.Errorf("finding %d = %q, want it to contain %q", i, got[i], want[i])
		}
	}
}

func TestGoodLinks(t *testing.T) {
	got := run(t, map[string]string{
		"README.md": "# hamstor\n\n## Building `make` & tests\n\n" +
			"See [install](docs/INSTALL.md), [its steps](docs/INSTALL.md#first-steps-1),\n" +
			"[building](#building-make--tests), [the code](internal/x.go#L3),\n" +
			"[a folder](internal), [the license](LICENSE \"license\"),\n" +
			"[online](https://github.com/hamstor-nas/hamstor/blob/main/docs/INSTALL.md#über-uns),\n" +
			"[tree](https://github.com/hamstor-nas/hamstor/tree/main/internal),\n" +
			"[elsewhere](https://example.org/missing.md#nowhere), <https://example.org/>,\n" +
			"and [a reference][ref].\n\n[ref]: docs/INSTALL.md#first-steps\n",
		"docs/INSTALL.md": "# Install\n\n## First steps\n\n## First steps\n\n## Über uns\n\n" +
			"<a id=\"custom\"></a>\n\nBack to [the readme](../README.md#hamstor), [here](#custom),\n" +
			"[root-relative](/README.md).\n",
		"internal/x.go": "package x\n",
		"LICENSE":       "license text\n",
	})
	expectFindings(t, got)
}

func TestMissingFile(t *testing.T) {
	got := run(t, map[string]string{
		"README.md": "# A\n\nSee [missing](docs/MISSING.md) and\n" +
			"[online](https://github.com/hamstor-nas/hamstor/blob/main/docs/GONE.md).\n\n" +
			"[up](../outside.md)\n",
	})
	expectFindings(t, got,
		"README.md:3: link \"docs/MISSING.md\": docs/MISSING.md is not a tracked file",
		"README.md:4: link \"https://github.com/hamstor-nas/hamstor/blob/main/docs/GONE.md\": docs/GONE.md is not a tracked file",
		"README.md:6: link \"../outside.md\" points outside the repository",
	)
}

func TestMissingAnchor(t *testing.T) {
	got := run(t, map[string]string{
		"README.md": "# Title\n\n[same file](#nothing-here)\n[other file](docs/A.md#gone)\n" +
			"[online](https://github.com/hamstor-nas/hamstor/blob/main/docs/A.md#also-gone)\n" +
			"[case matters](#Title)\n",
		"docs/A.md": "# A\n",
	})
	expectFindings(t, got,
		"README.md:3: link \"#nothing-here\": no heading with anchor #nothing-here in README.md",
		"README.md:4: link \"docs/A.md#gone\": no heading with anchor #gone in docs/A.md",
		"README.md:5: link \"https://github.com/hamstor-nas/hamstor/blob/main/docs/A.md#also-gone\": no heading with anchor #also-gone in docs/A.md",
		"README.md:6: link \"#Title\": no heading with anchor #Title",
	)
}

func TestRepeatedHeadings(t *testing.T) {
	doc := "# Doc\n\n## Safety rules\n\n## Safety rules\n\n### Safety rules\n\n" +
		"[first](#safety-rules) [second](#safety-rules-1) [third](#safety-rules-2) [fourth](#safety-rules-3)\n"
	got := run(t, map[string]string{"docs/ZFS.md": doc})
	expectFindings(t, got, "docs/ZFS.md:9: link \"#safety-rules-3\": no heading with anchor #safety-rules-3")

	// A heading whose own slug looks like a numbered one takes that
	// number, and the next repeat skips it (as github-slugger does).
	s := newSlugger()
	var slugs []string
	for _, h := range []string{"Foo", "Foo 1", "Foo", "Foo"} {
		slugs = append(slugs, s.slug(h))
	}
	if strings.Join(slugs, " ") != "foo foo-1 foo-2 foo-3" {
		t.Errorf("slugs = %v", slugs)
	}
}

func TestCodeIsIgnored(t *testing.T) {
	got := run(t, map[string]string{
		"README.md": "# Code\n\n```sh\n# Not a heading\n[not a link](missing.md)\n```\n\n" +
			"   ~~~\n   [indented fence](missing.md)\n   ```\n   ~~~\n\n" +
			"Inline `[no link](missing.md)` and ``[nor this](x.md)``.\n\n" +
			"[not a heading](#not-a-heading)\n",
	})
	expectFindings(t, got, "README.md:15: link \"#not-a-heading\": no heading")
}

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{
		"Rules for users and groups":            "rules-for-users-and-groups",
		"What the build does":                   "what-the-build-does",
		"The .buildinfo file":                   "the-buildinfo-file",
		"Verify the download (SHA256SUMS)":      "verify-the-download-sha256sums",
		"snake_case and kebab-case":             "snake_case-and-kebab-case",
		"Größe: 1.0 – 2.0":                      "größe-10--20",
		headingText("`make lint` and **bold**"): "make-lint-and-bold",
		headingText("[Link](x.md) text"):        "link-text",
	} {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
}
