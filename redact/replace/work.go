// SPDX-License-Identifier: BSD-3-Clause

package replace

import (
	"cmp"
	"slices"
	"strings"

	"github.com/sineferro/libhootl/redact/credential"
	"github.com/sineferro/libhootl/redact/textpair"
	"github.com/sineferro/libhootl/redact/textset"
	"github.com/sineferro/libhootl/redact/texturl"
)

// work is one text on its way.
type work struct {
	r       *Replacer
	text    string
	depth   int    // how much base64 the text is in
	done    []item // what was written so far, in order
	learned []Value
	knows   map[string]bool // the texts of learned
	// lastIn and last are the text that was searched last and its matches: a text is read again when nothing changed.
	lastIn   string
	last     []match
	lastLeft []Found // what is left in the base64 of lastIn
}

// item is a stretch of the text that was written, and what was found there, each place counted from its start.
type item struct {
	start, end int
	found      []Found
}

// edit is a stretch of the text and what to write there.
type edit struct {
	start, end int
	text       string
	found      []Found
}

// write makes the edits, which are in order and apart. What was written before within one goes with it.
func (w *work) write(edits []edit) {
	if len(edits) == 0 {
		return
	}
	var b strings.Builder
	var done []item
	last, k := 0, 0
	carry := func(upto int) {
		for ; k < len(w.done) && w.done[k].end <= upto; k++ {
			if it := w.done[k]; it.start >= last {
				d := b.Len() - last
				done = append(done, item{it.start + d, it.end + d, it.found})
			}
		}
		b.WriteString(w.text[last:upto])
	}
	for _, e := range edits {
		carry(e.start)
		done = append(done, item{b.Len(), b.Len() + len(e.text), e.found})
		b.WriteString(e.text)
		last = e.end
	}
	carry(len(w.text))
	w.text, w.done = b.String(), done
}

// blocked says whether [i, j) of the text meets something written that it does not hold whole as a redaction, which it may: a
// value can have a login in it that was hidden first.
func (w *work) blocked(i, j int) bool {
	k, _ := slices.BinarySearchFunc(w.done, i, func(it item, at int) int { return cmp.Compare(it.end, at+1) })
	for ; k < len(w.done) && w.done[k].start < j; k++ {
		if it := w.done[k]; it.start < i || it.end > j || credential.MarkedAt(w.text[it.start:]) == 0 {
			return true
		}
	}
	return false
}

// logins hides what the URLs of the text confirm to be secret.
func (w *work) logins() {
	var edits []edit
	var secrets []match // those that a login before has not passed yet
	reach, searched := 0, false
	take := func(start, end int, kind, now string) {
		if start < reach {
			return
		}
		if now == "" {
			if !searched {
				secrets, searched = w.secrets(), true
			}
			for len(secrets) > 0 && secrets[0].start < reach {
				secrets = secrets[1:]
			}
			start, end = over(secrets, start, end)
			now = credential.Redaction(end - start)
		}
		reach = end
		edits = append(edits, edit{start, end, now, []Found{{End: len(now), Value: -1, Kind: kind}}})
	}
	if w.r.o.Logins != nil {
		for _, m := range w.r.o.Logins(w.text) {
			take(m.Start, m.End, m.Kind, m.Now)
		}
	} else if strings.ContainsAny(w.text, "/@%") {
		for p := range texturl.In(w.text) {
			switch p.Kind {
			case texturl.User, texturl.Password, texturl.Value, texturl.Unclear:
				v := p.Value(w.text)
				if credential.Marked(v) {
					continue
				}
				if p.Kind == texturl.Unclear {
					take(p.Start, p.End, KindLogin, "")
					continue
				}
				take(p.Start, p.End, KindLogin, credential.Redaction(len(v)))
				if p.Kind == texturl.Password && w.r.indexOf(v) < 0 {
					w.learn(Secret(KindLogin, v))
				}
			}
		}
	}
	w.write(edits)
}

func (w *work) learn(v Value) {
	if w.knows[v.Text] {
		return
	}
	if w.knows == nil {
		w.knows = map[string]bool{}
	}
	w.knows[v.Text] = true
	w.learned = append(w.learned, v)
}

// secrets are where the secrets stand in the text, in order.
func (w *work) secrets() []match {
	var all []match
	for _, s := range w.r.sets {
		s.secretsIn(w.text, func(m match) { all = append(all, m) })
	}
	slices.SortFunc(all, func(a, b match) int { return cmp.Or(a.start-b.start, a.end-b.end) })
	return all
}

// over is [start, end) grown over the secrets that stand partly in it. What looks like a login may be the half of a secret with
// an @ in it, and nothing would find the other half alone.
func over(secrets []match, start, end int) (int, int) {
	for _, m := range secrets {
		if m.start >= end {
			break
		}
		if m.end > start {
			start, end = min(start, m.start), max(end, m.end)
		}
	}
	return start, end
}

