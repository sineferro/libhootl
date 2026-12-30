// SPDX-License-Identifier: BSD-3-Clause

// Package validity keeps the reasons why the run of a program is not valid. A test that uses such a program reads them, to know
// whether its result can be trusted.
//
// A reason is a fixed word, such as "cut-short". An event raises it, and the reason holds from then on: it does not go away by
// itself. It ends when an operator accepts the run as it is, or when the program replaces its state by another. An ended reason
// is still told, apart from those that hold.
//
// Events have numbers that only grow, as those of package eventlog do. An operator says up to which event they have read. So an
// operator never accepts a reason that they could not know of.
//
// The program decides which words there are, which event raises which word, and which words an operator may accept.
//
// To save the reasons, write Now and Ended. The numbers are not saved, because they begin anew with each run. To go on from what
// was saved, append an event that says so. Then give the words that still hold to Raise, with the number of that event, and all
// others to AddEnded. A program may let some of the words that held end with their run.
package validity

import (
	"maps"
	"slices"
)

// Reasons are the reasons of one run. The zero value has none. Reasons has no lock: guard it with the lock under which the
// program appends its events.
type Reasons struct {
	now   map[string]uint64 // the newest event that raised each
	ended map[string]bool
}

// Raise has words hold, because of the event with the number seq. If a word holds already, the newer of its events counts. If a
// word has ended, it holds again, and Ended still has it.
func (r *Reasons) Raise(seq uint64, words ...string) {
	if r.now == nil {
		r.now = map[string]uint64{}
	}
	for _, word := range words {
		r.now[word] = max(r.now[word], seq)
	}
}

// End ends those of words that hold and that no event after seq has raised. It returns the words that it ended, sorted, or nil
// if there were none.
func (r *Reasons) End(seq uint64, words ...string) (ended []string) {
	for _, word := range slices.Sorted(slices.Values(words)) {
		if raised, holds := r.now[word]; holds && raised <= seq {
			delete(r.now, word)
			ended = append(ended, word)
		}
	}
	r.AddEnded(ended...)
	return ended
}

// EndAll is End for every word that holds.
func (r *Reasons) EndAll(seq uint64) (ended []string) { return r.End(seq, r.Now()...) }

// AddEnded adds words that ended in an earlier run. It does not end those that hold in this one.
func (r *Reasons) AddEnded(words ...string) {
	if r.ended == nil {
		r.ended = map[string]bool{}
	}
	for _, word := range words {
		r.ended[word] = true
	}
}

// Now returns the words that hold, sorted, or nil if there are none.
func (r *Reasons) Now() []string { return slices.Sorted(maps.Keys(r.now)) }

// Ended returns the words that have ended, sorted, or nil if there are none. A word that was raised again since is in Now too.
func (r *Reasons) Ended() []string { return slices.Sorted(maps.Keys(r.ended)) }
