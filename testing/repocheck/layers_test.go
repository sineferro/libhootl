// SPDX-License-Identifier: BSD-3-Clause

package repocheck_test

import (
	"testing"

	"github.com/sineferro/libhootl/testing/repocheck"
)

func TestLayers(t *testing.T) {
	const head = "// A file.\npackage p\n\n"
	root := tree(t, map[string]string{
		"go.mod": "// Of a test.\nmodule example.org/m // the module\n\ngo 1.27\n\n" +
			"require (\n\texample.org/other v1.0.0\n\texample.org/mor/v2 v2.0.0 // not example.org/more\n)\n",
		"main.go":           head + `import _ "example.org/m/a"`,
		"a/a.go":            head + "import (\n\t\"fmt\"\n\t_ \"example.org/m/b/c\"\n\t_ \"net/http/httptest\"\n)\n",
		"a/a_test.go":       head + `import _ "example.org/m/fake"`,
		"b/c/c.go":          head,
		"b/c/more.go":       head + `import _ "example.org/more"`,
		"fake/fake.go":      head + "import _ \"example.org/other/x\"\nimport _ \"example.org/m/fake/deep\"\n",
		"fake/deep/deep.go": head,
		"testdata/x.go":     "no Go",
		".tools/x.go":       "no Go",
		"_old/x.go":         "no Go",
		"theirs/x.go":       "no Go",
	})
	right := func() repocheck.Layers {
		return repocheck.Layers{
			May: map[string][]string{".": {"a"}, "a": {"b/c", "net/http/..."}, "b/c": {},
				"fake": {"example.org/other/x", "fake/deep"}, "fake/deep": {}},
			Guarded:  []string{"net/http", "example.org/other"},
			ForTests: []string{"fake/...", "example.org/other/xtest"},
		}
	}
	for name, c := range map[string]struct {
		change func(*repocheck.Layers)
		want   []string
	}{
		"as it is": {func(*repocheck.Layers) {}, nil},
		"an import within the module": {func(l *repocheck.Layers) { l.May["a"] = []string{"net/http/..."} },
			[]string{"a/a.go:6:2: a may not import b/c"}},
		"an import from outside, below what is guarded": {func(l *repocheck.Layers) { l.May["a"] = []string{"b/c"} },
			[]string{"a/a.go:7:2: a may not import net/http/httptest"}},
		"leave for one is none for those below": {func(l *repocheck.Layers) { l.May["a"] = []string{"b/c", "net/http"} },
			[]string{"a may import net/http, and does not", "a/a.go:7:2: a may not import net/http/httptest"}},
		"what is not guarded":       {func(l *repocheck.Layers) { l.Guarded, l.May["a"] = l.Guarded[1:], []string{"b/c"} }, nil},
		"a guard is of whole names": {func(l *repocheck.Layers) { l.Guarded = append(l.Guarded, "example.org/mor") }, nil},
		"a guard of nothing": {func(l *repocheck.Layers) {
			l.Guarded = append(l.Guarded, "example.org/more", "net/htp", "exampl.org")
		}, []string{"b/c/more.go:4:8: b/c may not import example.org/more",
			"exampl.org is guarded, and is in no module of go.mod and not in the standard library",
			"example.org/more is guarded, and is in no module of go.mod and not in the standard library",
			"net/htp is guarded, and is in no module of go.mod and not in the standard library"}},
		"a guard of every project beside this one": {func(l *repocheck.Layers) { l.Guarded = append(l.Guarded, "example.org") },
			[]string{"b/c/more.go:4:8: b/c may not import example.org/more"}},
		"a guard of a package in a module": {func(l *repocheck.Layers) {
			l.Guarded = append(l.Guarded, "example.org/other/y")
		}, nil},
		"a package in no layer": {func(l *repocheck.Layers) { delete(l.May, "b/c") },
			[]string{"b/c/c.go:2:1: b/c is in no layer"}},
		"one that imports others": {func(l *repocheck.Layers) { delete(l.May, "a") }, []string{"a/a.go:2:1: a is in no layer"}},
		"the layer of no package": {func(l *repocheck.Layers) { l.May["new"] = nil }, []string{"new has a layer and no code"}},
		"leave that nobody uses": {func(l *repocheck.Layers) { l.May["b/c"] = []string{"a"} },
			[]string{"b/c may import a, and does not"}},
		"a package for tests in one that is not": {func(l *repocheck.Layers) { l.ForTests = append(l.ForTests, "b/...") },
			[]string{"a/a.go:6:2: a may not import b/c, which is for tests"}},
		"one from outside, guarded or not": {func(l *repocheck.Layers) { l.ForTests = append(l.ForTests, "example.org/more") },
			[]string{"b/c/more.go:4:8: b/c may not import example.org/more, which is for tests"}},
		"a directory for tests with the name of a package elsewhere": {func(l *repocheck.Layers) {
			l.ForTests = append(l.ForTests, "fmt/...")
		}, []string{"fmt/... is for tests, and is not there"}},
		"a guarded package with the name of a directory for tests": {func(l *repocheck.Layers) {
			l.Guarded, l.May["a"] = append(l.Guarded, "fmt"), append(l.May["a"], "fmt")
			l.May["b/c"], l.ForTests = []string{"fmt"}, append(l.ForTests, "fmt/...")
		}, []string{"b/c may import fmt, and does not", "fmt/... is for tests, and is not there"}},
		"a package for tests that is gone": {func(l *repocheck.Layers) { l.ForTests = append(l.ForTests, "old") },
			[]string{"old is for tests, and is not there"}},
	} {
		t.Run(name, func(t *testing.T) {
			l := right()
			c.change(&l)
			wants(t, wrongs(t, func(t testing.TB) { repocheck.Open(t, root, "theirs").Layers(t, l) }), c.want...)
		})
	}
	for name, c := range map[string]struct{ mod, file, want string }{
		"no module":     {"go 1.27\n", "a.go", "go.mod names no module"},
		"no package":    {"module m\n", "a_test.go", "there is no package"},
		"a broken file": {"module m\n", "a.go", "a.go:1:1: expected 'package', found no"},
	} {
		t.Run(name, func(t *testing.T) {
			r := repocheck.Open(t, tree(t, map[string]string{"go.mod": c.mod, c.file: "no Go"}))
			got := wrongs(t, func(t testing.TB) { r.Layers(t, repocheck.Layers{}) })
			if len(got) == 0 || got[0] != c.want {
				t.Errorf("told %q, want %q", got, c.want)
			}
		})
	}
	t.Run("no go.mod", func(t *testing.T) {
		r := repocheck.Open(t, tree(t, map[string]string{"a.go": head}))
		wants(t, wrongs(t, func(t testing.TB) { r.Layers(t, repocheck.Layers{}) }), "there is no go.mod at the root")
	})
	t.Run("a package may import the one at the root", func(t *testing.T) {
		r := repocheck.Open(t, tree(t, map[string]string{"go.mod": "module m\n", "a.go": head, "b/b.go": head + `import _ "m"`}))
		wants(t, wrongs(t, func(t testing.TB) {
			r.Layers(t, repocheck.Layers{May: map[string][]string{".": nil, "b": {"."}}})
		}))
	})
}