// The kinds of what is hidden and is no Value of the caller's.
const (
	KindLogin = "login" // by its place in a URL
	KindRaw   = "raw"   // the numbers of bytes that hold a value
	KindKey   = "private-key"
)

// indexOf is the index of the value that text is, but for a number or an address, or -1.
func (r *Replacer) indexOf(text string) int {
	for _, s := range r.sets {
		if k, ok := s.at[key(text)]; ok {
			return s.from + int(k)
		}
		if k, ok := s.only[key(text)]; ok {
			return s.from + int(k)
		}
	}
	return -1
}

// pass replaces what is found in each reading of the text, the one with the most escapes undone first, and says whether anything
// was.
func (w *work) pass() bool {
	changed := false
	views := readings(w.text)
	for depth := len(views) - 1; depth >= 0; depth-- {
		if depth >= len(views) {
			continue
		}
		if edits := w.edits(views[depth]); len(edits) > 0 {
			w.write(edits)
			changed, views = true, readings(w.text)
		}
	}
	return changed
}

// edits are what is to be written for the matches in v. Matches that overlap are written one after the other in one place.
func (w *work) edits(v *reading) []edit {
	all := w.matches(v.text)
	if len(all) == 0 {
		return nil
	}
	keep := w.keep(v.text)
	var out []edit
	for i := 0; i < len(all); {
		n, end := 1, all[i].end // a run of matches, each beginning in the one before and ending behind it
		for i+n < len(all) && all[i+n].start < end {
			end = all[i+n].end
			n++
		}
		run := all[i : i+n]
		i += n
		start, end, _ := v.place(run[0].start, end)
		if slices.ContainsFunc(run, keep) || w.blocked(start, end) {
			continue
		}
		e := edit{start: start, end: end}
		for _, m := range run {
			_, _, m.form.Escapes = v.place(m.start, m.end)
			text := m.text
			for _, x := range m.form.Escapes {
				text = x.write(text)
			}
			e.found = append(e.found, m.found(len(e.text), len(e.text)+len(text))...)
			e.text += text
		}
		out = append(out, e)
	}
	return out
}

// found is what m tells once it is written at [start, end).
func (m *match) found(start, end int) []Found {
	if m.run == nil {
		return []Found{{Start: start, End: end, Value: m.value, Kind: m.kind, Form: m.form}}
	}
	run := *m.run
	run.Start, run.End, run.Escapes = start, end, m.form.Escapes
	out := make([]Found, len(m.inner))
	for i, f := range m.inner {
		f.In = f.In.within(&run)
		out[i] = f
	}
	return out
}

func (w *work) keep(text string) func(match) bool {
	if w.r.o.Keep == nil {
		return func(match) bool { return false }
	}
	keep := w.r.o.Keep(text)
	return func(m match) bool {
		return keep(Found{Start: m.start, End: m.end, Value: m.value, Kind: m.kind, Form: m.form})
	}
}

// matches are what stands in t, in order, but for what is inside another.
func (w *work) matches(t string) []match {
	if t == w.lastIn {
		return w.last
	}
	var all []match
	add := func(m match) { all = append(all, m) }
	for _, s := range w.r.sets {
		s.whole(t, add)
		s.secretsIn(t, add)
	}
	if w.r.o.Also != nil {
		for _, m := range w.r.o.Also(t) {
			all = append(all, match{start: m.Start, end: m.End, value: -1, kind: m.Kind, rank: other,
				text: cmp.Or(m.Now, credential.Redaction(m.End-m.Start))})
		}
	}
	inBase64, left, read := w.packed(t)
	all = append(all, inBase64...)
	all = append(all, w.r.rawIn(t, read)...)
	slices.SortStableFunc(all, func(a, b match) int {
		return cmp.Or(a.start-b.start, b.end-a.end, cmp.Compare(a.rank, b.rank), a.value-b.value)
	})
	out, reach := all[:0], 0
	for _, m := range all {
		if m.end > reach {
			out, reach = append(out, m), m.end
		}
	}
	w.lastIn, w.last, w.lastLeft = t, out, left
	return out
}

// glued are the values that stand within longer words of t.
func (w *work) glued(t string) []match {
	var all []match
	for _, s := range w.r.sets {
		s.glued(t, func(m match) { all = append(all, m) })
	}
	return all
}

// passwords are what the names of passwords hold.
var passwords = []string{"pass", "pwd", "secret", "token", "community", "credential", "authorization", "psk", "key"}

// confirmed hides the ordinary words that stand beside the name of a password, in each reading of the text.
func (w *work) confirmed() {
	if !w.r.anyOnly() {
		return
	}
	views := readings(w.text)
	for depth := len(views) - 1; depth >= 0; depth-- {
		if depth >= len(views) {
			continue
		}
		if edits := w.confirmedIn(views[depth]); len(edits) > 0 {
			w.write(edits)
			views = readings(w.text)
		}
	}
}

