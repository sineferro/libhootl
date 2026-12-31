// SPDX-License-Identifier: BSD-3-Clause

package replace

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sineferro/libhootl/hwid"
	"github.com/sineferro/libhootl/redact/credential"
	"github.com/sineferro/libhootl/redact/textset"
)

// set finds some of the values of a Replacer. It does not change once it is made.
type set struct {
	from   int // the index of the first of its values among all
	values []Value
	texts  *textset.Set
	spelt  []string         // what texts was made of
	of     []int32          // the value of each of them
	at     map[string]int32 // the text values by their lower case, of which texts finds the plain ones
	only   map[string]int32 // those that are ordinary words
	// numbers are found by their digits, so that one takes the memory of one spelling and not of all. starts has a bit for the
	// first four digits of each, as most digits of a text are of none.
	numbers map[hwid.Digits]int32
	starts  []uint64
	fromMAC bool // one is a MAC address, of which GUIDs may be made
	addrs   map[netip.Addr]int32
	v4, v6  bool
	scrub   credential.Scrub
	common  credential.Common
	secrets string           // the kind of the first secret that is sought, or empty
	sought  bool             // there is one
	became  map[string]int32 // what the values become, as far as that is known
	within  bool             // one is replaced within a longer word
	other   bool             // one has a character that is not printable ASCII
	hidden  map[int32]bool   // the values whose text is a secret, which an earlier one of another kind may have too
}

func newSet(from int, values []Value) *set {
	s := &set{from: from, values: values, at: map[string]int32{}, only: map[string]int32{}, numbers: map[hwid.Digits]int32{},
		starts: make([]uint64, 1<<10), addrs: map[netip.Addr]int32{}, became: map[string]int32{},
		hidden: map[int32]bool{}}
	text := func(t string, k int32) {
		put(s.at, key(t), k)
		s.spelt, s.of = append(s.spelt, t), append(s.of, k)
		s.other = s.other || strings.ContainsFunc(t, func(c rune) bool { return c < ' ' || c > '~' })
	}
	for i := range values {
		v, k := &values[i], int32(i) //nolint:gosec // the values have less than maxValues bytes
		if v.now != "" {
			put(s.became, key(v.now), k)
		}
		switch {
		case v.Text == "":
		case v.sort == asNumber:
			s.number(hwid.Digits(v.Text), k)
		case v.sort == asAddress:
			a, _ := netip.ParseAddr(v.Text)
			put(s.addrs, a.Unmap(), k)
			s.v4, s.v6 = s.v4 || a.Unmap().Is4(), true
		case v.Only:
			put(s.only, key(v.Text), k)
		default:
			text(v.Text, k)
			for _, t := range v.also {
				text(t, k)
			}
			s.within = s.within || v.Within
			if v.sort == asSecret {
				s.secret(v)
				s.hidden[s.at[key(v.Text)]] = true
			}
		}
	}
	s.texts = textset.New(s.spelt, true)
	return s
}

// put has the first of equal values stand.
func put[K comparable](m map[K]int32, k K, v int32) {
	if _, ok := m[k]; !ok {
		m[k] = v
	}
}

func (s *set) number(d hwid.Digits, k int32) {
	if d.Placeholder() {
		return
	}
	put(s.numbers, d, k)
	s.starting(d)
	if len(d) == hwid.MACDigits {
		s.fromMAC = true
		for _, g := range d.GUIDs() {
			s.starting(g)
		}
	}
}

func (s *set) starting(d hwid.Digits) {
	n, _ := strconv.ParseUint(string(d[:4]), 16, 16)
	s.starts[n>>6] |= 1 << (n & 63)
}

func (s *set) secret(v *Value) {
	if !s.sought {
		s.sought, s.secrets = true, v.Kind
	}
	if credential.IsCommon(v.Text) {
		s.common.Add(v.Text)
	} else {
		s.scrub.Add(v.Text)
	}
}

// match is a value found in a reading.
type match struct {
	start, end int
	value      int // its index among all, or -1
	kind       string
	text       string // what stands in its place, without the escapes
	form       Form
	inner      []Found // of base64, what was found in it
	run        *Run    // of base64
	rank       rank
}

