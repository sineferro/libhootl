// SPDX-License-Identifier: BSD-3-Clause

package textset_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/redact/textset"
)

var sets = [][]string{
	{"a", "aa", "aaa", "a a", "a a a"},
	{"ab", "b", "bab", "a.b", "ba.b"},
	{"1.2", "1.2.3", "2.3"},
	{"a:b", "b:a", "a"},
	{"Ab", "aB", "\u00e9", "a\u00e9"},
	{"-a", "a-", "-"},
	{"", "a", "A", ""},
	{"\u00ff", "a\u00ff"},
}

// alphabet has what makes a difference: letters, a separator, a blank, letters beyond ASCII and digits.
var alphabet = []string{"a", "b", ".", " ", "\u00e9", "\u00ff", "1", "2", ":", "-"}

// every calls f with each string of up to n symbols of alphabet.
func every(n int, f func(string)) {
	var walk func(prefix string, left int)
	walk = func(prefix string, left int) {
		f(prefix)
		if left == 0 {
			return
		}
		for _, a := range alphabet {
			walk(prefix+a, left-1)
		}
	}
	walk("", n)
}

type found struct{ at, size, text int }

// plainly is what Each is to find, by a comparison of each text at each offset.
func plainly(texts []string, t string, whole bool) []found {
	var out []found
	for i := len(t) - 1; i >= 0; i-- {
		var here []found
		for k, x := range texts {
			end := i + len(x)
			if x == "" || end > len(t) || !sameASCII(t[i:end], x) ||
				whole && (!textset.StartsWord(t, i) || !textset.EndsWord(t, end)) ||
				slices.ContainsFunc(here, func(f found) bool { return f.size == len(x) }) {
				continue
			}
			here = append(here, found{i, len(x), k})
		}
		slices.SortFunc(here, func(a, b found) int { return b.size - a.size })
		out = append(out, here...)
	}
	return out
}

func sameASCII(a, b string) bool {
	low := func(s string) string {
		b := []byte(s)
		for i, c := range b {
			if c >= 'A' && c <= 'Z' {
				b[i] = c + 'a' - 'A'
			}
		}
		return string(b)
	}
	return low(a) == low(b)
}

func all(s *textset.Set, t string, whole bool) []found {
	var out []found
	s.Each(t, whole, func(at, n, text int) bool {
		out = append(out, found{at, n, text})
		return true
	})
	return out
}

func check(t *testing.T, texts []string, text string) {
	t.Helper()
	words, any := textset.New(texts, true), textset.New(texts, false)
	for name, c := range map[string]struct {
		got  []found
		want []found
	}{
		"whole words":                   {all(words, text, true), plainly(texts, text, true)},
		"all, of a set for whole words": {all(words, text, false), plainly(texts, text, false)},
		"all":                           {all(any, text, false), plainly(texts, text, false)},
		"whole words, of a set for all": {all(any, text, true), plainly(texts, text, false)},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Fatalf("%s, %q in %q: %v, want %v", name, texts, text, c.got, c.want)
		}
	}
}

func TestEach(t *testing.T) {
	for _, texts := range sets {
		t.Run(fmt.Sprintf("%q", texts), func(t *testing.T) {
			t.Parallel()
			every(4, func(text string) { check(t, texts, text) })
		})
	}
}

func TestEachStops(t *testing.T) {
	var got []found
	textset.New([]string{"a", "ab", "abc", "b"}, false).Each("abc", false, func(at, n, text int) bool {
		got = append(got, found{at, n, text})
		return n > 2
	})
	if want := []found{{1, 1, 3}, {0, 3, 2}, {0, 2, 1}}; !slices.Equal(got, want) {
		t.Errorf("%v, want %v: no shorter text at an offset once told to stop there", got, want)
	}
}

func FuzzEach(f *testing.F) {
	for _, texts := range sets {
		f.Add(strings.Join(texts, "\n"), "a a.b ab \u00e9 a\u00e9 1.2.3 a:b:a -a- \u00ffa")
	}
	f.Add("S-PLANTED-0001\nPLANTED", "xS-PLANTED-0001 PLANTED S-PLANTED-0001")
	f.Fuzz(func(t *testing.T, texts, text string) {
		if len(texts) > 512 || len(text) > 512 {
			return
		}
		check(t, strings.Split(texts, "\n"), text)
	})
}
