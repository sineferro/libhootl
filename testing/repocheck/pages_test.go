// SPDX-License-Identifier: BSD-3-Clause

package repocheck_test

import (
	"strings"
	"testing"

	"github.com/sineferro/libhootl/testing/repocheck"
)

const there = `# The Page

## Say "it", twice
## Say it twice
### A [link](https://example.org/x) and ` + "`code_name`" + `
## _Soft_ & *hard* &amp; 100%
## Say it twice-1
Under a rule
------------
` + "```" + `
# In code
` + "```" + `
`

func TestLinks(t *testing.T) {
	for _, c := range []struct{ name, text, want string }{
		{"to a file, a directory and the root",
			"[a](b.md) [a](../docs) [a](/docs/b.md) [a](..) ![a](a%20b.svg) [a](<a b.svg>)", ""},
		{"to what is not there", "One.\n\nTwo\n[a](b.md) and [b](gone.md)", "docs/a.md:4: docs/gone.md is not there"},
		{"an image that is not there", "![a](gone.svg)", "docs/a.md:1: docs/gone.svg is not there"},
		{"out of the repository", "[a](../../b.md)", "docs/a.md:1: ../b.md is not there"},
		{"to a file that git ignores", "[a](../bin/x)", "docs/a.md:1: bin/x is not there"},
		{"with a scheme or a host",
			"[a](https://example.org/gone.md#x) [b](mailto:a@example.org) <https://example.org> [c](//b/c)", ""},
		{"that no one can read", "[a](%zz)", `docs/a.md:1: the link "%zz" cannot be read`},
		{"with a title", `[a](gone.md "A title")`, "docs/a.md:1: docs/gone.md is not there"},
		{"by a reference", "[a][x]\n\n[x]: gone.md", "docs/a.md:1: docs/gone.md is not there"},
		{"by a reference that is not there", "One.\n\n[a][x]", "docs/a.md:3: the link [x] has no address"},
		{"by one whose text is code", "[`a`][The  x]", "docs/a.md:1: the link [The  x] has no address"},
		{"by one that has the name of its text", "[a b][]", "docs/a.md:1: the link [a b] has no address"},
		{"an image by a reference that is not there", "![a][x]", "docs/a.md:1: the link [x] has no address"},
		{"by references that are there", "[a][X] [a][] [x]\n\n[x]: b.md\n[a]: b.md", ""},
		{"brackets that are no link", "a [x], [ ] and [^1], [[1]](b.md), \\[a][x], `[a][x]`", ""},
		{"behind brackets in brackets", "[[1]](gone.md)", "docs/a.md:1: docs/gone.md is not there"},

		{"of HTML", "One.\n\n<p align=\"center\">\n<img alt=\"x\"\nsrc=\"gone.png\"></p>",
			"docs/a.md:4: docs/gone.png is not there"},
		{"of HTML in a line", "One.\nTwo <a href='gone.md'>a</a>.", "docs/a.md:2: docs/gone.md is not there"},
		{"of HTML with letters of its own", "<A HREF=b.md?a&amp;b>a</A> <img src='a b.svg'/>", ""},
		{"of HTML for a dark page", "<source srcset=\"b.md 1x, gone.svg 2x\">", "docs/a.md:1: docs/gone.svg is not there"},
		{"of HTML out of the repository",
			"<a href=\"https://example.org/gone.md\">a</a> <img src=\"data:image/png;base64,AA==\">", ""},
		{"of HTML in a comment", "<!-- <a href=\"gone.md\"> -->\n\nOne <!-- <a href=\"gone.md\"> -->", ""},
		{"of HTML in code", "`<a href=\"gone.md\">`\n\n```\n<a href=\"gone.md\">\n```", ""},
		{"to a name of HTML", "<a id=\"here\"></a><a name=\"there\"></a>\n[a](#here) [a](#there) [a](#gone)",
			"docs/a.md:2: docs/a.md has no heading #gone"},

		{"in code", "`[a](gone.md)`\n\n```\n[a](gone.md)\n```\n\n- a\n\n  ```\n  [a](gone.md)\n  ```\n", ""},
		{"in a table", "| a | b |\n|---|---|\n| c | [a](gone.md) |", "docs/a.md:3: docs/gone.md is not there"},
		{"in a heading", "# A [b](gone.md)", "docs/a.md:1: docs/gone.md is not there"},
		{"behind the matter in front", "---\ntitle: a\n---\n\n[a](gone.md)", "docs/a.md:5: docs/gone.md is not there"},
		{"in brackets", "[a](x_(y).md)", "docs/a.md:1: docs/x_(y).md is not there"},
		{"with an escape", `[a](b\.md) [a](x\_y&amp;z.md)`, "docs/a.md:1: docs/x_y&z.md is not there"},

		{"to a heading", "[a](b.md#the-page) [a](b.md#say-it-twice)", ""},
		{"to a heading with a link and code", "[a](b.md#a-link-and-code_name)", ""},
		{"to one with marks", "[a](b.md#soft--hard--100)", ""},
		{"to one under a rule", "[a](b.md#under-a-rule)", ""},
		{"to the second of a name", "[a](b.md#say-it-twice-1)", ""},
		{"to one whose name the second has", "[a](b.md#say-it-twice-1-1)", ""},
		{"to a third that is not there", "[a](b.md#say-it-twice-2)", "docs/a.md:1: docs/b.md has no heading #say-it-twice-2"},
		{"to the third of a name", "# A\n# A\n# A\n[a](#a-2) [a](#a-3)", "docs/a.md:4: docs/a.md has no heading #a-3"},
		{"to one with an image", "# ![b](b.md) A\n[a](#-a) [a](#b-a)", "docs/a.md:2: docs/a.md has no heading #b-a"},
		{"to one with an address", "# At <https://b.c/d>\n[a](#at-httpsbcd)", ""},
		{"to what stands in front", "---\ntitle\n---\n[a](#title)", "docs/a.md:4: docs/a.md has no heading #title"},
		{"to a heading in code", "[a](b.md#in-code)", "docs/a.md:1: docs/b.md has no heading #in-code"},
		{"to one in the same page", "# Here\n[a](#here) [a](#there)", "docs/a.md:2: docs/a.md has no heading #there"},
		{"to one of the page of a directory", "[a](..#top) [a](..#gone)", "docs/a.md:1: README.md has no heading #gone"},
		{"to a line of a source", "[a](../a.go#L10)", ""},
		{"to a heading in what others wrote", "[a](../theirs/x.md#x) [a](../theirs/x.md#y)",
			"docs/a.md:1: theirs/x.md has no heading #y"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := tree(t, map[string]string{"docs/a.md": c.text, "docs/b.md": there, "docs/a b.svg": "", "README.md": "# Top",
				"theirs/x.md": "# X\n[a](gone.md)", "a.go": "", "bin/x": "", ".gitignore": "bin/\n"})
			git(t, root, "init", "-q")
			var want []string
			if c.want != "" {
				want = []string{c.want}
			}
			wants(t, wrongs(t, repocheck.Open(t, root, "theirs").Links), want...)
		})
	}
	t.Run("in the descriptions of JSON below docs", func(t *testing.T) {
		const doc = "{\n \"pattern\": \"[a](gone)\",\n \"description\": \"One.\\n\\n[a](b.md) [\\\"b\\\"](gone.md) [c](#c)\"\n}\n"
		r := repocheck.Open(t, tree(t, map[string]string{"docs/api.json": doc, "docs/b.md": "[a](api.json#x)", "x.json": doc}))
		wants(t, wrongs(t, r.Links), "docs/api.json:3: docs/gone.md is not there")
	})
	t.Run("without a page", func(t *testing.T) {
		wants(t, wrongs(t, repocheck.Open(t, tree(t, map[string]string{"a.go": ""})).Links), "there is no page")
	})
}