// rank says which of two matches of the same place is taken.
type rank uint8

const (
	plain   rank = iota
	spelled      // a secret in another writing
	packed       // text in base64
	raw          // the numbers of bytes
	other        // what Options.Also says
)

// textAt is the match of the value k where a text says found from i on, which is its writing was.
func (s *set) textAt(i int, found, was string, k int32) match {
	v := &s.values[k]
	text, form := v.written(found, was)
	return match{start: i, end: i + len(found), value: s.from + int(k), kind: v.Kind, text: text, form: form}
}

// whole finds the values that stand in t as words.
func (s *set) whole(t string, add func(match)) {
	s.texts.Each(t, !s.within, func(at, n, k int) bool {
		if s.within && !s.values[s.of[k]].Within && (!textset.StartsWord(t, at) || !textset.EndsWord(t, at+n)) {
			return true
		}
		add(s.textAt(at, t[at:at+n], s.spelt[k], s.of[k]))
		return false
	})
	s.eachNumber(t, true, add)
	s.eachAddress(t, true, add)
}

// glued finds the values in t that stand within a longer word, as far as they are not likely to be there by chance.
func (s *set) glued(t string, add func(match)) {
	s.texts.Each(t, false, func(at, n, k int) bool {
		secret, found := s.hidden[s.of[k]], t[at:at+n]
		if secret && len(found) < minGlued && oneKind(found) || !secret && !distinct(found) {
			return true
		}
		add(s.textAt(at, found, s.spelt[k], s.of[k]))
		return false
	})
	s.eachNumber(t, false, add)
	s.eachAddress(t, false, add)
}

const (
	// minGlued is the shortest secret of letters alone or digits alone that is told of within a longer word.
	minGlued = 6
	// minMixed and minDigits are the shortest text of letters and digits, and of digits alone, that is none by chance.
	minMixed, minDigits = 8, 16
)

func oneKind(t string) bool {
	letters := !slices.ContainsFunc([]byte(t), func(c byte) bool { return !alnum(c) || isDigit(c) })
	return letters || strings.Trim(t, "0123456789") == ""
}

// distinct says whether a text is unlikely to stand within a word by chance.
func distinct(t string) bool {
	if strings.Trim(t, "0123456789") == "" {
		return len(t) >= minDigits
	}
	return utf8.RuneCountInString(t) >= minMixed && strings.ContainsAny(t, "0123456789") &&
		strings.ContainsFunc(t, unicode.IsLetter)
}

// known is the value whose digits d are, or are made from.
func (s *set) known(d hwid.Digits) (int32, Derived, bool) {
	if k, ok := s.numbers[d]; ok {
		return k, NotDerived, true
	}
	if !s.fromMAC || len(d) != hwid.GUIDDigits {
		return 0, 0, false
	}
	asIs := d[:6] + d[10:]
	if d[6:10] == middleFFFF {
		k, ok := s.numbers[asIs]
		return k, MiddleFFFF, ok
	}
	guids := asIs.GUIDs()
	for i, g := range guids {
		if k, ok := s.numbers[asIs]; ok && g == d {
			return k, Derived(i + 1), true //nolint:gosec // one of three
		}
	}
	if len(guids) > 1 && d[6:10] == "fffe" {
		if k, ok := s.numbers[guids[1][:6]+d[10:]]; ok {
			return k, EUI64Turned, true
		}
	}
	return 0, 0, false
}

// eachNumber finds the numbers of hardware in t, longest first where several start at a place.
func (s *set) eachNumber(t string, whole bool, add func(match)) {
	if len(s.numbers) == 0 {
		return
	}
	for i := 0; i+hwid.MACDigits <= len(t); i++ {
		if !isHex(t[i]) || !s.may(t[i:]) {
			continue
		}
		starts := !whole || textset.StartsWord(t, i) || afterPrefix(t, i)
		for _, n := range numbersAt(t[i:]) {
			if n == 0 || whole && !textset.EndsWord(t, i+n) || !starts && !inWWN(t, i, n) {
				continue
			}
			found := t[i : i+n]
			d := hwid.Digits(hwid.Hex(strings.TrimPrefix(strings.TrimPrefix(found, "0x"), "0X")))
			k, derived, ok := s.known(d)
			if !ok {
				continue
			}
			f := Form{Notation: notationOf(found), Derived: derived}
			add(match{start: i, end: i + n, value: s.from + int(k), kind: s.values[k].Kind, form: f,
				text: f.Write(s.values[k].now)})
			if found[1]|0x20 == 'x' {
				i += len("0x") // the same digits are not told of again
			}
			break
		}
	}
}

