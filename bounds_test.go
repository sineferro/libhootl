// SPDX-License-Identifier: BSD-3-Clause

package libhootl_test

import (
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The page of the limits has the values of the constants that it names. A row has the value in its second column, and the name,
// with that of its package, in the third.
func TestBounds(t *testing.T) {
	page, err := os.ReadFile("docs/bounds.md")
	if err != nil {
		t.Fatal(err)
	}
	values := constants(t)
	rows := regexp.MustCompile("(?m)^\\|[^|]+\\| ([^|]+) \\| `([a-z]+\\.[A-Za-z]+)`").FindAllStringSubmatch(string(page), -1)
	if len(rows) < 40 {
		t.Errorf("only %d rows name a constant", len(rows))
	}
	fset := token.NewFileSet()
	units := strings.NewReplacer(" KiB", "<<10", " MiB", "<<20", " s", "*1000000000", " min", "*60000000000",
		"time.Millisecond", "1000000", "time.Second", "1000000000", "time.Minute", "60000000000")
	for _, row := range rows {
		says, err := types.Eval(fset, nil, token.NoPos, units.Replace(row[1]))
		if err != nil {
			t.Errorf("%s: the page says %q, which is no value", row[2], row[1])
			continue
		}
		is, err := types.Eval(fset, nil, token.NoPos, units.Replace(values[row[2]]))
		if err != nil {
			t.Errorf("%s is %q in the sources, which is no value", row[2], values[row[2]])
			continue
		}
		if !constant.Compare(says.Value, token.EQL, is.Value) {
			t.Errorf("%s is %s, and the page says %s", row[2], values[row[2]], row[1])
		}
	}
}

// constants has the text of each value that a constant or a variable of a package is declared with.
func constants(t *testing.T) map[string]string {
	all := map[string]string{}
	err := filepath.WalkDir(".", func(path string, e fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, d := range file.Decls {
			group, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, s := range group.Specs {
				v, ok := s.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for k, name := range v.Names {
					if k < len(v.Values) {
						all[file.Name.Name+"."+name.Name] = types.ExprString(v.Values[k])
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}
