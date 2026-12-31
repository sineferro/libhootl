// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Scrub replaces the secrets that it was given with redactions. The zero value has no secrets and is ready to use.
//
// It finds a secret as the usual encoders of JSON, HTML, XML, URLs and program text write it. Each character may be as it is or
// in any of the usual escapes, whatever the characters beside it are: encoders disagree about which characters they escape, and
// how. It also finds a secret
//
//   - escaped twice, such as HTML within JSON, or a URL within a URL
//   - in hex and in base64, also inside the base64 of a longer text, such as user:password
//
// It does not find a secret that is
//
//   - escaped three times, or escaped and then written in base64 or hex
//   - split by something else, such as a line break in base64 or what stands between the bytes in hex, as in
//     5a 71, 5a:71 and 0x5a 0x71. To look for those too would slow down every text with many numbers
//   - in a character set other than UTF-8
//   - compressed, hashed or encrypted
//   - written with letters or digits as HTML entities or percent escapes, which no usual encoder does
//   - written with an HTML name, unless it is of the five special characters, of a letter or sign of Latin-1, or of the euro
//   - inside the base64 of a longer text and so short that fewer than eight characters depend on the secret alone, as a shorter
//     match would be chance. Seven bytes are always enough
//
// Occurrences that overlap become one redaction.
//
// A secret that repeats itself, such as a thousand zeros, is slow to look for in a text that repeats the same: the work for each
// byte then grows with the length of the secret. Neither a random secret nor an ordinary text does that.
type Scrub struct {
	forms    forms
	wild     []reach // the nodes of the secrets that were recalled: a second pass matches these through a redaction too
	wildest  int     // the most bytes that one of them is written in
	longest  int     // the most bytes that decide what is done at a place
	key      Key
	recalled map[int][][16]byte // the MACs of the digests Recall was given, by length
}

// maxSpan bounds a union of occurrences the Reader holds before it writes what it has as one redaction and goes on:
// the union's bytes are all redacted still, in adjacent redactions.
const maxSpan = 64 << 10

// Add adds a secret, which s replaces from now on in every form. An empty secret is ignored.
//
// A secret of several lines, such as a private key, is found with \n and with \r\n at the end of its lines, and also where the
// end of the last line is missing.
func (s *Scrub) Add(secret string) {
	for _, v := range lineEnds(secret) {
		s.forms.secret(v)
		s.forms.within(v)
	}
	s.longest = max(s.longest, s.forms.longest)
}

// lineEnds returns secret, and if it has several lines, what else it may be. These are texts of their own because base64 hides
// the line ends.
func lineEnds(secret string) []string {
	lines := strings.TrimRight(secret, "\r\n")
	if !strings.Contains(lines, "\n") {
		return []string{secret}
	}
	lines = strings.ReplaceAll(lines, "\r\n", "\n")
	return []string{secret, lines, strings.ReplaceAll(lines, "\n", "\r\n")}
}

// Find returns the places of the secrets in text, in order and apart, and changes nothing there: they are what String writes a
// redaction for.
//
// Only where s recognizes a secret in this very text that it knows by its digest, String may take more. It then reads its own
// output once more, and a redaction there matches any part of a secret. Find gives the places where the secret stands whole.
func (s *Scrub) Find(text string) []Span {
	st := &stream{}
	out := s.places([]byte(text), st)
	if len(st.from) > 0 {
		out = s.places([]byte(text), &stream{again: true})
	}
	return out
}

// places are the spans of the secrets in b, which is a whole text, but for one recalled in it before the place where it was met.
func (s *Scrub) places(b []byte, st *stream) []Span {
	if len(s.forms.texts) == 0 && len(s.recalled) == 0 {
		return nil
	}
	s.recall(b, st)
	return s.forms.find(nil, b, len(b), st.starts(), &st.walk, false)
}

// String returns v with all secrets replaced. It makes the second pass by itself if v needs one.
func (s *Scrub) String(v string) string {
	st := &stream{}
	out := redactSpans(v, s.places([]byte(v), st))
	if len(st.from) > 0 {
		whole, _ := io.ReadAll(s.again(strings.NewReader(out), Whole))
		out = string(whole)
	}
	return out
}

// ErrAgain ends a FirstPass in place of io.EOF if what it gave may still hold a secret. This happens only after Recall: the pass
// may recognize a secret when an earlier place with the same secret has already gone out. Read what the pass gave once more,
// through FirstPass.Again.
//
// If the source failed too, the error wraps both ErrAgain and the error of the source.
var ErrAgain = errors.New("credential: the text may still hold a secret and has to be read through Again")

// ending returns the error with which the pass ends if its source ended with err.
func (x *FirstPass) ending(err error) error {
	switch {
	case len(x.st.from) == 0:
		return err
	case err == io.EOF:
		return ErrAgain
	}
	return fmt.Errorf("%w: %w", ErrAgain, err)
}

// cut appends to dst b with its secrets replaced, as far as b decides: to its end when final, and otherwise up to
// where an occurrence starting later could run past it, or a union still open could grow. The first covered bytes
// of b are a union's that an earlier cut redacted already. It returns dst, how much of b it took, and how much of
// what it left it redacted already.
func (s *Scrub) cut(dst, b []byte, covered int, final bool, st *stream) ([]byte, int, int) {
	dst, took, covered, _ := s.cutFold(dst, b, covered, final, st, false, -1)
	return dst, took, covered
}

