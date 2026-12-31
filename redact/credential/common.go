// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"bytes"
	"io"
	"slices"
	"strings"
)

// IsCommon reports whether a text may well contain secret by chance: it is shorter than 8 bytes, or it is a single word or number
// shorter than 16. A Scrub would damage names and numbers that contain such a secret. Give it to a Common instead. An empty
// secret is not common.
func IsCommon(secret string) bool {
	const short, long = 8, 16
	return secret != "" && (len(secret) < short || len(secret) < long &&
		(strings.IndexFunc(secret, func(r rune) bool { return !isLetter(r) }) < 0 || number(secret)))
}

func isLetter(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }

func number(s string) bool { return strings.Trim(s, "0123456789") == "" }

// Common replaces secrets that are also common words, for which IsCommon is true. The zero value has no secrets and is ready to
// use. It finds a secret in the forms that Scrub knows, but not inside the base64 of a longer text, and only as a whole word.
//
// In JSON it replaces only inside of strings, so that the JSON stays valid. It leaves a secret that is
//
//   - in the name of a member
//   - a whole segment of a path, such as /Accounts/admin
//   - the whole value of a member that Keep names
//
// Input that is not JSON is treated as plain text, from the place on where it stops being JSON.
type Common struct {
	// Keep names the JSON members whose whole value is left alone even if it equals a secret, such as the name of an account.
	// Write each name as it is in the JSON, with its escapes.
	Keep []string

	forms forms
}

func (c *Common) start() place {
	p := place{keep: c.Keep}
	for _, name := range c.Keep {
		p.most = max(p.most, len(name)+1)
	}
	return p
}

// Add adds a secret, which c replaces from now on. An empty secret is ignored.
func (c *Common) Add(secret string) { c.forms.secret(secret) }

// String returns v with all secrets replaced.
func (c *Common) String(v string) string {
	return redactSpans(v, c.Find(v))
}

// Find returns the places of the secrets in text that String writes a redaction for, in order and apart. It changes nothing
// there.
func (c *Common) Find(text string) []Span {
	if len(c.forms.texts) == 0 {
		return nil
	}
	at := c.start()
	out, _ := c.find([]byte(text), &at, io.EOF)
	return out
}

// Reader returns a reader of r with all secrets replaced. Redactions in r stay as they are. If r fails, the last bytes are
// replaced too if they could be the start of a secret. The error comes after them. ErrAgain is no failure: r is whole, and the
// new reader ends with ErrAgain as well.
func (c *Common) Reader(r io.Reader) io.Reader {
	if len(c.forms.texts) == 0 {
		return r
	}
	return &commoned{c: c, r: r, at: c.start()}
}

type commoned struct {
	c       *Common
	r       io.Reader
	at      place
	in, out []byte
	off     int
	err     error
}

func (x *commoned) Read(p []byte) (int, error) {
	for x.off == len(x.out) {
		if x.err != nil {
			return 0, x.err
		}
		for want := 2 * x.c.ahead(); len(x.in) < want && x.err == nil; {
			x.in = slices.Grow(x.in, scrubChunk)
			n, err := x.r.Read(x.in[len(x.in) : len(x.in)+scrubChunk])
			x.in, x.err = x.in[:len(x.in)+n], err
		}
		var took int
		x.out, took = x.c.cut(x.out[:0], x.in, &x.at, x.err)
		x.in, x.off = x.in[:copy(x.in, x.in[took:])], 0
	}
	n := copy(p, x.out[x.off:])
	x.off += n
	return n, nil
}

// ahead is how many bytes decide what is done at a place: a form or a redaction, and the longest word of JSON after.
func (c *Common) ahead() int { return max(c.forms.longest, maxMarker) + len("false") }

// cut appends to dst b with its secrets replaced, as far as b decides, and says how much of b it took.
func (c *Common) cut(dst, b []byte, at *place, end error) ([]byte, int) {
	spans, took := c.find(b, at, end)
	return appendRedacted(dst, b[:took], spans), took
}

// find is where in b its secrets stand, as far as b decides: to its end once end says how the input ended. It says how much of
// b it read, and at is there then.
func (c *Common) find(b []byte, at *place, end error) ([]Span, int) {
	var out []Span
	upto := len(b)
	if end == nil {
		upto = max(0, len(b)-c.ahead()+1)
	}
	i := 0
	var w walk
	for i < upto {
		n := 1
		if b[i] == '<' {
			n = max(1, MarkedAt(string(b[i:min(len(b), i+maxMarker)])))
		}
		if n > 1 {
			at.passMarker()
			i += n
			continue
		}
		at.look(b[i:])
		if m := c.match(b[i:], at, end, &w); m > 0 {
			n = m
			out = append(out, Span{i, i + n})
		}
		for k := i; k < i+n; k++ {
			at.look(b[k:])
			at.pass(b[k])
		}
		i += n
	}
	return out, i
}

// match is the length of the form to replace that b starts with, or, at an unclean end, of the start of one; 0 for none. A b
// shorter than ahead is the input's last.
func (c *Common) match(b []byte, at *place, end error, w *walk) int {
	if !c.forms.first[b[0]] || !at.open() {
		return 0
	}
	lengths, more := c.forms.at(b, w)
	if more && end != nil && end != io.EOF && end != ErrAgain {
		lengths = append(lengths, len(b))
	}
	for _, n := range slices.Backward(lengths) {
		switch {
		case len(b) > n && wordByte(b[n]):
		case at.str && at.ident && at.first && len(b) > n && b[n] == '"':
		case !at.holds(b, n):
		default:
			return n
		}
	}
	return 0
}

