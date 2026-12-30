// SPDX-License-Identifier: BSD-3-Clause

package repocheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"golang.org/x/net/html"
)

// page is what one file says to a reader of Markdown.
type page struct {
	links   []link
	anchors map[string]bool // nil where a file has no headings, as one of JSON
	prose   []text.Segment  // each line of a paragraph
}

type link struct {
	to   string
	line int
	lost bool // to is no address, but the name of a reference that is not in the file
}

var (
	markdown = goldmark.New(goldmark.WithExtensions(extension.GFM))
	front    = regexp.MustCompile(`(?s)\A---\n.*?\n---\n`)
	// described is a description in a document of JSON, as OpenAPI and JSON Schema have them: Markdown too.
	described = regexp.MustCompile(`"description"\s*:\s*("(?:[^"\\]|\\.)*")`)
)

// Links checks that every link leads to a file or directory of the repository, and to a heading that exists. It looks at the .md
// files, and at the descriptions in the .json files below docs. It does not follow links with a scheme or a host. Headings have
// the names that GitHub gives them: the second heading with the same text ends in -1, the next one in -2. An id or a name in HTML
// counts as a heading.
//
// A link may also be in HTML, as href, src or srcset. The links [text][name] and [name][] need a line that gives the address of
// name. A lone [name] without such a line is not reported, because it is text.
func (r *Repo) Links(t testing.TB) {
	t.Helper()
	all := r.pages(t)
	for _, name := range r.ours() {
		if all[name] == nil {
			continue
		}
		for _, l := range all[name].links {
			target, anchor, err := r.follow(name, l.to)
			if l.lost {
				t.Errorf("%s:%d: the link [%s] has no address", name, l.line, l.to)
			} else if err != nil {
				t.Errorf("%s:%d: %v", name, l.line, err)
			} else if p := all[target]; anchor != "" && p != nil && p.anchors != nil && !p.anchors[anchor] {
				t.Errorf("%s:%d: %s has no heading #%s", name, l.line, target, anchor)
			}
		}
	}
}

// Reached checks that every page below docs can be reached by links from README.md, directly or through other pages.
func (r *Repo) Reached(t testing.TB) {
	t.Helper()
	all := r.pages(t)
	if all["README.md"] == nil {
		t.Fatal("there is no README.md")
	}
	reached, next := map[string]bool{"README.md": true}, []string{"README.md"}
	for len(next) > 0 {
		name := next[0]
		next = next[1:]
		for _, l := range all[name].links {
			if target, _, err := r.follow(name, l.to); err == nil && !l.lost && all[target] != nil && !reached[target] {
				reached[target] = true
				next = append(next, target)
			}
		}
	}
	seen := 0
	for _, name := range r.ours() {
		if all[name] == nil || !under(name, "docs") {
			continue
		}
		if seen++; !reached[name] {
			t.Errorf("%s:1: no page that README.md leads to has a link to this one", name)
		}
	}
	if seen == 0 {
		t.Error("there is no page below docs")
	}
}

// Plain checks that the .md files are plain ASCII.
func (r *Repo) Plain(t testing.TB) {
	t.Helper()
	r.lines(t, nil, func(name string, _ *page, raw []byte) {
		for n, line := range bytes.Split(raw, []byte("\n")) {
			at := bytes.IndexFunc(line, func(c rune) bool { return c > '~' || c < ' ' && c != '\t' })
			if at >= 0 {
				c, _ := utf8.DecodeRune(line[at:])
				t.Errorf("%s:%d: %+q is not plain ASCII", name, n+1, c)
			}
		}
	})
}

// Wrapped checks that no line of prose in the .md files is longer than width columns, so that a diff shows only the lines that
// changed. It skips headings, tables, code, and lines that cannot be broken because their first space comes after width. except
// names files or directories to skip, for pages that a program writes.
func (r *Repo) Wrapped(t testing.TB, width int, except ...string) {
	t.Helper()
	r.unused(t, except, "is not there")
	r.lines(t, except, func(name string, p *page, raw []byte) {
		for _, s := range p.prose {
			begin := bytes.LastIndexByte(raw[:s.Start], '\n') + 1
			line, _, _ := bytes.Cut(raw[begin:], []byte("\n"))
			columns := []rune(string(line))
			if len(columns) <= width {
				continue
			}
			indent := utf8.RuneCount(raw[begin:s.Start])
			if indent <= width && slices.Contains(columns[indent:width+1], ' ') {
				t.Errorf("%s:%d: has %d columns, more than %d", name, lineOf(raw, s.Start), len(columns), width)
			}
		}
	})
}

// lines gives each file .md of ours to check.
func (r *Repo) lines(t testing.TB, except []string, check func(name string, p *page, raw []byte)) {
	t.Helper()
	seen := 0
	for _, name := range r.ours() {
		if path.Ext(name) == ".md" && !within(name, except) {
			seen++
			raw := r.read(t, name)
			check(name, parse(raw), raw)
		}
	}
	if seen == 0 {
		t.Error("there is no page")
	}
}

// pages has those of others too, as a link may lead to one of their headings.
func (r *Repo) pages(t testing.TB) map[string]*page {
	t.Helper()
	all := map[string]*page{}
	for _, name := range r.files {
		switch {
		case path.Ext(name) == ".md":
			all[name] = parse(r.read(t, name))
		case path.Ext(name) == ".json" && under(name, "docs"):
			all[name] = descriptions(r.read(t, name))
		}
	}
	if len(all) == 0 {
		t.Error("there is no page")
	}
	return all
}