// afterPrefix says whether the digits at i of t follow what Linux begins the name of a network card with.
func afterPrefix(t string, i int) bool {
	at := i - len(hwid.InterfacePrefix)
	return at >= 0 && strings.EqualFold(t[at:i], hwid.InterfacePrefix) && textset.StartsWord(t, at)
}

// inWWN says whether the n digits at i of t are the end of a World Wide Name in one group. One of the first format is four digits
// and a MAC address.
func inWWN(t string, i, n int) bool {
	at := i - (hwid.GUIDDigits - hwid.MACDigits)
	if n != hwid.MACDigits || at < 0 || !allHex(t[at:i+n]) {
		return false
	}
	return textset.StartsWord(t, at) || at > 1 && t[at-2] == '0' && t[at-1]|0x20 == 'x' && textset.StartsWord(t, at-2)
}

// may says whether a number may start as t does, by its first four digits.
func (s *set) may(t string) bool {
	if t[0] == '0' && t[1]|0x20 == 'x' {
		t = t[2:]
	}
	n, digits := 0, 0
	for i := 0; i < len(t) && digits < 4; i++ {
		switch c := t[i]; {
		case isDigit(c):
			n = n<<4 | int(c-'0')
		case isHex(c):
			n = n<<4 | int(c|0x20-'a'+10)
		case strings.IndexByte(":-._", c) >= 0:
			continue
		default:
			return false
		}
		digits++
	}
	return digits == 4 && s.starts[n>>6]&(1<<(n&63)) != 0
}

// numbersAt are the lengths of the numbers that t may start with in any notation, the longest first, and 0 for none.
func numbersAt(t string) [3]int {
	mark := 0
	if t[0] == '0' && t[1]|0x20 == 'x' {
		mark = 2
	}
	group := func(i int) int {
		n := i
		for n < len(t) && n-i < hwid.UUIDDigits && isHex(t[n]) {
			n++
		}
		return n - i
	}
	// groups is where n groups of w digits end, or 0.
	groups := func(w, n int, sep byte) int {
		i := mark
		for k := range n {
			if k > 0 {
				if i >= len(t) || t[i] != sep {
					return 0
				}
				i++
			}
			if group(i) < w {
				return 0
			}
			i += w
		}
		return i
	}
	first := group(mark)
	bare := func(n int) int {
		if first < n {
			return 0
		}
		return mark + n
	}
	out := [3]int{bare(hwid.UUIDDigits), bare(hwid.GUIDDigits), bare(hwid.MACDigits)}
	next := mark + first
	if next >= len(t) || strings.IndexByte(":-._", t[next]) < 0 {
		return out
	}
	sep := t[next]
	switch first {
	case 2:
		return [3]int{groups(2, 16, sep), groups(2, 8, sep), groups(2, 6, sep)}
	case 4:
		return [3]int{groups(4, 4, sep), groups(4, 3, sep)}
	case 6:
		return [3]int{groups(6, 2, sep)}
	case 8:
		return [3]int{uuidAt(t[mark:], sep, mark), groups(8, 2, sep)}
	}
	return out
}

// uuidAt is the end of a UUID in groups that t starts with, mark bytes further, or 0.
func uuidAt(t string, sep byte, mark int) int {
	const size = 36
	if len(t) < size {
		return 0
	}
	for i := range size {
		if edge := i == 8 || i == 13 || i == 18 || i == 23; edge && t[i] != sep || !edge && !isHex(t[i]) {
			return 0
		}
	}
	return mark + size
}

