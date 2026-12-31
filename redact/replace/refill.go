// SPDX-License-Identifier: BSD-3-Clause

package replace

import (
	"errors"
	"slices"
	"strings"
)

// ErrPlace means that something else stands at a place than the value that is said to.
var ErrPlace = errors.New("replace: the text does not hold the value at its place")

// Refill writes other values at places that Text found, in order, and returns the text and the places as they are then. It looks
// for nothing: all that stands beside the places stays as it is, and so does the Form of each, so that writing the first values
// again gives the first text. was and now return the value that a Found.Value is, before and after. What was hidden, whose Value
// is -1, stays hidden. Base64 is encoded again.
//
// A Form knows of escapes only if the value was escaped there. Where the text is JSON, HTML or a URL, and a new value has signs
// that need an escape which the first had not, the caller has to look to it.
//
// To have the places of values without replacing them, give Text a Value that becomes itself. A Form does not keep everything,
// such as letters in mixed case or needless zeros in an address, and what it does not keep is changed: compare the texts.
func Refill(t string, places []Found, was, now func(value int) string) (string, []Found, error) {
	var b strings.Builder
	out := make([]Found, 0, len(places))
	last := 0
	for len(places) > 0 {
		f := places[0]
		start, end := f.Place()
		if start < last || end < start || end > len(t) {
			return "", nil, ErrPlace
		}
		b.WriteString(t[last:start])
		at, n := b.Len(), 1
		switch {
		case f.In == nil && f.Value < 0:
			b.WriteString(t[start:end])
			f.Start, f.End = at, b.Len()
			out = append(out, f)
		case f.In == nil:
			if f.Form.Write(was(f.Value)) != t[start:end] {
				return "", nil, ErrPlace
			}
			text := f.Form.Write(now(f.Value))
			if text == "" {
				return "", nil, ErrValue
			}
			b.WriteString(text)
			f.Start, f.End = at, b.Len()
			out = append(out, f)
		default:
			for n < len(places) && places[n].In != nil && sameStretch(places[n], f) {
				n++
			}
			text, inner, err := refillRun(t[start:end], places[:n], was, now)
			if err != nil {
				return "", nil, err
			}
			b.WriteString(text)
			run := *f.outermost()
			run.Start, run.End = at, b.Len()
			for _, g := range inner {
				g.In = g.In.within(&run)
				out = append(out, g)
			}
		}
		last, places = end, places[n:]
	}
	b.WriteString(t[last:])
	return b.String(), out, nil
}

// refillRun is Refill for the places of one run of base64, which packed is. The places it returns are in the text of the run.
func refillRun(packed string, places []Found, was, now func(int) string) (string, []Found, error) {
	run := *places[0].outermost()
	bare := packed
	for _, e := range slices.Backward(run.Escapes) {
		if undo[e.layer()] == nil {
			return "", nil, ErrPlace
		}
		bare, _ = undone(bare, e.layer(), nil)
	}
	reader := run
	text, ok := reader.read(bare)
	if !ok || run.Write(text) != packed {
		return "", nil, ErrPlace
	}
	inner := make([]Found, len(places))
	for i, f := range places {
		f.In = f.In.without()
		inner[i] = f
	}
	text, inner, err := Refill(text, inner, was, now)
	return run.Write(text), inner, err
}

func (f Found) outermost() *Run {
	r := f.In
	for r.In != nil {
		r = r.In
	}
	return r
}

// without is r, the place of a run, with its outermost run taken off.
func (r *Run) without() *Run {
	if r.In == nil {
		return nil
	}
	out := *r
	out.In = r.In.without()
	return &out
}

func sameStretch(a, b Found) bool {
	s, e := a.Place()
	s2, e2 := b.Place()
	return s == s2 && e == e2
}

// layer is the code by which undone undoes e.
func (e Escape) layer() Code {
	if e.Code == Query {
		return Path
	}
	return e.Code
}
