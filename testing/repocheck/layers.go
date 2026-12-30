// SPDX-License-Identifier: BSD-3-Clause

package repocheck

import (
	"go/build"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Layers says which packages may import which. Name a package of the module by its directory, or "." for the root, and any other
// package by its import path. A name that ends in "/..." means that package and all packages below it, as with the go command.
type Layers struct {
	// May lists every package of the module, each with all the packages of the module, and all the guarded packages, that it
	// imports.
	May map[string][]string
	// Guarded are packages and modules outside of the module that a package may import only if May says so. All packages below
	// them are guarded too, so "github.com/spf13" guards all modules there. Each must be in the standard library, or belong to a
	// module that go.mod names. Another name is a mistake, as nothing could import it.
	Guarded []string
	// ForTests are the packages that only tests, and other packages of this list, may import. This holds even if May allows the
	// import.
	ForTests []string
}

var module = regexp.MustCompile(`(?m)^module\s+"?([^\s"]+)`)

// Layers checks the imports of all packages of the module, but not those of tests. It fails for a package that May does not list.
// It also fails for an entry that nothing uses: a package that no longer exists, an import that is allowed but not made, or a
// guard of a package that go.mod and the standard library do not have.
func (r *Repo) Layers(t testing.TB, l Layers) {
	t.Helper()
	if !slices.Contains(r.files, "go.mod") {
		t.Fatal("there is no go.mod at the root")
	}
	mod := r.read(t, "go.mod")
	named := module.FindSubmatch(mod)
	if named == nil {
		t.Fatal("go.mod names no module")
	}
	used := map[string]map[string]bool{} // by package, those entries of May that it needs
	for _, file := range r.ours() {
		if !compiled(file) {
			continue
		}
		from, set := path.Dir(file), token.NewFileSet()
		parsed, err := parser.ParseFile(set, file, r.read(t, file), parser.ImportsOnly)
		if err != nil {
			t.Error(err)
			continue
		}
		may, placed := l.May[from]
		if used[from] == nil {
			used[from] = map[string]bool{}
			if !placed {
				t.Errorf("%s: %s is in no layer", set.Position(parsed.Package), from)
			}
		}
		for _, i := range parsed.Imports {
			imported, _ := strconv.Unquote(i.Path.Value) // the parser has read it
			name, bound := l.bound(string(named[1]), imported)
			if !bound {
				continue
			}
			allowed := false
			for _, one := range may {
				if matches(one, name) {
					allowed, used[from][one] = true, true
				}
			}
			known := name != imported || elsewhere(name) // and not a package of the standard library, as "testing" is
			switch {
			case known && matchesAny(l.ForTests, name) && !matchesAny(l.ForTests, from):
				t.Errorf("%s: %s may not import %s, which is for tests", set.Position(i.Pos()), from, name)
			case placed && !allowed:
				t.Errorf("%s: %s may not import %s", set.Position(i.Pos()), from, name)
			}
		}
	}
	l.stale(t, used)
	for _, one := range l.Guarded {
		if !exists(one, mod) {
			t.Errorf("%s is guarded, and is in no module of go.mod and not in the standard library", one)
		}
	}
}

// exists reports whether something could import what is guarded: whether it is a package of the standard library, or is of a
// module that go.mod names, the module itself included.
func exists(guard string, mod []byte) bool {
	if !elsewhere(guard) {
		_, err := build.Import(guard, "", build.FindOnly)
		return err == nil
	}
	for line := range strings.Lines(string(mod)) {
		line, _, _ = strings.Cut(line, "//")
		for _, word := range strings.Fields(line) {
			if word = strings.Trim(word, `"`); under(word, guard) || under(guard, word) {
				return true
			}
		}
	}
	return false
}

// stale fails the test for entries of the table that nothing uses.
func (l Layers) stale(t testing.TB, used map[string]map[string]bool) {
	t.Helper()
	if len(used) == 0 {
		t.Error("there is no package")
	}
	for from, may := range l.May {
		if used[from] == nil {
			t.Errorf("%s has a layer and no code", from)
			continue
		}
		for _, one := range may {
			if !used[from][one] {
				t.Errorf("%s may import %s, and does not", from, one)
			}
		}
	}
	for _, one := range l.ForTests {
		if elsewhere(one) {
			continue // whether it is there is not known here
		}
		found := false
		for from := range used {
			found = found || matches(one, from)
		}
		if !found {
			t.Errorf("%s is for tests, and is not there", one)
		}
	}
}

// bound returns the name of an import in the table, and whether the table has to allow it.
func (l Layers) bound(module, imported string) (string, bool) {
	if imported == module {
		return ".", true
	}
	if own, inside := strings.CutPrefix(imported, module+"/"); inside {
		return own, true
	}
	return imported, l.guards(imported) || elsewhere(imported) && matchesAny(l.ForTests, imported)
}

// elsewhere reports whether a name is an import path of another module, whose first part has a dot. A path of the standard
// library has none, and looks like a directory of this module: "testing" is such a directory, not the package.
func elsewhere(name string) bool {
	host, _, _ := strings.Cut(name, "/")
	return name != "." && strings.Contains(host, ".")
}

func (l Layers) guards(name string) bool {
	return slices.ContainsFunc(l.Guarded, func(one string) bool { return under(name, one) })
}

func matches(pattern, name string) bool {
	if all, below := strings.CutSuffix(pattern, "/..."); below {
		return under(name, all)
	}
	return name == pattern
}

func matchesAny(patterns []string, name string) bool {
	return slices.ContainsFunc(patterns, func(one string) bool { return matches(one, name) })
}

// compiled reports whether a file belongs to a package and is not a test. The go command skips the directories named here.
func compiled(file string) bool {
	return strings.HasSuffix(file, ".go") && !strings.HasSuffix(file, "_test.go") &&
		!slices.ContainsFunc(strings.Split(path.Dir(file), "/"), func(dir string) bool {
			return dir == "testdata" || dir != "." && (dir[0] == '.' || dir[0] == '_')
		})
}