// wordByte says whether c joins what stands on either side of it into one word. A byte past ASCII does not: it may be a
// quotation mark, or a letter of a script that writes no spaces.
func wordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

func hexByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// maxNest bounds the objects and arrays a place keeps count of; JSON nested deeper is text.
const maxNest = 10000

// place is where a body has been read to: in its JSON, and in the word and the path that run up to there.
type place struct {
	keep    []string // Common's
	most    int      // of a member's name to hold: one byte more than any of keep
	text    bool     // the body is no JSON, or none from somewhere before on
	begun   bool
	nest    []bool // the objects, true, and the arrays open
	naming  bool   // a string that starts here is a member's name
	str     bool   // within a string
	name    bool   // which is a member's name
	first   bool   // at the first byte of the string
	ident   bool   // which is the value of one of keep
	member  []byte // the start of the last member's name
	slashes int    // the backslashes that run up to here
	code    int    // the digits still to come of a \u escape
	percent int    // and of a percent escape
	joined  bool   // the byte before is of the same word as one here
	run     bool   // within a run of the bytes of a path
	path    bool   // which starts with a slash
	slash   bool   // the byte before is a slash
}

// open says whether a form may be replaced here.
func (p *place) open() bool {
	switch {
	case p.joined, p.path && p.slash, p.str && p.name:
		return false
	case p.str && p.slashes%2 == 1, p.code > 0: // the form would take part of an escape with it
		return false
	}
	return true
}

// holds says whether the n bytes b starts with are of a text: they stand in one string and end in no half of an escape, or
// the body is no JSON by their end. Any others are the JSON's own.
func (p place) holds(b []byte, n int) bool {
	p.nest, p.member = slices.Clone(p.nest), slices.Clone(p.member)
	in := p.str
	for i := 0; i < n && !p.text; i++ {
		if p.look(b[i:]); !p.text {
			p.pass(b[i])
			in = in && p.str
		}
	}
	return p.text || in && p.slashes%2 == 0
}

// look finds the body to be text from b on where b goes on with nothing JSON may hold there.
func (p *place) look(b []byte) {
	if p.text || p.str {
		p.text = p.text || b[0] < 0x20
		p.str = p.str && !p.text
		return
	}
	switch c := b[0]; {
	case strings.IndexByte(" \t\r\n", c) >= 0, !p.begun && strings.IndexByte("\xef\xbb\xbf", c) >= 0:
	case !p.begun:
		p.text = c != '{' && c != '['
	case len(p.nest) == 0:
		p.text = true
	case isLetter(rune(c)) && !p.joined:
		p.text = !slices.ContainsFunc([]string{"true", "false", "null"}, func(w string) bool {
			return bytes.HasPrefix(b, []byte(w))
		})
	case c == '}' || c == ']':
		p.text = p.nest[len(p.nest)-1] != (c == '}')
	case c == '{' || c == '[':
		p.text = len(p.nest) == maxNest
	default:
		p.text = !wordByte(c) && strings.IndexByte(`",:+.`, c) < 0
	}
}

// pass moves the place past c, which look took.
func (p *place) pass(c byte) {
	if !p.text {
		p.structure(c)
	}
	escaped := p.slashes > 0 && strings.IndexByte("nrtbfu", c) >= 0
	digit := (p.code > 0 || p.percent > 0) && hexByte(c)
	switch {
	case escaped && c == 'u':
		p.code = 4
	case c == '%':
		p.code, p.percent = 0, 2
	case digit:
		p.code, p.percent = max(0, p.code-1), max(0, p.percent-1)
	default:
		p.code, p.percent = 0, 0
	}
	p.joined = wordByte(c) && !escaped && !digit
	if c == '\\' {
		p.slashes++
		return // a slash written escaped goes on with its path
	}
	p.slashes = 0
	switch of := !escaped && (wordByte(c) || strings.IndexByte("/.%~$+", c) >= 0); {
	case !of:
		p.run, p.path = false, false
	case !p.run:
		p.run, p.path = true, c == '/'
	}
	p.slash = c == '/'
}

// structure follows the strings, objects and arrays of the JSON past c.
func (p *place) structure(c byte) {
	if p.str {
		p.first = false
		if c == '"' && p.slashes%2 == 0 {
			p.str = false
		} else if p.name && len(p.member) < p.most {
			p.member = append(p.member, c)
		}
		return
	}
	switch c {
	case '"':
		p.str, p.name, p.first, p.naming = true, p.naming, true, false
		if p.ident = !p.name && slices.Contains(p.keep, string(p.member)); p.name || p.ident {
			p.member = p.member[:0]
		}
	case '{', '[':
		p.begun, p.nest, p.naming, p.member = true, append(p.nest, c == '{'), c == '{', p.member[:0]
	case '}', ']':
		p.nest = p.nest[:len(p.nest)-1]
	case ',':
		p.naming, p.member = p.nest[len(p.nest)-1], p.member[:0]
	}
}

// passMarker moves the place past a redaction, which stands for a word of its own.
func (p *place) passMarker() {
	p.first, p.slashes, p.code, p.percent = false, 0, 0, 0
	p.joined, p.run, p.path, p.slash = false, false, false, false
}