func TestReached(t *testing.T) {
	files := map[string]string{"README.md": "[a](docs/a.md)", "docs/a.md": "[back](../README.md) [b](guides#x) [g][g.md]",
		"NOTES.md":              "",
		"docs/guides/README.md": "[c](../../theirs/c.md) [d](../api.json)", "theirs/c.md": "[e](../docs/e.md)", "docs/e.md": "",
		"docs/api.json": `{"description": "[f](f.md)"}`, "docs/f.md": "`[g](g.md)`", "docs/theirs/x.md": ""}
	open := func(t *testing.T) *repocheck.Repo { return repocheck.Open(t, tree(t, files), "theirs", "docs/theirs") }
	t.Run("a page that others lead to", func(t *testing.T) { wants(t, wrongs(t, open(t).Reached)) })
	files["docs/g.md"], files["docs/h.json"] = "[self](g.md) [h](h.json)", "{}"
	t.Run("a page that none leads to but itself and others that are lost", func(t *testing.T) {
		wants(t, wrongs(t, open(t).Reached), "docs/g.md:1: no page that README.md leads to has a link to this one",
			"docs/h.json:1: no page that README.md leads to has a link to this one")
	})
	for want, file := range map[string]string{"there is no README.md": "docs/a.md", "there is no page below docs": "README.md"} {
		t.Run(want, func(t *testing.T) {
			wants(t, wrongs(t, repocheck.Open(t, tree(t, map[string]string{file: ""})).Reached), want)
		})
	}
}