func (w *work) confirmedIn(v *reading) []edit {
	var edits []edit
	reach := 0
	pairs := append(textpair.Commands(v.text), textpair.In(v.text, passwords,
		func(name string) bool { return credential.Named(credential.Member, name) },
		func(textpair.Pair) bool { return true })...)
	slices.SortStableFunc(pairs, func(a, b textpair.Pair) int { return a.Start - b.Start })
	for _, p := range pairs {
		start := p.Start + max(strings.Index(v.text[p.Start:p.End], p.First), 0)
		end := start + len(p.First)
		value, kind, ok := w.r.onlyAt(p.First)
		if !ok || end > p.End {
			continue
		}
		start, end, escapes := v.place(start, end)
		if start < reach || w.blocked(start, end) {
			continue
		}
		text := credential.Redaction(len(p.First))
		for _, x := range escapes {
			text = x.write(text)
		}
		edits = append(edits, edit{start, end, text,
			[]Found{{End: len(text), Value: value, Kind: kind, Form: Form{Escapes: escapes}}}})
		reach = end
	}
	return edits
}

func (r *Replacer) anyOnly() bool {
	return slices.ContainsFunc(r.sets, func(s *set) bool { return len(s.only) > 0 })
}

// onlyAt is the value that text is, if that is an ordinary word.
func (r *Replacer) onlyAt(text string) (value int, kind string, ok bool) {
	for _, s := range r.sets {
		if k, ok := s.only[key(text)]; ok {
			return s.from + int(k), s.values[k].Kind, true
		}
	}
	return 0, "", false
}

// keys hides the private keys: last, so that one that is a secret of the caller's goes as its whole value.
func (w *work) keys() {
	var edits []edit
	for _, sp := range credential.PrivateKeys(w.text) {
		text := credential.Redaction(sp.End - sp.Start)
		edits = append(edits, edit{sp.Start, sp.End, text, []Found{{End: len(text), Value: -1, Kind: KindKey}}})
	}
	w.write(edits)
}

func (w *work) replaced() []Found {
	var out []Found
	for _, it := range w.done {
		for _, f := range it.found {
			out = append(out, f.Moved(it.start))
		}
	}
	return out
}

// placed is f, which is in base64 in v, with that at its place in the text as it is.
func (f Found) placed(v *reading) Found {
	outer := f.outermost()
	start, end, escapes := v.place(outer.Start, outer.End)
	run := *outer
	run.Start, run.End, run.Escapes = start, end, escapes
	if f.In == outer {
		f.In = &run
	} else {
		in := *f.In // base64 is read two deep
		in.In = &run
		f.In = &in
	}
	return f
}

// left are the values that the text holds still.
func (w *work) left() []Found {
	var out []Found
	add := func(v *reading, m match, why Why) {
		start, end, escapes := v.place(m.start, m.end)
		if !w.blocked(start, end) {
			m.form.Escapes = escapes
			out = append(out, Found{Start: start, End: end, Value: m.value, Kind: m.kind, Form: m.form, Why: why})
		}
	}
	for _, v := range readings(w.text) {
		for _, m := range w.matches(v.text) {
			add(v, m, Kept)
		}
		for _, f := range w.lastLeft {
			out = append(out, f.placed(v))
		}
		for _, m := range w.glued(v.text) {
			add(v, m, Glued)
		}
		for _, m := range w.words(v.text) {
			add(v, m, Word)
		}
	}
	return inOrder(out)
}

// words are the ordinary words in t that are values.
func (w *work) words(t string) []match {
	if !w.r.anyOnly() {
		return nil
	}
	var out []match
	eachRun(t, func(c byte) bool { return alnum(c) || c >= 0x80 }, func(i, j int) {
		if value, kind, ok := w.r.onlyAt(t[i:j]); ok && textset.StartsWord(t, i) && textset.EndsWord(t, j) {
			out = append(out, match{start: i, end: j, value: value, kind: kind})
		}
	})
	return out
}

// isWritten says whether all of the text was written as one, as where a string is a value: then there is nothing more to find.
// What stands in base64 is read again, for what is left in it.
func (w *work) isWritten() bool {
	return len(w.done) == 1 && w.done[0].start == 0 && w.done[0].end == len(w.text) &&
		!slices.ContainsFunc(w.done[0].found, func(f Found) bool { return f.In != nil })
}

// inOrder is found by its places, each value once at each. Of those at one place, the first reason stands, and one that lies
// within another is told with that.
func inOrder(found []Found) []Found {
	slices.SortStableFunc(found, func(a, b Found) int {
		return cmp.Or(a.Start-b.Start, b.End-a.End, a.Value-b.Value, cmp.Compare(a.Why, b.Why))
	})
	out := found[:0]
	var last Found // the last in the text itself, not in base64
	for _, f := range found {
		if n := len(out); n > 0 && out[n-1].Start == f.Start && out[n-1].End == f.End && out[n-1].Value == f.Value {
			continue
		}
		if f.In == nil {
			if f.End <= last.End && (f.Start != last.Start || f.End != last.End) {
				continue
			}
			last = f
		}
		out = append(out, f)
	}
	return out
}
