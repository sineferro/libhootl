// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"io"
	"math"
	"slices"
	"strconv"
)

// End says how a text ends that FirstPass.Again reads. There is no default: the zero value is treated as Cut, which leaks
// nothing.
type End uint8

const (
	// Whole is a text with all that the first pass gave.
	Whole End = iota + 1
	// Cut is a text that lacks the end of what the first pass gave, as after a limit on its size. The cut may have gone through a
	// secret, and the start of one cannot be told from other text. So Again drops the last bytes: up to a few times as many as
	// the longest secret may be written in.
	Cut
)

// Again returns a reader of written, with all secrets replaced that the Scrub knows by now. written must be what p gave, or its
// start if end is Cut. It may have passed through a Common since.
//
// The first pass may have replaced a part of a secret, where that overlaps another. Again finds such a secret as well: a
// redaction matches as many bytes of any value as it stands for. The new redaction covers both. All other redactions stay as they
// are.
func (p *FirstPass) Again(written io.Reader, end End) io.Reader { return p.s.again(written, end) }

func (s *Scrub) again(r io.Reader, end End) io.Reader {
	return &again{s: s, r: r, cut: end != Whole, st: stream{again: true}, lefts: map[int64]int64{}, rights: map[int64]int64{}}
}

type again struct {
	s       *Scrub
	r       io.Reader
	in, out []byte
	off     int
	base    int64 // the body's offset of in
	covered int   // the bytes in starts with that a union already redacted, or a fragment's when folded
	folded  bool
	err     error
	cut     bool // the end of r is not that of the body
	// A redaction written once it is known what joins it: its count, and as it came when nothing did.
	pending bool
	count   int64
	as      []byte
	joined  bool
	lefts   map[int64]int64 // by the body's offset of a redaction's end, the length of the fragment after it
	rights  map[int64]int64 // by the body's offset of a redaction, where the fragment before it starts
	walk    walk
	st      stream
}

// piece is a run of text between redactions, or a redaction, in the bytes held.
type piece struct {
	start, end int
	n          int64 // the bytes a redaction stands for, or -1 for text
}

func (x *again) Read(p []byte) (int, error) {
	for x.off == len(x.out) {
		x.out, x.off = x.out[:0], 0
		if x.err != nil && (x.err != io.EOF || len(x.in) == 0) {
			if x.pending {
				x.flush()
				continue
			}
			return 0, x.err
		}
		want := max(2*max(x.s.forms.longest, maxMarker, len(x.in)), 1)
		for len(x.in) < want && x.err == nil {
			x.in = slices.Grow(x.in, scrubChunk)
			n, err := x.r.Read(x.in[len(x.in) : len(x.in)+scrubChunk])
			x.in, x.err = x.in[:len(x.in)+n], err
		}
		ended := x.err
		if x.cut && ended == io.EOF {
			x.err = nil // decided as though more followed
		}
		pieces := x.split()
		x.fragments(pieces)
		took := x.emit(pieces, x.upto(pieces))
		x.in = x.in[:copy(x.in, x.in[took:])]
		x.base += int64(took)
		if x.err != ended {
			// A redaction still pending may yet be joined to what follows, so it is undecided too.
			x.in, x.err, x.pending = x.in[:0], ended, false
		}
		for _, m := range []map[int64]int64{x.lefts, x.rights} {
			for at := range m {
				if at < x.base {
					delete(m, at)
				}
			}
		}
	}
	n := copy(p, x.out[x.off:])
	x.off += n
	return n, nil
}

// split is the held bytes as text and redactions, as far as a redaction may start: one starting in the last few
// bytes may run past them.
func (x *again) split() []piece {
	safe := len(x.in)
	if x.err == nil {
		safe = max(0, safe-(maxMarker-1))
	}
	var out []piece
	text := 0
	for i := 0; i < safe; i++ {
		if x.in[i] != '<' {
			continue
		}
		n := MarkedAt(string(x.in[i:min(len(x.in), i+maxMarker)]))
		if n == 0 {
			continue
		}
		if i > text {
			out = append(out, piece{text, i, -1})
		}
		v, _ := strconv.Atoi(string(x.in[i+len(markerPrefix) : i+n-1]))
		out = append(out, piece{i, i + n, int64(max(v, 1))})
		text, i = i+n, i+n-1
	}
	if end := max(text, safe); end > text {
		out = append(out, piece{text, end, -1})
	}
	return out
}

// upto is how far the pieces held decide: to the end once r has, and otherwise to where what follows stands for
// as many bytes as the longest recalled form, so each match that starts before it is whole in them.
func (x *again) upto(pieces []piece) int {
	if x.err != nil {
		return len(x.in)
	}
	if len(pieces) == 0 {
		return 0
	}
	if x.s.wildest == 0 {
		return pieces[len(pieces)-1].end
	}
	after := int64(0)
	for i := len(pieces) - 1; i >= 0; i-- {
		pc := pieces[i]
		if pc.n < 0 {
			if l := int64(x.s.wildest) - after; int64(pc.end-pc.start) >= l {
				return pc.end - int(max(l, 0))
			}
			after += int64(pc.end - pc.start)
			continue
		}
		if after += min(pc.n, int64(x.s.wildest)); after >= int64(x.s.wildest) {
			return pc.start
		}
	}
	return 0
}

