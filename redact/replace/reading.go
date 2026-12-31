// SPDX-License-Identifier: BSD-3-Clause

package replace

import (
	"cmp"
	"html"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// reading is a text as it is, or with one more layer of escapes undone than another reading.
type reading struct {
	text string
	of   *reading // nil for the text as it is
	code Code     // the code of the escapes that were undone
	off  []int32  // for each byte, and one more for the end, where in the text of the other reading it comes from
	// queries are the queries of the URLs in the text of the other reading, in order, if Path was undone.
	queries [][2]int
}

// layers are the escapes that are undone, one after the other: a URL within a URL, and JSON and HTML within each other.
var layers = []Code{Path, Path, JSON, HTML, JSON, HTML}

// readings are the text and what it says with its escapes undone, layer by layer.
func readings(t string) []*reading {
	first := &struct { // in one, as most texts have no other
		reading
		all [1]*reading
	}{reading: reading{text: t}}
	first.all[0] = &first.reading
	out := first.all[:]
	if strings.IndexByte(t, '%') < 0 && strings.IndexByte(t, '\\') < 0 && strings.IndexByte(t, '&') < 0 &&
		strings.IndexByte(t, '+') < 0 {
		return out
	}
	for _, code := range layers {
		last := out[len(out)-1]
		var queries [][2]int
		if code == Path {
			queries = queriesIn(last.text)
		}
		if text, off := undone(last.text, code, queries); off != nil {
			out = append(out, &reading{text: text, of: last, code: code, off: off, queries: queries})
		}
	}
	return out
}

// undo has what reads one escape of a code: what it says, and its length, 0 where there is none.
var undo = map[Code]func(t string, i int) (string, int){Path: percentAt, JSON: backslashAt, HTML: entityAt}

// queriesIn are where t may have the query of a URL: from a ? to the end of the word, the line or the string that it is in.
func queriesIn(t string) [][2]int {
	var out [][2]int
	for at := 0; ; {
		q := strings.IndexByte(t[at:], '?')
		if q < 0 {
			return out
		}
		start := at + q
		at = start + 1
		for at < len(t) && !endsQuery(t, at) {
			at++
		}
		out = append(out, [2]int{start, at})
	}
}

func endsQuery(t string, i int) bool {
	switch t[i] {
	case ' ', '\t', '\n', '\r', '"', '\'', '<', '>':
		return true
	case '\\': // in JSON a \/ or a \u0026 is part of the URL
		return i+1 < len(t) && strings.IndexByte("nrt", t[i+1]) >= 0
	case '&':
		return strings.HasPrefix(t[i:], "&quot;") || strings.HasPrefix(t[i:], "&#34;")
	}
	return false
}

// undone is t with the escapes of a code undone, and for each byte where it comes from; nil where t has none. In queries a + is a
// blank.
func undone(t string, code Code, queries [][2]int) (string, []int32) {
	at := undo[code]
	var b []byte
	var off []int32
	for i := 0; i < len(t); {
		for len(queries) > 0 && queries[0][1] <= i {
			queries = queries[1:]
		}
		as, size := "", 0
		switch c := t[i]; {
		case c == '+' && len(queries) > 0 && i > queries[0][0]:
			as, size = " ", 1
		case c == '%' || c == '\\' || c == '&':
			as, size = at(t, i)
		}
		if size > 0 && off == nil {
			b, off = append(make([]byte, 0, len(t)), t[:i]...), make([]int32, i, len(t)+1)
			for k := range off {
				off[k] = int32(k) //nolint:gosec // no text is longer than maxText
			}
		}
		if size == 0 {
			as, size = t[i:i+1], 1
		}
		if off != nil {
			b = append(b, as...)
			for range len(as) {
				off = append(off, int32(i)) //nolint:gosec // no text is longer than maxText
			}
		}
		i += size
	}
	if off == nil {
		return t, nil
	}
	return string(b), append(off, int32(len(t))) //nolint:gosec // no text is longer than maxText
}

func percentAt(t string, i int) (string, int) {
	if t[i] != '%' || i+2 >= len(t) || !isHex(t[i+1]) || !isHex(t[i+2]) {
		return "", 0
	}
	n, _ := strconv.ParseUint(t[i+1:i+3], 16, 8)
	return string([]byte{byte(n)}), 3
}

func backslashAt(t string, i int) (string, int) {
	if t[i] != '\\' || i+1 == len(t) {
		return "", 0
	}
	number := func(at, digits int) (rune, bool) {
		if at+digits > len(t) || !allHex(t[at:at+digits]) {
			return 0, false
		}
		n, _ := strconv.ParseUint(t[at:at+digits], 16, 32)
		return rune(n), true //nolint:gosec // it has eight hex digits at most, and four where they are a rune
	}
	switch c := t[i+1]; c {
	case '"', '\\', '/', '\'', '&':
		return t[i+1 : i+2], 2
	case 'b', 'f', 'n', 'r', 't':
		return string("\b\f\n\r\t"[strings.IndexByte("bfnrt", c)]), 2
	case 'x':
		if r, ok := number(i+2, 2); ok {
			return string(r), 4
		}
	case 'u':
		r, ok := number(i+2, 4)
		if !ok {
			return "", 0
		}
		if utf16.IsSurrogate(r) && strings.HasPrefix(t[i+6:], `\u`) {
			if low, ok := number(i+8, 4); ok && utf16.DecodeRune(r, low) != utf8.RuneError {
				return string(utf16.DecodeRune(r, low)), 12
			}
		}
		return string(r), 6
	}
	return "", 0
}

// maxEntity is the most bytes of a character in HTML that is read.
const maxEntity = 10

func entityAt(t string, i int) (string, int) {
	if t[i] != '&' {
		return "", 0
	}
	n := strings.IndexByte(t[i:min(len(t), i+maxEntity)], ';') + 1
	if n == 0 {
		return "", 0
	}
	// One with no ; of its own, as &lt is taken too, has the text behind it in what is unescaped.
	if as := html.UnescapeString(t[i : i+n]); utf8.RuneCountInString(as) == 1 {
		return as, n
	}
	return "", 0
}

// place is where [i, j) of v stands in the text as it is, and the escapes that it stands in there, the innermost first.
func (v *reading) place(i, j int) (start, end int, escapes []Escape) {
	for ; v.of != nil; v = v.of {
		a, b := int(v.off[i]), int(v.off[j])
		if v.of.text[a:b] != v.text[i:j] {
			escapes = append(escapes, v.escape(i, j, a))
		}
		i, j = a, b
	}
	return i, j, escapes
}

// escape is how [i, j) of v is escaped in the reading that v is of, where it starts at a.
func (v *reading) escape(i, j, a int) Escape {
	e := Escape{Code: v.code}
	k, _ := slices.BinarySearchFunc(v.queries, a, func(q [2]int, at int) int { return cmp.Compare(q[1], at+1) })
	if k < len(v.queries) && a > v.queries[k][0] {
		e.Code = Query
	}
	for k := i; k < j; k++ {
		c, as := v.text[k], v.of.text[v.off[k]:v.off[k+1]]
		if as == v.text[k:k+1] || alnum(c) || c >= utf8.RuneSelf || as == "+" {
			continue
		}
		if strings.IndexByte(e.Signs, c) < 0 {
			e.Signs += string(rune(c))
		}
		e.Lower = e.Lower || c != '\\' && as[0] != '&' && len(as) > 2 && strings.ContainsAny(as[1:], "abcdef")
	}
	return e
}

func alnum(c byte) bool { return isDigit(c) || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isHex(c byte) bool { return isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }

func allHex(t string) bool {
	for i := range len(t) {
		if !isHex(t[i]) {
			return false
		}
	}
	return true
}