// follow is where a link of a page leads, "" for out of the repository. A directory is shown by its README.md.
func (r *Repo) follow(from, to string) (target, anchor string, err error) {
	u, err := url.Parse(to)
	if err != nil {
		return "", "", fmt.Errorf("the link %q cannot be read", to)
	}
	if u.Scheme != "" || u.Host != "" {
		return "", "", nil
	}
	switch {
	case u.Path == "":
		target = from
	case u.Path[0] == '/':
		target = path.Join(".", u.Path)
	default:
		target = path.Join(path.Dir(from), u.Path)
	}
	if !r.there[target] {
		return "", "", fmt.Errorf("%s is not there", target)
	}
	if index := path.Join(target, "README.md"); r.there[index] {
		target = index
	}
	return target, u.Fragment, nil
}

func parse(raw []byte) *page {
	// What stands between two rules at the top is no text. Its lines still count.
	if at := front.FindIndex(raw); at != nil {
		raw = slices.Clone(raw)
		for i := range raw[:at[1]] {
			if raw[i] != '\n' {
				raw[i] = ' '
			}
		}
	}
	p := &page{anchors: map[string]bool{}}
	add := func(to []byte, n ast.Node) {
		p.links = append(p.links, link{to: string(unescaped(to)), line: lineOf(raw, n.Pos())})
	}
	_ = ast.Walk(markdown.Parser().Parse(text.NewReader(raw)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Link:
			add(n.Destination, n)
		case *ast.Image:
			add(n.Destination, n)
		case *ast.Heading:
			p.anchors[unique(p.anchors, anchor(heading(n, raw)))] = true
		case *ast.Paragraph, *ast.TextBlock:
			p.prose = append(p.prose, n.Lines().Sliced(0, n.Lines().Len())...)
		case *ast.RawHTML:
			p.html(n.Segments, raw)
		case *ast.HTMLBlock:
			p.html(n.Lines(), raw)
		}
		return ast.WalkContinue, nil
	})
	p.links = append(p.links, lost(raw)...)
	return p
}

// addresses are the attributes of HTML that hold one.
var addresses = []string{"href", "src"}

// html adds what a piece of HTML links to and what it can be linked by.
func (p *page) html(of *text.Segments, raw []byte) {
	if of.Len() == 0 {
		return
	}
	line, z := lineOf(raw, of.At(0).Start), html.NewTokenizer(bytes.NewReader(of.Value(raw)))
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			return
		}
		here := line
		line += bytes.Count(z.Raw(), []byte("\n"))
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		for _, a := range z.Token().Attr {
			switch {
			case slices.Contains(addresses, a.Key):
				p.links = append(p.links, link{to: a.Val, line: here})
			case a.Key == "srcset": // addresses with a size behind each
				for one := range strings.SplitSeq(a.Val, ",") {
					if words := strings.Fields(one); len(words) > 0 {
						p.links = append(p.links, link{to: words[0], line: here})
					}
				}
			case a.Key == "id" || a.Key == "name":
				p.anchors[a.Val] = true
			}
		}
	}
}

// guessing takes every name of a reference as one that is there.
type guessing struct{ parser.Context }

func (g guessing) Reference(name string) (parser.Reference, bool) {
	if is, known := g.Context.Reference(name); known {
		return is, true
	}
	return parser.NewReference([]byte(name), nil, nil), true
}

// lost returns the links by the name of a reference that is not in the file. For a reader of Markdown these are text, so this
// reads the file a second time, as if all references were there.
func lost(raw []byte) (all []link) {
	is := guessing{parser.NewContext()}
	_ = ast.Walk(markdown.Parser().Parse(text.NewReader(raw), parser.WithContext(is)),
		func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			var by *ast.ReferenceLink
			switch n := n.(type) {
			case *ast.Link:
				by = n.Reference
			case *ast.Image:
				by = n.Reference
			}
			if !entering || by == nil || by.Type == ast.ReferenceLinkShortcut {
				return ast.WalkContinue, nil
			}
			if _, known := is.Context.Reference(util.ToLinkReference(by.Value)); !known {
				all = append(all, link{to: string(by.Value), line: lineOf(raw, n.Pos()), lost: true})
			}
			return ast.WalkContinue, nil
		})
	return all
}

func descriptions(raw []byte) *page {
	p := &page{}
	for _, m := range described.FindAllSubmatchIndex(raw, -1) {
		var said string
		if json.Unmarshal(raw[m[2]:m[3]], &said) != nil {
			continue
		}
		for _, l := range parse([]byte(said)).links {
			l.line = lineOf(raw, m[2])
			p.links = append(p.links, l)
		}
	}
	return p
}

func lineOf(raw []byte, at int) int { return 1 + bytes.Count(raw[:max(at, 0)], []byte("\n")) }

func unescaped(b []byte) []byte {
	return util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(b)))
}

// heading is the text that a reader sees of one.
func heading(n ast.Node, raw []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Image:
			return ast.WalkSkipChildren, nil
		case *ast.AutoLink:
			b.Write(n.Label(raw))
		case *ast.Text:
			if n.Parent().Kind() == ast.KindCodeSpan {
				b.Write(n.Value(raw))
			} else {
				b.Write(unescaped(n.Value(raw)))
			}
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

// anchor is the name that GitHub gives the first heading of a page with this text.
func anchor(heading string) string {
	return strings.Map(func(c rune) rune {
		switch {
		case c == ' ':
			return '-'
		case c == '-', unicode.In(c, unicode.L, unicode.M, unicode.N, unicode.Pc):
			return c
		}
		return -1
	}, strings.ToLower(heading))
}

func unique(taken map[string]bool, name string) string {
	one := name
	for n := 1; taken[one]; n++ {
		one = fmt.Sprintf("%s-%d", name, n)
	}
	return one
}