// fragments notes, for each redaction in pieces a recalled secret was met through, where the fragment of it in the
// text before the redaction starts, and the length of the one in the text after.
//
// A redaction stands for no more bytes than the longest form has: a match cannot run through more. A match that starts within
// one, or ends there, is taken to do so at its first byte, as only the text beside it matters.
func (x *again) fragments(pieces []piece) {
	if len(x.s.wild) == 0 {
		return
	}
	f, w := &x.s.forms, &x.walk
	w.reset(f)
	defer w.tell()
	for i, pc := range pieces {
		met := Span{Start: pc.start} // the matches that end here all hold the start of this piece, so their union is one span
		if pc.n >= 0 {
			n := int(min(pc.n, int64(x.s.wildest)))
			for k := 0; k < n && len(w.now) > 0; k++ {
				if w.pass(0, true); w.ended >= 0 {
					met = Span{min(met.Start, w.ended), pc.start + 1}
				}
			}
			read(len(x.s.wild))
			for _, r := range x.s.wild {
				if r.start <= n {
					w.add(reach{r.at, pc.start})
				}
			}
		} else {
			tail := pc.end // from here on a match may run into the redaction that follows
			if i+1 < len(pieces) {
				tail = max(pc.start, pc.end-x.s.wildest)
			}
			for at := pc.start; at < pc.end; at++ {
				if len(w.now) == 0 && at < tail {
					if at = tail; at == pc.end {
						break
					}
				}
				c := x.in[at]
				w.pass(c, false)
				if w.ended >= 0 && w.ended < pc.start {
					met = Span{min(met.Start, w.ended), at + 1}
				}
				if at >= tail && f.first[c] {
					for _, k := range f.starts[c] {
						if f.texts[k].wild {
							w.follow(reach{f.texts[k].at, at}, c, false)
						}
					}
				}
			}
		}
		if met.End > 0 {
			x.note(pieces[:i+1], met)
		}
	}
}

// note notes the fragments of a match, which ends in the last of pieces.
func (x *again) note(pieces []piece, met Span) {
	for _, pc := range slices.Backward(pieces) {
		if pc.end <= met.Start {
			break
		}
		if pc.n >= 0 {
			continue
		}
		if met.Start < pc.start {
			at := x.base + int64(pc.start)
			x.lefts[at] = max(x.lefts[at], int64(min(met.End, pc.end)-pc.start))
		}
		if met.End > pc.end {
			at, start := x.base+int64(pc.end), x.base+int64(max(met.Start, pc.start))
			if old, ok := x.rights[at]; !ok || start < old {
				x.rights[at] = start
			}
		}
	}
}

// emit writes the pieces that start before upto, and says how many bytes of in it took.
func (x *again) emit(pieces []piece, upto int) int {
	took := 0
	for i, pc := range pieces {
		if pc.start >= upto {
			break
		}
		if pc.n >= 0 {
			x.mark(pc)
			took = pc.end
			continue
		}
		end, final, fold := min(pc.end, upto), x.err != nil && pc.end == len(x.in), -1
		if i+1 < len(pieces) && pieces[i+1].start < upto {
			end, final = pc.end, true
			if at, ok := x.rights[x.base+int64(pc.end)]; ok {
				fold = int(at - x.base - int64(pc.start))
			}
		}
		if !final && x.covered >= end-pc.start {
			break
		}
		n := x.text(pc.start, end, final, fold)
		if took = pc.start + n; n < end-pc.start {
			break
		}
	}
	if x.err != nil && took == len(x.in) && x.pending {
		x.flush()
	}
	return took
}

// text cuts the text from start to end, a fragment's union joined to the redaction it touches, and says how many
// bytes it took.
func (x *again) text(start, end int, final bool, fold int) int {
	at := len(x.out)
	out, n, covered, res := x.s.cutFold(x.out, x.in[start:end], x.covered, final, &x.st, x.folded,
		fold)
	x.out = out
	if x.folded {
		if !res.ended {
			x.out = x.out[:at]
			return 0
		}
		x.count, x.joined, x.folded = sat(x.count, int64(res.lead)), true, false
		if !res.bridge {
			written := slices.Clone(x.out[at:])
			x.out = x.out[:at]
			x.flush()
			x.out = append(x.out, written...)
		}
	}
	if res.tail >= 0 {
		x.pending, x.count, x.joined = true, int64(res.tail), true
	}
	x.covered = covered
	return n
}

// mark takes the redaction pc: joined to a fragment's union before it, and to the fragment after it.
func (x *again) mark(pc piece) {
	if x.pending {
		x.count, x.joined = sat(x.count, pc.n), true
	} else {
		x.pending, x.count, x.joined, x.as = true, pc.n, false, append(x.as[:0], x.in[pc.start:pc.end]...)
	}
	x.covered, x.folded = 0, false
	if l, ok := x.lefts[x.base+int64(pc.end)]; ok {
		x.covered, x.folded = int(l), true
		x.count, x.joined = sat(x.count, l), true
		return
	}
	x.flush()
}

// flush writes the redaction pending.
func (x *again) flush() {
	if x.joined {
		x.out = append(x.out, Redaction(int(x.count))...)
	} else {
		x.out = append(x.out, x.as...)
	}
	x.pending, x.joined = false, false
}

// sat is a+b, or the most an int64 holds when that is more.
func sat(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}
