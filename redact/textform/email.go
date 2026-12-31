// SPDX-License-Identifier: BSD-3-Clause

package textform

import "strings"

// address is the span of an e-mail match: its local part from start, its domain from domain, and its end.
type address struct{ start, domain, end int }

func isLocal(c byte) bool {
	return alnum(c) || c == '.' || c == '_' || c == '%' || c == '+' || c == '-'
}

// addresses are the e-mail matches in v, left to right and without overlap: a run of local characters, an @, and a
// domain of letters, digits, dots and hyphens that ends in a dot and letters. The local run reaches back no
// further than the previous match's end, and the domain is as long as it can be. A regexp would find
// the same, and take most of the time of a large text.
func addresses(v string) []address {
	var out []address
	last := 0
	for at := strings.IndexByte(v, '@'); at >= 0; {
		from := at + 1
		start := at
		for start > last && isLocal(v[start-1]) {
			start--
		}
		if end := domainEnd(v, at+1); start < at && end > 0 {
			out = append(out, address{start, at + 1, end})
			last, from = end, end
		}
		next := strings.IndexByte(v[from:], '@')
		if next < 0 {
			break
		}
		at = from + next
	}
	return out
}

// domainEnd is where the domain at v[from:] ends, or -1 when it holds no dot followed by a letter with at least one
// character before that dot. The dot taken is the last one that a letter follows, and every letter after it belongs to the
// domain.
func domainEnd(v string, from int) int {
	end := from
	for end < len(v) && (alnum(v[end]) || v[end] == '.' || v[end] == '-') {
		end++
	}
	for dot := end - 2; dot > from; dot-- {
		if v[dot] == '.' && isLetter(v[dot+1]) {
			end = dot + 2
			for end < len(v) && isLetter(v[end]) {
				end++
			}
			return end
		}
	}
	return -1
}
