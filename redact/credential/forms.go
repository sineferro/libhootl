// SPDX-License-Identifier: BSD-3-Clause

package credential

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// forms finds texts in every way that they may be written. Each text is a chain of characters, and each character a choice of
// spellings, such as " or &quot; or \" or %22. The spelling is chosen anew at each character, because encoders do so too: they
// leave some characters alone and disagree about which.
//
// A walk follows all choices at once, one byte at a time. So the work for a byte is bounded by the nodes, whatever the input is.
type forms struct {
	texts   []text
	has     map[string]spelling // of texts, each with the most spellings that it was added with
	chars   []int32             // of each text its characters, each as the first of its nodes, and a 0 behind them
	nodes   []node              // the first is unused, as 0 stands for none
	written map[written]int32   // the first node of each character, as texts share them
	first   [256]bool
	starts  [][]int          // by a first byte, the texts that can start with it
	begins  map[string][]int // by as many first bytes as lead says, the same
	may     []uint64         // a bit for each hash of a key of begins, as most places in an input are the start of nothing
	brief   [256]bool        // by a first byte, whether a text may be shorter than lead, so that begins lacks it
	longest int              // the most bytes that any text may be written in
}

// lead is how many bytes choose the texts that are tried at a place that starts with c. With one, hundreds of secrets would be
// hundreds of tries at each place. The start of an escape is one that many secrets share, so there it takes more: &amp; does not
// tell them apart.
func lead(c byte) int {
	if c == '&' || c == '%' || c == '\\' {
		return 6
	}
	return 3
}

type text struct {
	text string
	how  spelling
	at   spot // its start
	wild bool // a second pass matches it through a redaction too
}

// written is a character and how it may be written.
type written struct {
	raw string
	how spelling
}

// spot is a node of a character of a text. The zero spot is the end of a text.
type spot struct{ char, node int32 }

// node is one byte that may stand at a place in a character.
type node struct {
	next int32 // another byte that may stand here, or 0
	then int32 // the first byte that may follow, or 0 at the end of the character
	b    byte
	fold bool // b is a small letter, and its capital may stand here as well
}

// spelling says how the characters of a text may be written.
type spelling uint8

const (
	exact   spelling = iota
	hexed            // hex digits of either case
	symbols          // letters and digits as they are, all others escaped or not
	full             // every character escaped or not
)

// minCore is the shortest stable part of a secret's base64 within a longer encoding that is matched.
const minCore = 8

// secret adds a secret as it is, in hex and in base64.
func (f *forms) secret(s string) {
	f.add(s, full)
	f.add(hex.EncodeToString([]byte(s)), hexed)
	for _, e := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding} {
		f.add(e.EncodeToString([]byte(s)), symbols)
	}
}

// within adds the base64 of s as it stands inside the base64 of a longer text.
func (f *forms) within(s string) {
	for _, e := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		for offset := range 3 {
			if core := cores(e, s, offset); len(core) >= minCore {
				f.add(core, symbols)
			}
		}
	}
}

// cores is the part of the base64 of secret, started offset bytes into a group of three, that no neighbouring byte
// changes.
func cores(e *base64.Encoding, secret string, offset int) string {
	enc := e.EncodeToString(append(make([]byte, offset), secret...))
	from, to := (8*offset+5)/6, 8*(offset+len(secret))/6
	if to <= from {
		return ""
	}
	return enc[from:to]
}

func (f *forms) add(s string, how spelling) {
	if had, ok := f.has[s]; s == "" || ok && had >= how {
		return
	}
	if f.nodes == nil {
		f.chars, f.nodes, f.written = make([]int32, 1), make([]node, 1), map[written]int32{}
		f.starts, f.begins, f.may = make([][]int, 256), map[string][]int{}, make([]uint64, 1<<10)
		f.has = map[string]spelling{}
	}
	at, longest := int32(len(f.chars)), 0 //nolint:gosec // a secret of a gigabyte is none
	for rest := s; rest != ""; {
		_, size := utf8.DecodeRuneInString(rest)
		first, most := f.char(rest[:size], how)
		f.chars, longest, rest = append(f.chars, first), longest+most, rest[size:]
	}
	f.chars = append(f.chars, 0)
	f.has[s] = how
	k := len(f.texts)
	f.texts, f.longest = append(f.texts, text{text: s, how: how, at: f.start(at)}), max(f.longest, longest)
	for c := range 256 {
		for n := f.chars[at]; n != 0; n = f.nodes[n].next {
			if f.nodes[n].is(byte(c)) {
				f.first[c], f.starts[c] = true, append(f.starts[c], k)
				break
			}
		}
	}
	f.begin(k, f.start(at), nil)
}

