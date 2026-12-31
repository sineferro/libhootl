// SPDX-License-Identifier: BSD-3-Clause

package jsondoc_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/encoding/jsondoc"
)

// before is what a document of TestRules has before the value that it is about.
const before = `{"here":1,"in":`

// readers are the functions that read a document, and whether each accepts a name that comes twice and text that is not UTF-8.
var readers = []struct {
	name        string
	twice, text bool
	read        func(doc []byte) error
}{
	{"Decode", false, false, func(doc []byte) error { var v any; return jsondoc.Decode(doc, &v) }},
	{"Get", false, false, func(doc []byte) error { var v any; return jsondoc.Get(doc, "/here", &v) }},
	{"Members", false, false, func(doc []byte) error { _, err := jsondoc.Members(doc); return err }},
	{"Elements", false, false, func(doc []byte) error {
		value := strings.TrimSuffix(strings.TrimPrefix(string(doc), before), "}")
		_, err := jsondoc.Elements([]byte("[1," + value + "]"))
		return err
	}},
	{"Locate", false, false, func(doc []byte) error { _, err := jsondoc.Locate(doc, "/here"); return err }},
	{"LocateAll", false, false, func(doc []byte) error { _, _, err := jsondoc.LocateAll(doc, nil); return err }},
	{"IsObject", false, false, func(doc []byte) error {
		if !jsondoc.IsObject(doc) {
			return jsondoc.ErrShape
		}
		return nil
	}},
	{"VisitScalars", false, false, func(doc []byte) error { return visitAll(jsondoc.VisitScalars, doc) }},
	{"VisitTrusted", true, false, func(doc []byte) error { return visitAll(jsondoc.VisitTrusted, doc) }},
	{"ReadTree", true, false, func(doc []byte) error { _, err := jsondoc.ReadTree(doc, 1<<10, 1<<20); return err }},
	{"Fields", true, true, func(doc []byte) error { _, err := jsondoc.Fields(doc); return err }},
}

func visitAll(v visitor, doc []byte) error {
	return v(doc, 1<<10, func([]byte, byte, jsondoc.Span) error { return nil })
}

// Every function has the same limit for the depth, and accepts the faults that the package comment says.
func TestRules(t *testing.T) {
	in := func(value string) []byte { return []byte(before + value + "}") }
	nested := func(n int) []byte { return in(strings.Repeat("[", n) + strings.Repeat("]", n)) }
	for _, r := range readers {
		for name, c := range map[string]struct {
			doc    []byte
			accept bool
		}{
			"64 levels":         {nested(63), true},
			"65 levels":         {nested(64), false},
			"5000 levels":       {nested(4999), false},
			"brackets in text":  {in(`"\"` + strings.Repeat("[{", 100) + `"`), true},
			"many side by side": {in("[" + strings.Repeat(`{"a":[]},`, 100) + "0]"), true},
			"a name twice":      {in(`{"a":1,"a":2}`), r.twice},
			"text not UTF-8":    {in("\"\xff\""), r.text},
			"half a surrogate":  {in(`"\ud800"`), r.text},
			"no JSON":           {in(`x`), false},
		} {
			if err := r.read(c.doc); (err == nil) != c.accept {
				t.Errorf("%s of %s: %v, want accepted: %v", r.name, name, err, c.accept)
			}
		}
	}
}

func TestGet(t *testing.T) {
	const doc = `{"A":{"B":"text","N":7,"L":[1,2]}}`
	var s string
	if err := jsondoc.Get([]byte(doc), "/A/B", &s); err != nil || s != "text" {
		t.Errorf("Get = %q, %v", s, err)
	}
	var n int
	if err := jsondoc.Get([]byte(doc), "/A/L/1", &n); err != nil || n != 2 {
		t.Errorf("Get of an element = %d, %v", n, err)
	}
	for _, c := range []struct {
		doc, pointer string
		want         error
	}{
		{doc, "/A/C", jsondoc.ErrAbsent}, {doc, "", jsondoc.ErrAbsent}, {doc, "A", jsondoc.ErrAbsent},
		{doc, "/A/N", jsondoc.ErrDecode}, {`{"A":`, "/A", jsondoc.ErrShape}, {`[]`, "/0", jsondoc.ErrShape},
	} {
		if err := jsondoc.Get([]byte(c.doc), c.pointer, &s); !errors.Is(err, c.want) {
			t.Errorf("Get of %q in %s: %v, want %v", c.pointer, c.doc, err, c.want)
		}
	}
}
