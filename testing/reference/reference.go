// SPDX-License-Identifier: BSD-3-Clause

// Package reference keeps the pages in docs/reference equal to what the code generates. A test generates a page and calls
// Matches, which fails if the file differs. Run the test with -update to write the file instead.
//
// The flag -update comes from package testing/update. A test package that uses this one must not define a flag -update of its
// own, because a flag that is defined twice panics. It calls update.Asked instead.
package reference

import (
	"cmp"
	"encoding"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/testing/update"
)

// header is the first line of each Markdown page.
const header = "<!-- Generated from the code by make reference. Do not edit. -->\n\n"

// Matches fails the test if the file name in docs/reference does not hold text. With -update it writes the file. The directory
// docs is looked for beside the go.mod above the test. The file of a Markdown page, whose name ends with .md, starts with a line
// that says it is generated: Matches adds that line, so text must not have it.
func Matches(t testing.TB, name, text string) {
	t.Helper()
	root := "."
	for {
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			break
		}
		if len(root) > 100 {
			t.Fatal("there is no go.mod above")
		}
		root = filepath.Join(root, "..")
	}
	if filepath.Ext(name) == ".md" {
		text = header + text
	}
	path := filepath.Join(root, "docs", "reference", name)
	if update.Asked() {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil { //nolint:gosec // it is for all to read
			t.Fatal(err)
		}
		return
	}
	has, err := os.ReadFile(path)
	if err != nil || string(has) != text {
		t.Errorf("docs/reference/%s is not what the code makes (%v): run make reference, and look at what it changes", name, err)
	}
}

// Members returns the rows of a Markdown table that describes the struct T, for a file or a message that is read into a T. Call
// it from a test of the package that declares T. Each row has the name of a member, the kind of its value, and its doc comment.
// tag is the key of the struct tag that has the name, "json" or "yaml". A member without a name in that tag gets no row.
//
// The members of a struct within T have rows of their own, such as `door.width` and `rooms[].name`. A struct that contains itself
// is described once. A type that reads its value by its own code, such as UnmarshalYAML, counts as text.
//
// The test fails if a member has no doc comment, or has a type that no value of a file can have, such as a func. It also fails
// for a struct of another package, whose comments are not here to be read.
func Members[T any](t testing.TB, tag string) string {
	t.Helper()
	w := walk{t: t, tag: tag, declared: declared(t)}
	of := reflect.TypeFor[T]()
	if of.Kind() != reflect.Struct || w.kind(of, nil, "") != "" {
		t.Errorf("%s is no struct with members", of)
	}
	return strings.Join(w.rows, "")
}

// declared returns the types that the package in the current directory declares, by their names as package reflect gives them.
func declared(t testing.TB) map[string]ast.Expr {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	types := map[string]ast.Expr{}
	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			if s, is := n.(*ast.TypeSpec); is {
				types[parsed.Name.Name+"."+s.Name.Name] = s.Type
			}
			return true
		})
	}
	return types
}

type walk struct {
	t        testing.TB
	tag      string
	declared map[string]ast.Expr
	within   []reflect.Type // the structs around the present member
	rows     []string
}

// kind returns the words for a type, and adds the rows of its members, whose names begin with at. It returns "" for a struct with
// members, as their own rows describe it. written is the type in the source, for a struct without a name.
func (w *walk) kind(of reflect.Type, written ast.Expr, at string) string {
	switch {
	case of.Kind() == reflect.Pointer:
		return w.kind(of.Elem(), written, at)
	case of.Kind() == reflect.Interface || of == reflect.TypeFor[json.RawMessage]():
		return "any value"
	case of == reflect.TypeFor[time.Time]():
		return "time"
	case of == reflect.TypeFor[time.Duration]() && w.tag == "yaml":
		return "length of time"
	case w.readsItself(of):
		return "text"
	case of == reflect.TypeFor[[]byte]() && w.tag == "json":
		return "text in base64"
	}
	switch kind := of.Kind(); kind {
	case reflect.Bool:
		return "true or false"
	case reflect.String:
		return "text"
	case reflect.Map:
		return "object"
	case reflect.Slice, reflect.Array:
		if each := w.kind(of.Elem(), written, at+"[]"); each != "" {
			return "list of " + each
		}
		return "list"
	case reflect.Struct:
		return w.members(of, written, at)
	default:
		if kind >= reflect.Int && kind <= reflect.Float64 && kind != reflect.Uintptr {
			return "number"
		}
	}
	w.t.Errorf("%s is a %s, which no value of a file can be", at, of)
	return "nothing"
}

func (w *walk) readsItself(of reflect.Type) bool {
	pointer := reflect.PointerTo(of)
	_, is := pointer.MethodByName("Unmarshal" + strings.ToUpper(w.tag))
	return is || pointer.Implements(reflect.TypeFor[encoding.TextUnmarshaler]())
}

func (w *walk) members(of reflect.Type, written ast.Expr, at string) string {
	if slices.Contains(w.within, of) {
		return "object"
	}
	w.within = append(w.within, of)
	defer func() { w.within = w.within[:len(w.within)-1] }()
	if of.Name() != "" {
		written = w.declared[of.String()]
	}
	source := fieldsOf(written)
	if at != "" {
		at += "."
	}
	kind := "object"
	for i := range of.NumField() {
		f := of.Field(i)
		as, _, _ := strings.Cut(f.Tag.Get(w.tag), ",")
		if as == "" || as == "-" {
			continue
		}
		if kind = ""; len(source) != of.NumField() {
			w.t.Errorf("%s is a %s, which this package does not declare as a struct", strings.TrimSuffix(at, "."), of)
			return kind
		}
		in, row := source[i], len(w.rows)
		about := Text(in.Doc)
		w.rows = append(w.rows, "")
		is := w.kind(f.Type, in.Type, at+as)
		if about != "" {
			w.rows[row] = fmt.Sprintf("| `%s` | %s | %s |\n", at+as, cmp.Or(is, "object"), about)
		} else if is != "" {
			w.t.Errorf("%s has no comment that says what it is", at+as)
		}
	}
	return kind
}

// fieldsOf returns the fields in the source of a type that is a struct, or a list or a pointer of one, each by its index in the
// struct. It returns nil if there is no struct.
func fieldsOf(written ast.Expr) (all []*ast.Field) {
	for {
		switch is := written.(type) {
		case *ast.StarExpr:
			written = is.X
		case *ast.ArrayType:
			written = is.Elt
		case *ast.StructType:
			for _, f := range is.Fields.List {
				all = append(all, slices.Repeat([]*ast.Field{f}, max(1, len(f.Names)))...) // an embedded one has no name
			}
			return all
		default:
			return nil
		}
	}
}

// Text returns a comment as one line, or "" if there is none.
func Text(c *ast.CommentGroup) string { return strings.Join(strings.Fields(c.Text()), " ") }