// char returns the first node of the character raw, and the most bytes that it may be written in.
func (f *forms) char(raw string, how spelling) (first int32, most int) {
	r, _ := utf8.DecodeRuneInString(raw)
	plain, most := isLetter(r) || r >= '0' && r <= '9', len(raw)
	var ways []string
	if how == full || how == symbols && !plain {
		ways = escapes(r, raw, plain)
	}
	for _, w := range ways {
		most = max(most, len(w))
	}
	first, ok := f.written[written{raw, how}]
	if !ok {
		first = f.word(0, raw, how == hexed)
		for _, w := range ways {
			first = f.word(first, w, true)
		}
		f.written[written{strings.Clone(raw), how}] = first
	}
	return first, most
}

// start is the place at the start of a character.
func (f *forms) start(char int32) spot { return spot{char, f.chars[char]} }

// after is the place behind the node n, which stands at p.
func (f *forms) after(p spot, n node) spot {
	switch {
	case n.then != 0:
		return spot{p.char, n.then}
	case f.chars[p.char+1] == 0:
		return spot{}
	}
	return f.start(p.char + 1)
}

// begin adds text k to begins under all that it may start with: the bytes so far, and then what the place at leads to.
func (f *forms) begin(k int, at spot, so []byte) {
	if len(so) > 0 && len(so) == lead(so[0]) {
		if ks := f.begins[string(so)]; len(ks) == 0 || ks[len(ks)-1] != k {
			f.begins[string(so)] = append(ks, k)
			h := hash(so)
			f.may[h>>6] |= 1 << (h & 63)
		}
		return
	}
	if at == (spot{}) {
		f.brief[so[0]] = true
		return
	}
	for n := (node{next: at.node}); n.next != 0; {
		n = f.nodes[n.next]
		f.begin(k, f.after(at, n), append(so, n.b))
		if n.fold {
			f.begin(k, f.after(at, n), append(so, n.b&^0x20))
		}
	}
}

func hash(b []byte) uint16 {
	h := uint32(0)
	for _, c := range b {
		h = (h ^ uint32(c)) * 0x01000193
	}
	return uint16((h ^ h>>16) & 0xffff)
}

// startAt are the texts that may start at b[i]. With cut they may run past the end of b, near which the bytes do not tell them
// apart.
func (f *forms) startAt(b []byte, i int, cut bool) []int {
	n := lead(b[i])
	switch {
	case !f.first[b[i]]:
		return nil
	case f.brief[b[i]] || cut && i+n > len(b):
		return f.starts[b[i]]
	case i+n > len(b):
		return nil
	}
	if h := hash(b[i : i+n]); f.may[h>>6]&(1<<(h&63)) == 0 {
		return nil
	}
	return f.begins[string(b[i:i+n])]
}

// word adds w to the bytes that may stand where head is the first. It returns the first, which is new only if head was 0.
func (f *forms) word(head int32, w string, fold bool) int32 {
	n := node{b: w[0]}
	if n.fold = fold && isLetter(rune(n.b)); n.fold {
		n.b |= 0x20
	}
	last := int32(0)
	for k := head; k != 0; k = f.nodes[k].next {
		last = k
		if o := f.nodes[k]; o.b == n.b && o.fold == n.fold && (o.then == 0) == (len(w) == 1) {
			if len(w) > 1 {
				f.word(o.then, w[1:], fold)
			}
			return head
		}
	}
	if len(w) > 1 {
		n.then = f.word(0, w[1:], fold)
	}
	k := int32(len(f.nodes)) //nolint:gosec // there are not that many characters
	if f.nodes = append(f.nodes, n); last == 0 {
		return k
	}
	f.nodes[last].next = k
	return head
}

func (n node) is(c byte) bool { return n.b == c || n.fold && n.b == c|0x20 }

// maxWritten is the most bytes that a character is written in, for each of its own.
const maxWritten = 14

