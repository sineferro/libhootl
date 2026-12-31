// SPDX-License-Identifier: BSD-3-Clause

package jsondoc_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/encoding/jsondoc"
)

func TestUnescape(t *testing.T) {
	for _, c := range []struct{ token, want string }{
		{"", ""},
		{"plain", "plain"},
		{"a~1b", "a/b"},
		{"a~0b", "a~b"},
		{"~01", "~1"},
		{"~10", "/0"},
		{"~0~1", "~/"},
		{"~", "~"},
		{"a~", "a~"},
		{"~2", "~2"},
	} {
		if got := jsondoc.Unescape(c.token); got != c.want {
			t.Errorf("Unescape(%q) = %q, want %q", c.token, got, c.want)
		}
	}
}

func TestEscape(t *testing.T) {
	for _, c := range []struct{ name, want string }{{"", ""}, {"plain", "plain"}, {"a/b~c", "a~1b~0c"}, {"~1", "~01"}} {
		if got := jsondoc.Escape(c.name); got != c.want {
			t.Errorf("Escape(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestTokens(t *testing.T) {
	deepest := strings.Repeat("/a", 64)
	for _, c := range []struct {
		pointer string
		count   int
		ok      bool
	}{
		{"", 0, true}, {"/", 1, true}, {"/a/b", 2, true}, {deepest, 64, true},
		{"a", 0, false}, {"/a~", 0, false}, {"/a~2", 0, false}, {deepest + "/a", 0, false},
	} {
		if got, ok := jsondoc.Tokens(c.pointer); len(got) != c.count || ok != c.ok {
			t.Errorf("Tokens(%.10q) gives %d tokens, %v; want %d, %v", c.pointer, len(got), ok, c.count, c.ok)
		}
	}
}

func TestUnescapeInvertsPointer(t *testing.T) {
	for _, tokens := range [][]string{{"a/b"}, {"~"}, {"~1", "/", "~0~"}, {""}} {
		p := jsondoc.Pointer(tokens...)
		got, ok := jsondoc.Tokens(p)
		if !ok || !slices.Equal(got, tokens) {
			t.Errorf("Tokens(Pointer(%q)) = %q, %v", tokens, got, ok)
		}
	}
}