// folds is what cutFold leaves to a redaction beside b: lead, the bytes of the union of its first covered bytes
// that it did not write, once that union ends; tail, those of a union that holds the fragment at fold, or -1; and
// whether one union is both.
type folds struct {
	lead   int
	ended  bool
	tail   int
	bridge bool
}

// cutFold is cut, b being text between redactions Again keeps: when folded, the union of its first covered bytes is
// a fragment's, and from fold to its end is another's (a final b's), each written by the redaction it touches.
func (s *Scrub) cutFold(dst, b []byte, covered int, final bool, st *stream, folded bool, fold int) ([]byte, int, int,
	folds) {
	res := folds{tail: -1}
	s.recall(b, st)
	longest := s.longest
	if st.again { // nothing is recalled, so no string has to be whole
		longest = s.forms.longest
	}
	limit := len(b) // occurrences starting before it are whole in b
	if !final && longest > 0 {
		limit = max(0, len(b)-longest+1)
	}
	us := st.unions[:0]
	if covered > 0 {
		us = append(us, Span{0, covered})
	}
	us = s.forms.find(us, b, limit, st.starts(), &st.walk, false)
	if fold >= 0 {
		us = join(us, Span{fold, len(b)})
	}
	st.unions = us
	taken := covered
	for i, u := range us {
		if u.Start > taken {
			dst = append(dst, b[taken:u.Start]...)
		}
		open := !final && u.End > limit // it may grow, or what follows may join it
		if open && u.End-u.Start <= maxSpan {
			return dst, u.Start, max(0, taken-u.Start), res
		}
		n := u.End - max(u.Start, taken) // the bytes of u that are not redacted yet
		lead, tail := folded && covered > 0 && i == 0, fold >= 0 && i == len(us)-1
		switch {
		case lead:
			res.lead, res.ended, res.bridge = n, true, tail
		case tail:
			res.tail = n
		case n > 0:
			dst = append(dst, Redaction(n)...)
		}
		if taken = max(taken, u.End); open {
			// Too long to hold: it is redacted as far as it runs, and what may yet join it is read on from limit.
			return dst, limit, u.End - limit, res
		}
	}
	upto := max(taken, limit)
	return append(dst, b[taken:upto]...), upto, 0, res
}

// Reader returns a reader of r with all secrets replaced. After Recall, the reader may end with ErrAgain in place of io.EOF. Then
// its output needs a second pass, through FirstPass.Again.
//
// It holds a bounded part of r in memory: a few times the length of the longest form, and at most some 64 KiB of occurrences that
// overlap. If r fails with an error other than io.EOF, the last bytes are replaced too if they could be the start of a secret.
// The error comes after them.
func (s *Scrub) Reader(r io.Reader) *FirstPass { return &FirstPass{s: s, r: r} }

// FirstPass is the reader that Scrub.Reader returns.
type FirstPass struct {
	s       *Scrub
	r       io.Reader
	in, out []byte
	off     int
	covered int // the bytes in that a union already redacted
	err     error
	st      stream
}

// stream is where a scrub is in one body: so a form recalled within it is replaced from where it was met on, the
// same however the body is read, and wherever it is met in a later body.
type stream struct {
	again   bool          // a body read again, in which nothing is recalled
	base    int64         // the body's offset of the bytes cut is given
	slashes int           // the backslashes running up to base, which escape a quote there when odd
	from    map[int]int64 // where in the body a text was recalled, by its index in forms
	walk    walk
	unions  []Span
}

// starts are the places in the bytes cut is given from which on each recalled text is replaced, by its index in forms.
func (st *stream) starts() map[int]int {
	if len(st.from) == 0 {
		return nil
	}
	out := make(map[int]int, len(st.from))
	for k, at := range st.from {
		out[k] = int(max(at-st.base, 0))
	}
	return out
}

// passed moves st past the first took bytes of b.
func (st *stream) passed(b []byte, took int) {
	run := took - len(bytes.TrimRight(b[:took], `\`))
	if run == took {
		st.slashes += run
	} else {
		st.slashes = run
	}
	st.base += int64(took)
}

const scrubChunk = 32 << 10

// cutTail is out with its longest tail that is the start of a form redacted: a body that ended uncleanly may have
// ended within a secret. A whole form there is redacted already.
func (s *Scrub) cutTail(out []byte) []byte {
	at := max(0, len(out)-s.forms.longest)
	var w walk
	s.forms.find(nil, out[at:], len(out)-at, nil, &w, true)
	if len(w.now) == 0 {
		return out
	}
	first := at + w.now[0].start
	return append(out[:first], Redaction(len(out)-first)...)
}

// Read is for io.Reader.
func (x *FirstPass) Read(p []byte) (int, error) {
	for x.off == len(x.out) {
		if x.err != nil {
			return 0, x.err
		}
		want := max(2*max(x.s.longest, len(x.in)), 1)
		for len(x.in) < want && x.err == nil {
			x.in = slices.Grow(x.in, scrubChunk)
			n, err := x.r.Read(x.in[len(x.in) : len(x.in)+scrubChunk])
			x.in, x.err = x.in[:len(x.in)+n], err
		}
		var took int
		x.out, took, x.covered = x.s.cut(x.out[:0], x.in, x.covered, x.err != nil, &x.st)
		x.st.passed(x.in, took)
		if x.err != nil && x.err != io.EOF {
			x.out = x.s.cutTail(x.out)
		}
		if x.err != nil {
			x.err = x.ending(x.err)
		}
		x.in, x.off = x.in[:copy(x.in, x.in[took:])], 0
	}
	n := copy(p, x.out[x.off:])
	x.off += n
	return n, nil
}