func TestPlain(t *testing.T) {
	r := repocheck.Open(t, tree(t, map[string]string{"a.md": "ab ~\n\tc\n",
		"docs/b.md": "a\n`caf\u00e9` \u2013\n\x07", "c.go": "\u00e9",
		"theirs/x.md": "\u00e9"}), "theirs")
	wants(t, wrongs(t, r.Plain), `docs/b.md:2: '\u00e9' is not plain ASCII`, `docs/b.md:3: '\a' is not plain ASCII`)
	r = repocheck.Open(t, tree(t, map[string]string{"a.go": ""}))
	wants(t, wrongs(t, r.Plain), "there is no page")
}

func TestWrapped(t *testing.T) {
	ten, long := strings.Repeat("x", 10), strings.Repeat("x", 30)
	for _, c := range []struct {
		name, text string
		wrong      bool
	}{
		{"as many columns as may be", "xxxx xxxxx " + ten[:9], false},
		{"one more", "xxxx xxxxx " + ten, true},
		{"columns are characters", "xxxx " + strings.Repeat("\u00e9", 15), false},
		{"in a list", "- xxxx " + long, true},
		{"in a list with room between", "- a\n\n  xxxx " + long, true},
		{"in a quotation", "> xxxx " + long, true},
		{"a long link", "[a](" + long + ")", false},
		{"a long link in a list", "- [a](" + long + ")", false},
		{"a long link in a list in a list", "- a\n  - [a](" + long + ")", false},
		{"a break behind the width does not help", "x" + long + " xx", false},
		{"a break at the width does", ten + ten + " x", true},
		{"a table", "| a | b |\n|---|---|\n| xx xx | " + long + " |", false},
		{"code", "```\nxxxx " + long + "\n```\n\n    xxxx " + long + "\n", false},
		{"a heading", "# xxxx " + long, false},
		{"where a reference leads", "[a]\n\n[a]: https://example.org/" + long, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := repocheck.Open(t, tree(t, map[string]string{"docs/a.md": "One.\n\n" + c.text, "ref/b.md": "a " + long}))
			got := wrongs(t, func(t testing.TB) { r.Wrapped(t, 20, "ref/") })
			if wrong := len(got) == 1 && strings.HasPrefix(got[0], "docs/a.md:"); wrong != c.wrong || !wrong && len(got) > 0 {
				t.Errorf("told %q", got)
			}
		})
	}
	r := repocheck.Open(t, tree(t, map[string]string{"a.md": "One.\n\nTwo\nxxxx " + long + "\n"}))
	wants(t, wrongs(t, func(t testing.TB) { r.Wrapped(t, 20) }), "a.md:4: has 35 columns, more than 20")
	wants(t, wrongs(t, func(t testing.TB) { r.Wrapped(t, 20, "a.md", "b.md") }), "b.md is an exception, and is not there",
		"there is no page")
}

// What a page holds is anything at all, and still its lines are those of the file.
func FuzzPages(f *testing.F) {
	for _, s := range []string{there, "---\na\n---\n[a](b)",
		"[a](#a) \xff", "> - # [\u00e9](%zz)\r\n", "| a |\n|---|\n| [a](b) |", "[a]: b\n[a]",
		"***\n![a][b]\n\n[b]: <> 'c'", strings.Repeat("a ", 100)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		r := repocheck.Open(t, tree(t, map[string]string{"README.md": text, "docs/a.md": text,
			"docs/a.json": `{"description":` + text}))
		lines := strings.Count(text, "\n") + 1
		for _, check := range []func(testing.TB){r.Links, r.Reached, r.Plain, func(t testing.TB) { r.Wrapped(t, 20) }} {
			for _, said := range wrongs(t, check) {
				_, rest, _ := strings.Cut(said, ":")
				line := 0
				for _, c := range rest {
					if c < '0' || c > '9' {
						break
					}
					line = line*10 + int(c-'0')
				}
				if line < 1 || line > lines {
					t.Errorf("%q of a text of %d lines", said, lines)
				}
			}
		}
	})
}
