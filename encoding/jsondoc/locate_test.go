// SPDX-License-Identifier: BSD-3-Clause

package jsondoc_test

import (
	"encoding/json/jsontext"
	"errors"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/encoding/jsondoc"
)

// pointed is a body whose names need every escape a pointer has, with an array of an object, kept as written.
const pointed = `{"A" : {"b/c":1, "d~e": [10 , {"F":"x"}]}, "G":"y", "":3, "H":{"":{"i":null}}, "t~":4, "u~2":5}`

// locatedAt are pointers into pointed and the bytes each names, exactly as written.
var locatedAt = []struct{ pointer, want string }{
	{"/A/b~1c", "1"},
	{"/A/d~0e/0", "10"},
	{"/A/d~0e/1/F", `"x"`},
	{"/A/d~0e", `[10 , {"F":"x"}]`},
	{"/A", `{"b/c":1, "d~e": [10 , {"F":"x"}]}`},
	{"/G", `"y"`},
	{"/", "3"},
	{"/H//i", "null"},
}

// unlocated are pointers that name nothing in pointed, or are not pointers, though a name as written matches.
var unlocated = []string{
	"", "A", "/t~", "/u~2", "/Z", "/a", "/A/b~2c", "/A/b~", "/A/b~1c~", "/A/b/c", "/A/d~0e/2", "/A/d~0e/01", "/A/d~0e/-",
	"/A/d~0e/+1", "/A/d~0e/1e0", "/A/d~0e/ 0", "/A/d~0e/99999999999999999999", "/G/0", "/A/b~1c/0", "/A/d~0e/0/x",
	"/" + strings.Repeat("H/", 70),
}

func TestLocate(t *testing.T) {
	t.Run("a pointer names the value it points at, as the body writes it", func(t *testing.T) {
		for _, c := range locatedAt {
			s, err := jsondoc.Locate([]byte(pointed), c.pointer)
			if err != nil || pointed[s.Start:s.End] != c.want {
				t.Errorf("Locate(%q) = %+v %v, want %q", c.pointer, s, err, c.want)
			}
		}
	})
	t.Run("a pointer that names nothing the body holds, or is malformed, is refused", func(t *testing.T) {
		for _, p := range unlocated {
			if s, err := jsondoc.Locate([]byte(pointed), p); !errors.Is(err, jsondoc.ErrAbsent) {
				t.Errorf("Locate(%q) = %+v %v, want an error", p, s, err)
			}
		}
	})
	t.Run("a body that is not one well-formed object is refused", func(t *testing.T) {
		for _, body := range []string{`[{"A":1}]`, `{"A":1,"A":2}`, `{"B":{"A":1,"A":2},"A":1}`, `{"A":`, `{"A":1} x`, `"A"`,
			``} {
			if s, err := jsondoc.Locate([]byte(body), "/A"); err == nil {
				t.Errorf("Locate in %q = %+v, want refused", body, s)
			}
		}
	})
}

// Pointers that lie inside one another are each located, as each is when asked for alone.
func TestLocateAll(t *testing.T) {
	var pointers []string
	for _, c := range locatedAt {
		pointers = append(pointers, c.pointer)
	}
	pointers = append(append(pointers, pointers[0]), unlocated...)
	spans, found, err := jsondoc.LocateAll([]byte(pointed), pointers)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range append(locatedAt[:len(locatedAt):len(locatedAt)], locatedAt[0]) {
		if !found[i] || pointed[spans[i].Start:spans[i].End] != c.want {
			t.Errorf("%q = %+v %v, want %q", c.pointer, spans[i], found[i], c.want)
		}
	}
	for i := len(locatedAt) + 1; i < len(pointers); i++ {
		if found[i] {
			t.Errorf("%q = %+v, want none", pointers[i], spans[i])
		}
	}
}

// FuzzLocate holds that whatever the document and pointer, a located span lies within the document and holds one JSON value.
func FuzzLocate(f *testing.F) {
	for _, c := range locatedAt {
		f.Add([]byte(pointed), c.pointer)
	}
	for _, p := range unlocated {
		f.Add([]byte(pointed), p)
	}
	f.Add([]byte(`{"A":`+strings.Repeat("[", 80)+strings.Repeat("]", 80)+`}`), "/A/0/0/0")
	f.Fuzz(func(t *testing.T, doc []byte, pointer string) {
		s, err := jsondoc.Locate(doc, pointer)
		if err != nil {
			return
		}
		if s.Start < 0 || s.End > len(doc) || s.Start >= s.End {
			t.Fatalf("span %+v outside a document of %d bytes", s, len(doc))
		}
		if !jsontext.Value(doc[s.Start:s.End]).IsValid() {
			t.Fatal("the span holds no one JSON value")
		}
	})
}
