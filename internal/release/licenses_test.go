// SPDX-License-Identifier: BSD-3-Clause

package release

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// project makes a module m that uses a, on arm64 also arm, and requires unused.
func project(t *testing.T) string {
	t.Helper()
	for name, value := range map[string]string{"GOFLAGS": "-mod=mod", "GOWORK": "off", "GOOS": "linux", "GOARCH": "amd64"} {
		t.Setenv(name, value)
	}
	root := t.TempDir()
	put(t, root, map[string]string{
		"m/go.mod": "module example.org/m\n\ngo 1.27\n\nrequire (\n\texample.org/a v1.0.0\n\texample.org/arm v1.0.0\n" +
			"\texample.org/unused v1.0.0\n)\n\nreplace (\n\texample.org/a => ../a\n\texample.org/arm => ../arm\n" +
			"\texample.org/unused => ../unused\n)\n",
		"m/LICENSE":           "of m\n\n",
		"m/NOTICE":            "notice of m",
		"m/cmd/p/main.go":     "package main\n\nimport _ \"example.org/a/used\"\n\nfunc main() {}\n",
		"m/cmd/p/on_arm64.go": "package main\n\nimport _ \"example.org/arm\"\n",
		"m/cmd/q/main.go":     "package main\n\nfunc main() {}\n",

		"a/go.mod":                  "module example.org/a\n\ngo 1.27\n",
		"a/PATENTS":                 "patents of a",
		"a/COPYING":                 "copying of a",
		"a/LICENSE.md":              "of a",
		"a/LICENSE.go":              "package a\n",
		"a/LICENSES/more":           "in a directory",
		"a/used/used.go":            "package used\n\nimport _ \"embed\"\n\n//go:embed data/deep/table\nvar table string\n",
		"a/used/data/deep/table":    "1",
		"a/used/data/LICENSE-table": "of the table",
		"a/other/other.go":          "package other\n",
		"a/other/LICENSE":           "of what is not linked",

		"arm/go.mod":  "module example.org/arm\n\ngo 1.27\n",
		"arm/arm.go":  "package arm\n",
		"arm/LICENCE": "of arm",

		"unused/go.mod":  "module example.org/unused\n\ngo 1.27\n",
		"unused/LICENSE": "of unused",
	})
	return root
}

func TestLicenses(t *testing.T) {
	root := project(t)
	const own = "==== example.org/m: LICENSE\n\nof m\n\n==== example.org/m: NOTICE\n\nnotice of m\n\n"
	const ofA = "==== example.org/a v1.0.0: LICENSE.md\n\nof a\n\n==== example.org/a v1.0.0: COPYING\n\ncopying of a\n\n" +
		"==== example.org/a v1.0.0: PATENTS\n\npatents of a\n\n" +
		"==== example.org/a v1.0.0: used/data/LICENSE-table\n\nof the table\n\n"
	const ofArm = "==== example.org/arm v1.0.0: LICENCE\n\nof arm\n\n"
	for name, c := range map[string]struct{ arch, pkg, want string }{
		"a program":                     {"amd64", "./cmd/p", own + ofA},
		"the same for another computer": {"arm64", "./cmd/p", own + ofA + ofArm},
		"one that links no module":      {"amd64", "./cmd/q", own},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GOARCH", c.arch)
			text, err := Licenses(t.Context(), "go", filepath.Join(root, "m"), c.pkg)
			if err != nil {
				t.Fatal(err)
			}
			got, ofGo, _ := strings.Cut(string(text), "==== Go: ")
			if got != c.want {
				t.Errorf("%s\nwant\n%s", got, c.want)
			}
			if !strings.HasPrefix(ofGo, "LICENSE\n\nCopyright") {
				t.Errorf("Go's own begins %.60q", ofGo)
			}
		})
	}
}

func TestLicensesRefuses(t *testing.T) {
	for name, c := range map[string]struct{ script, pkg, want string }{
		"a module without a licence": {"rm a/LICENSE.md a/COPYING a/PATENTS a/used/data/LICENSE-table", "./cmd/p",
			"example.org/a v1.0.0 has no licence"},
		"a project without one":         {"rm m/LICENSE m/NOTICE", "./cmd/p", "example.org/m has no licence"},
		"a package that is not there":   {"true", "./cmd/none", "go list"},
		"a package of Go itself":        {"true", "fmt", "fmt is in no module"},
		"what looks like a flag for go": {"true", "-export", "go list"},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t)
			shell(t, root, c.script)
			text, err := Licenses(t.Context(), "go", filepath.Join(root, "m"), c.pkg)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%q, %v, want an error with %q", text, err, c.want)
			}
		})
	}
}

// Go says of a module that it takes from a vendor directory no directory at all.
func TestLicensesOfAVendorDirectory(t *testing.T) {
	root := project(t)
	t.Setenv("GOFLAGS", "")
	shell(t, root, "cd m && go mod vendor")
	if text, err := Licenses(t.Context(), "go", filepath.Join(root, "m"), "./cmd/p"); err == nil ||
		!strings.Contains(err.Error(), "example.org/a") || !strings.Contains(err.Error(), "GOFLAGS=-mod=readonly") {
		t.Errorf("%q, %v, want an error that names the module and what to do", text, err)
	}
	t.Setenv("GOFLAGS", "-mod=readonly")
	if _, err := Licenses(t.Context(), "go", filepath.Join(root, "m"), "./cmd/p"); err != nil {
		t.Error(err)
	}
}

// The modules come in the order of their paths, whatever the order of the imports.
func TestLicensesOfTheExample(t *testing.T) {
	t.Setenv("GOWORK", "off")
	text, err := Licenses(t.Context(), "go", "../..", "./examples/lamp")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range regexp.MustCompile(`(?m)^==== (\S+) v\S+: `).FindAllStringSubmatch(string(text), -1) {
		got = append(got, m[1])
	}
	if got = slices.Compact(got); !slices.Equal(got, linked) {
		t.Errorf("the licences are of %q, want %q", got, linked)
	}
}