// eachAddress finds the IP addresses in t. One that touches a letter or a digit is told of only if it is of IPv6, as the digits
// of the other may as well be of a version.
func (s *set) eachAddress(t string, whole bool, add func(match)) {
	take := func(i, j int) {
		a, ok := readAddress(t[i:j])
		k, known := s.addrs[a.Unmap()]
		if !ok || !known {
			return
		}
		f := Form{Notation: addressNotation(t[i:j]), Case: caseOf(t[i:j], strings.ToLower(t[i:j]))}
		if a.Is4In6() {
			f.Notation = mapped4
		}
		add(match{start: i, end: j, value: s.from + int(k), kind: s.values[k].Kind, text: f.Write(s.values[k].now), form: f})
	}
	if s.v4 && whole && strings.IndexByte(t, '.') >= 0 {
		eachRun(t, func(c byte) bool { return isDigit(c) || c == '.' }, func(i, j int) {
			i, j = trimmed(t, i, j, ".")
			if textset.StartsWord(t, i) && textset.EndsWord(t, j) && strings.Count(t[i:j], ".") == 3 {
				take(i, j)
			}
		})
	}
	if s.v6 && strings.IndexByte(t, ':') >= 0 {
		eachRun(t, func(c byte) bool { return isHex(c) || c == ':' || c == '.' }, func(i, j int) {
			if strings.Count(t[i:j], ":") < 2 {
				return
			}
			_, j = trimmed(t, i, j, ".")
			if t[i] == ':' && t[i+1] != ':' {
				i++
			}
			if t[j-1] == ':' && t[j-2] != ':' {
				j--
			}
			if apart := textset.StartsWord(t, i) && textset.EndsWord(t, j); apart == whole {
				take(i, j)
			}
		})
	}
}

// eachRun calls f with each run of t of the bytes that in takes.
func eachRun(t string, in func(byte) bool, f func(i, j int)) {
	for i := 0; i < len(t); i++ {
		if !in(t[i]) {
			continue
		}
		j := i
		for j < len(t) && in(t[j]) {
			j++
		}
		f(i, j)
		i = j
	}
}

// trimmed is [i, j) of t without the bytes of cut at its ends.
func trimmed(t string, i, j int, cut string) (int, int) {
	left := strings.TrimLeft(t[i:j], cut)
	return j - len(left), j - len(left) + len(strings.TrimRight(left, cut))
}

// readAddress reads an address in any notation, also one of IPv4 with zeros before its digits.
func readAddress(t string) (netip.Addr, bool) {
	if a, err := netip.ParseAddr(t); err == nil {
		return a, true
	}
	var b [4]byte
	k := 0
	for o := range strings.SplitSeq(t, ".") {
		n, err := strconv.ParseUint(o, 10, 8)
		if err != nil || len(o) > 3 || k == len(b) {
			return netip.Addr{}, false
		}
		b[k] = byte(n)
		k++
	}
	return netip.AddrFrom4(b), k == len(b)
}

// secretsIn finds the secrets in t however they are written there, but for the redactions that t holds already.
func (s *set) secretsIn(t string, add func(match)) {
	if !s.sought {
		return
	}
	at := 0
	for _, m := range append(markers(t), [2]int{len(t), len(t)}) {
		part := t[at:m[0]]
		for _, found := range [][]credential.Span{s.scrub.Find(part), s.common.Find(part)} {
			for _, sp := range found {
				i, text := at+sp.Start, part[sp.Start:sp.End]
				if k, ok := s.at[key(text)]; ok {
					add(s.textAt(i, text, text, k))
				} else {
					add(match{start: i, end: i + len(text), value: -1, kind: s.secrets,
						text: credential.Redaction(len(text)), rank: spelled})
				}
			}
		}
		at = m[1]
	}
}

// markers are where the redactions in t stand.
func markers(t string) [][2]int {
	var out [][2]int
	for at := 0; ; {
		i := strings.Index(t[at:], "<redacted:")
		if i < 0 {
			return out
		}
		i += at
		n := credential.MarkedAt(t[i:])
		if n > 0 {
			out = append(out, [2]int{i, i + n})
		}
		at = i + max(n, 1)
	}
}