// escapes are the ways to write r, which stands as raw in its text, other than raw: escaped once, and escaped twice. A letter or
// digit is plain: only a JSON writer that escapes everything escapes it, and nobody does that twice.
func escapes(r rune, raw string, plain bool) []string {
	units := func(format string) string {
		var b strings.Builder
		for _, u := range utf16.Encode([]rune{r}) {
			fmt.Fprintf(&b, format, u)
		}
		return b.String()
	}
	out := []string{units(`\u%04x`)}
	if plain {
		return out
	}
	out = append(out, units(`%%u%04x`))
	for _, format := range []string{`\u%04x`, `\u{%x}`, `\U%08x`, "&#%d;", "&#%03d;", "&#x%x;", "&#x%02x;", "&#x%04x;"} {
		out = append(out, fmt.Sprintf(format, r))
	}
	for _, format := range []string{"%%%02x", `\x%02x`, `\%03o`, `\u%04x`} {
		var b strings.Builder
		for i := range len(raw) {
			fmt.Fprintf(&b, format, raw[i])
		}
		out = append(out, b.String())
	}
	if r < 0x20 { // as Lua writes it
		out = append(out, fmt.Sprintf(`\%d`, r), fmt.Sprintf(`\%03d`, r))
	}
	switch {
	case r < 0x80:
		out = append(out, `\`+raw)
	case raw != string(r): // a byte that is not UTF-8, which many writers replace
		out = append(out, string(r))
	case r < 0x100: // in Latin-1, as JavaScript's escape and Python's ascii write it
		out = append(out, fmt.Sprintf("%%%02x", r), fmt.Sprintf(`\x%02x`, r))
	}
	if r >= 0xa0 && r < 0x100 {
		out = append(out, "&"+latin1[r-0xa0]+";")
	}
	out = append(out, more[r]...)
	for _, w := range out[:len(out):len(out)] {
		for _, again := range outer {
			out = append(out, again(w))
		}
	}
	if r == '\'' {
		out = append(out, `'\''`, `'"'"'`) // as in a shell, too long to escape again
		out = append(out, `\\\'`, `\'\'`)  // escaped again as in JavaScript, as only it escapes this one
	}
	return out
}

// more are the escapes that only one character has.
var more = map[rune][]string{
	'\a': {`\a`}, '\b': {`\b`}, '\t': {`\t`}, '\n': {`\n`}, '\v': {`\v`}, '\f': {`\f`}, '\r': {`\r`},
	' ': {"+"}, '&': {"&amp;"}, '<': {"&lt;"}, '>': {"&gt;"},
	'"':      {"&quot;", `""`}, // doubled as in CSV
	'\u20ac': {"&euro;"},
	'\'':     {"&apos;", "''"}, // doubled as in YAML and SQL
}

// latin1 are the names that HTML has for the characters from U+00A0 to U+00FF.
var latin1 = strings.Fields(`nbsp iexcl cent pound curren yen brvbar sect uml copy ordf laquo not shy reg macr
	deg plusmn sup2 sup3 acute micro para middot cedil sup1 ordm raquo frac14 frac12 frac34 iquest
	Agrave Aacute Acirc Atilde Auml Aring AElig Ccedil Egrave Eacute Ecirc Euml Igrave Iacute Icirc Iuml
	ETH Ntilde Ograve Oacute Ocirc Otilde Ouml times Oslash Ugrave Uacute Ucirc Uuml Yacute THORN szlig
	agrave aacute acirc atilde auml aring aelig ccedil egrave eacute ecirc euml igrave iacute icirc iuml
	eth ntilde ograve oacute ocirc otilde ouml divide oslash ugrave uacute ucirc uuml yacute thorn yuml`)

// outer are the encoders that escape an escape: those of JSON, of HTML and of a URL.
var outer = []func(string) string{
	strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace,
	strings.NewReplacer(`\`, `\\`, `"`, `\"`, "/", `\/`).Replace,
	strings.NewReplacer(`\`, `\\`, `"`, `\"`, "&", `\u0026`).Replace,
	strings.NewReplacer(`\`, `\\`, `"`, `\u0022`, "&", `\u0026`, "'", `\u0027`, "+", `\u002b`).Replace,
	strings.NewReplacer("&", "&amp;", `"`, "&quot;", "'", "&#39;").Replace,
	strings.NewReplacer("&", "&amp;", `"`, "&#34;", "'", "&#x27;").Replace,
	url.QueryEscape,
	url.PathEscape,
}

// walk is where in the texts of a forms the input may be.
type walk struct {
	f     *forms
	now   []reach // in the order in which they started
	was   []reach
	index map[spot]int // where in now a place is, if it is there
	steps int          // the nodes looked at, which no test was told of yet
	ended int          // the first start of the texts that the last byte ended, or -1
}

// reach is a place where the next byte may be, and where the text started that leads there.
type reach struct {
	at    spot
	start int
}

// pass moves w past the byte c, or past one of any value.
func (w *walk) pass(c byte, any bool) {
	w.now, w.was, w.ended = w.was[:0], w.now, -1
	for _, r := range w.was {
		w.follow(r, c, any)
	}
}

// follow adds what may come after c, or after a byte of any value, which stands at r.
func (w *walk) follow(r reach, c byte, any bool) {
	for k := r.at.node; k != 0; w.steps++ {
		n := w.f.nodes[k]
		k = n.next
		if !any && !n.is(c) {
			continue
		}
		if at := w.f.after(r.at, n); at != (spot{}) {
			w.add(reach{at, r.start})
		} else if w.ended < 0 { // those after the first started no earlier
			w.ended = r.start
		}
	}
}

// tell tells a test of the steps.
func (w *walk) tell() {
	read(w.steps)
	w.steps = 0
}

// add adds r to now, unless its place is there already. That one started no later, so it is the one to keep.
func (w *walk) add(r reach) {
	const few = 8 // up to here a search is quicker than the index
	at := len(w.now)
	if at <= few {
		for k := range w.now {
			if w.now[k].at == r.at {
				at = k
				break
			}
		}
	} else if k, ok := w.index[r.at]; ok && k < len(w.now) && w.now[k].at == r.at {
		at = k
	}
	if at < len(w.now) {
		return
	}
	w.now = append(w.now, r)
	switch {
	case len(w.now) <= few:
		return
	case len(w.now) == few+1:
		if w.index == nil {
			w.index = map[spot]int{}
		}
		for k, o := range w.now {
			w.index[o.at] = k
		}
	}
	w.index[r.at] = at
}

// reset forgets where the input was. f may have more texts since.
func (w *walk) reset(f *forms) { w.f, w.now, w.ended = f, w.now[:0], -1 }

// span is a part of the input.
type span struct{ start, end int }

// join adds u to us, which are apart and in order, and makes one of those that overlap. u ends no earlier than any of us.
func join(us []span, u span) []span {
	for len(us) > 0 && us[len(us)-1].end > u.start {
		u.start = min(u.start, us[len(us)-1].start)
		us = us[:len(us)-1]
	}
	return append(us, u)
}

// find joins to us the texts in b that start before limit and end in b. from says where a text may start first. With cut, w is
// left at the end of b with all texts that may run past it.
func (f *forms) find(us []span, b []byte, limit int, from map[int]int, w *walk, cut bool) []span {
	w.reset(f)
	for i := 0; i < len(b); i++ {
		if len(w.now) == 0 {
			for i < limit && !f.first[b[i]] {
				i++
			}
			if i >= limit {
				break
			}
		}
		w.pass(b[i], false)
		if i < limit {
			for _, k := range f.startAt(b, i, cut) {
				if i >= from[k] {
					w.follow(reach{f.texts[k].at, i}, b[i], false)
				}
			}
		}
		if w.ended >= 0 {
			us = join(us, span{w.ended, i + 1})
		}
	}
	read(len(b))
	w.tell()
	return us
}

// at returns the lengths, the shortest first, of the texts that b starts with, and whether b could be the start of a longer one.
func (f *forms) at(b []byte, w *walk) (ends []int, more bool) {
	defer w.tell()
	w.reset(f)
	if len(b) == 0 {
		return nil, false
	}
	for _, k := range f.startAt(b, 0, true) {
		w.follow(reach{f.texts[k].at, 0}, b[0], false)
	}
	for i := 1; ; i++ {
		if w.ended >= 0 {
			ends = append(ends, i)
		}
		if i == len(b) || len(w.now) == 0 {
			return ends, len(w.now) > 0
		}
		w.pass(b[i], false)
	}
}

// depths are the places that lead on from the start of text k, each with the fewest bytes that lead to it.
func (f *forms) depths(k int) []reach {
	out, seen := []reach{{at: f.texts[k].at}}, map[spot]bool{{}: true, f.texts[k].at: true}
	for i := 0; i < len(out); i++ {
		for n := (node{next: out[i].at.node}); n.next != 0; {
			n = f.nodes[n.next]
			if then := f.after(out[i].at, n); !seen[then] {
				seen[then] = true
				out = append(out, reach{then, out[i].start + 1})
			}
		}
	}
	return out[1:]
}
