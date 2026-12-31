// SPDX-License-Identifier: BSD-3-Clause

package textform

import (
	"regexp"
	"strings"
)

// base64Runs finds long runs of base64. One of small letters or capitals alone, or without digits, is more often words.
func base64Runs(v string, o Options, add adder) {
	in := func(c byte, slash bool) bool { return alnum(c) || c == '+' || c == '=' || c == '/' && slash }
	test := func(i, j int) {
		var up, low, dig bool
		for _, c := range []byte(v[i:j]) {
			up, low, dig = up || c >= 'A' && c <= 'Z', low || c >= 'a' && c <= 'z', dig || digit(c)
		}
		if j-i >= 40 && up && low && dig {
			add(i, j, Base64)
		}
	}
	// An invented number that stands in a run is cut out of it, and what is left is tested.
	segment := func(i, j int) {
		for k := i; k < j; k++ {
			e := k
			for e < j && alnum(v[e]) {
				e++
			}
			if e-k >= 32 && strings.Trim(v[k:e], "0123456789abcdefABCDEF") == "" &&
				o.invented(HexRun, strings.ToLower(v[k:e])) {
				test(i, k)
				i = e
			}
			k = e
		}
		test(i, j)
	}
	paths := newRootPaths(v, o.Root)
	for i := 0; i < len(v); {
		if !in(v[i], !o.Path) {
			i++
			continue
		}
		j := i
		for j < len(v) && in(v[j], !o.Path) {
			j++
		}
		// A run in a token that holds a path of the service is read as a path: each of its segments is tested alone.
		if o.Path || !paths.holds(i, j) {
			segment(i, j)
		} else {
			for k := i; k < j; {
				e := j
				if x := strings.IndexByte(v[k:j], '/'); x >= 0 {
					e = k + x
				}
				segment(k, e)
				k = e + 1
			}
		}
		i = j
	}
}

// cryptHash is a hash as crypt(5) writes one: its method, one or two fields of rounds, cost and salt, and a digest of 22
// characters at least, its slashes escaped or not, as JSON may write them. jwt is a token of three parts, the first a
// JSON object's base64.
var (
	cryptHash = regexp.MustCompile(`\$(?:[1567]|2[abxy]?|g?y)\$(?:[^\s$"]{0,64}\$){1,2}[./\\0-9A-Za-z]{22,}`)
	jwt       = regexp.MustCompile(`eyJ[0-9A-Za-z_-]{8,}\.[0-9A-Za-z_-]{4,}\.[0-9A-Za-z_-]{16,}`)
)

// credentials finds the credentials that say by their form alone what they are.
func credentials(v string, add adder) {
	if strings.Count(v, "$") >= 3 {
		for _, m := range cryptHash.FindAllStringIndex(v, -1) {
			add(m[0], m[1], CryptHash)
		}
	}
	if strings.Contains(v, "eyJ") {
		for _, m := range jwt.FindAllStringIndex(v, -1) {
			add(m[0], m[1], JWT)
		}
	}
}

// rootPaths says of runs taken left to right whether each is part of a path of the service. It reads the text once
// however many the runs: looking back from each takes quadratic time.
type rootPaths struct {
	v, root string
	// from is where the path bytes that end at at start, and next the first root at or after from.
	at, from, next int
	read           int // the bytes read, which a test holds to the text's length
}

func newRootPaths(v, root string) *rootPaths { return &rootPaths{v: v, root: root, next: -1} }

// holds says whether path characters alone join v[i:j] to a root before it or in it.
func (p *rootPaths) holds(i, j int) bool {
	if p.root == "" {
		return false
	}
	for ; p.at < i; p.at++ {
		p.read++
		if !pathByte(p.v[p.at]) {
			p.from = p.at + 1
		}
	}
	if p.next < p.from {
		k := strings.Index(p.v[p.from:], p.root)
		if k < 0 {
			k = len(p.v) - p.from
		}
		p.next = p.from + k
		p.read += k
	}
	// Of the bytes a run holds, + and = alone are none of a path's.
	return p.next+len(p.root) <= j && !strings.ContainsAny(p.v[max(p.next, i):j], "+=")
}

// pathByte says whether a byte is one a path of the service is written in; + and =, which base64 holds, are not.
func pathByte(c byte) bool { return alnum(c) || strings.IndexByte("/_-.~%", c) >= 0 }
