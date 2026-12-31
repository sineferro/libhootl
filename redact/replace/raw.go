// SPDX-License-Identifier: BSD-3-Clause

package replace

import (
	"encoding/base64"
	"encoding/hex"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/sineferro/libhootl/hwid"
	"github.com/sineferro/libhootl/redact/credential"
	"github.com/sineferro/libhootl/redact/textset"
)

const (
	// minBytes is the fewest bytes, each written as a number, that are read as a text.
	minBytes = 4
	// longestRaw is the bytes of a UUID and of an address of IPv6.
	longestRaw = 16
	// maxColumn is the most characters of a dump's column of text, with the signs around it.
	maxColumn = 18
	// minCoded is the shortest run on one line that is read as the base64 or the hex of bytes: most words are shorter, and few
	// values fit in less.
	minCoded = 12
	// A smaller number is too common for an address to be told by it: 10 0 0 1 are four counts as well.
	tellingByte, tellingBytes = 10, 3
)

// Holds says whether b, the bytes that numbers of a text stand for, has a value in it: as text, in one byte a character or in
// two, or as the bytes of an IP address, a MAC address or a UUID.
func (r *Replacer) Holds(b []byte) bool {
	if r.spells(string(b)) || r.quad(b) {
		return true
	}
	for i := range b {
		if r.rawEnd(b[:i+1]) > 0 {
			return true
		}
	}
	return false
}

// rawEnd is how many bytes the number or address has that b ends in, or 0.
func (r *Replacer) rawEnd(b []byte) int {
	for _, n := range [...]int{hwid.MACDigits / 2, hwid.GUIDDigits / 2, longestRaw} {
		if len(b) >= n && r.rawNumber(b[len(b)-n:]) {
			return n
		}
	}
	return 0
}

func (r *Replacer) rawNumber(b []byte) bool {
	if r.numberOf(b) {
		return true
	}
	if len(b) != longestRaw {
		return false
	}
	if a := netip.AddrFrom16([longestRaw]byte(b)); r.address(a) && !a.Is4In6() {
		return telling(b)
	}
	// SMBIOS writes the first three fields with their last byte first, and IPMI all of it.
	mixed := slices.Clone(b)
	slices.Reverse(mixed[:4])
	slices.Reverse(mixed[4:6])
	slices.Reverse(mixed[6:8])
	if r.numberOf(mixed) {
		return true
	}
	mixed = slices.Clone(b)
	slices.Reverse(mixed)
	return r.numberOf(mixed)
}

func (r *Replacer) numberOf(b []byte) bool {
	var digits string
	for _, s := range r.sets {
		if len(s.numbers) == 0 {
			continue
		}
		if first := int(b[0])<<8 | int(b[1]); s.starts[first>>6]&(1<<(first&63)) == 0 {
			continue
		}
		if digits == "" {
			digits = hex.EncodeToString(b)
		}
		if _, ok := s.numbers[hwid.Digits(digits)]; ok {
			return telling(b)
		}
	}
	return false
}

// telling says whether bytes are of three kinds or more: fewer are as likely a table of flags.
func telling(b []byte) bool { return len(slices.Compact(slices.Sorted(slices.Values(b)))) > 2 }

func (r *Replacer) address(a netip.Addr) bool {
	return slices.ContainsFunc(r.sets, func(s *set) bool { _, ok := s.addrs[a]; return ok })
}

// quad says whether b is an address of IPv4 alone, or after one byte, as in an answer of IPMI after its completion code. Among
// more bytes four are too few to tell one.
func (r *Replacer) quad(b []byte) bool {
	if len(b) != 4 && len(b) != 5 {
		return false
	}
	b = b[len(b)-4:]
	large := 0
	for _, c := range b {
		if c >= tellingByte {
			large++
		}
	}
	return large >= tellingBytes && r.address(netip.AddrFrom4([4]byte(b)))
}

// spells says whether the bytes b hold a value as text, in one byte a character or in two.
func (r *Replacer) spells(b string) bool {
	if len(r.held(b)) > 0 {
		return true
	}
	if strings.Count(b, "\x00") < max(len(b)/4, 1) {
		return false
	}
	var narrow []byte
	for i := 0; i < len(b); i++ {
		if narrow = append(narrow, b[i]); b[i] != 0 && i+1 < len(b) && b[i+1] == 0 {
			i++
		}
	}
	return len(r.held(string(narrow))) > 0
}

// held are the values of four characters or more in t, some bytes read as text: those that no letter or digit touches, and those
// that are unlikely to stand there by chance.
func (r *Replacer) held(t string) []match {
	var out []match
	plain := printable(t)
	for _, s := range r.sets {
		if !plain && !s.other {
			continue
		}
		add := func(m match) {
			if m.end-m.start >= minBytes {
				out = append(out, m)
			}
		}
		s.whole(t, add)
		s.glued(t, add)
	}
	return out
}

// printable says whether t has as many printable characters of ASCII in a row as the shortest value: most bytes that are read by
// guess have not.
func printable(t string) bool {
	n := 0
	for i := range len(t) {
		if n++; t[i] < ' ' || t[i] > '~' {
			n = 0
		} else if n == minBytes {
			return true
		}
	}
	return false
}

// rawIn are the runs of t that spell the bytes of a value: in hex, in decimal, or in base64, also with line breaks in it. Each
// is hidden whole, as what is left of one would tell of the rest. The base64 of a text, which read has the places of, is none.
func (r *Replacer) rawIn(t string, read [][2]int) []match {
	if len(t) < 2*minBytes || r.values == 0 {
		return nil
	}
	var out []match
	for _, sp := range slices.Concat(r.numberRuns(t), r.codedRuns(t, read)) {
		out = append(out, match{start: sp[0], end: sp[1], value: -1, kind: KindRaw,
			text: credential.Redaction(sp[1] - sp[0]), rank: raw})
	}
	return out
}

// Bytes are the runs of numbers in t, in hex or in decimal, that are the bytes of a value.
func (r *Replacer) Bytes(t string) [][2]int { return r.numberRuns(t) }

// numberRun is a run of numbers in one notation, and the bytes that it gives.
type numberRun struct {
	at, end int
	bytes   []byte
	places  [longestRaw]int // where the last bytes are written
	raw     bool            // it holds the bytes of an address or a number
}

// push adds to n the bytes b of the number that t has at at, each written in width characters from digits on.
func (r *Replacer) push(n *numberRun, t string, at, digits, end, width int, b ...byte) {
	if len(n.bytes) == 0 {
		n.at, n.raw = at, false
	}
	n.end = end
	for i, c := range b {
		from := digits + i*width
		if i == 0 {
			from = at
		}
		n.places[len(n.bytes)%longestRaw] = from
		n.bytes = append(n.bytes, c)
		if !n.raw {
			size := r.rawEnd(n.bytes)
			n.raw = size > 0 && !r.written(t, n.places[(len(n.bytes)-size)%longestRaw], digits+i*width+width)
		}
	}
}

// written says whether a number that t spells by its bytes at [i, j) is written there as its text, which has rules of its own.
func (r *Replacer) written(t string, i, j int) bool {
	if sizes := numbersAt(t[i:]); hwid.ReadAny(t[i:j]) != "" || slices.Contains(sizes[:], j-i) {
		return true
	}
	if _, err := netip.ParseAddr(t[i:j]); err == nil {
		return true
	}
	return allAlnum(t[i:j]) && textset.StartsWord(t, i) && textset.EndsWord(t, j)
}

func allAlnum(t string) bool {
	return strings.IndexFunc(t, func(c rune) bool { return !textset.InWord(c) }) < 0
}

// numberRuns reads t once, for both notations, as a number such as 52 is of either.
func (r *Replacer) numberRuns(t string) [][2]int {
	var out [][2]int
	var asHex, asDecimal numberRun
	flush := func(n *numberRun, upto int) {
		if len(n.bytes) >= minBytes && (n.raw || r.spells(string(n.bytes)) ||
			r.quad(n.bytes) && !strings.Contains(t[n.at:n.end], ".")) { // one with dots is the address's text, or a version
			out = append(out, [2]int{n.at, max(n.end, upto)})
		}
		n.bytes = n.bytes[:0]
	}
	for i := 0; i < len(t); {
		digits, end := numberAt(t, i)
		if digits == "" {
			i++
			continue
		}
		from := end - len(digits)
		if len(digits) == 1 && isHex(digits[0]) {
			n, _ := strconv.ParseUint(digits, 16, 4)
			r.push(&asHex, t, i, from, end, 1, byte(n))
		} else if b, ok := unhexed(digits); ok {
			r.push(&asHex, t, i, from, end, 2, b...)
		} else {
			flush(&asHex, 0)
		}
		if len(digits) > 2*minBytes && allHex(digits) {
			// A longer one may start in the middle of a byte.
			if b, _ := unhexed(digits[1 : len(digits)-(len(digits)+1)%2]); r.spells(string(b)) {
				out = append(out, [2]int{i, end})
			}
		}
		if n, err := strconv.ParseUint(digits, 10, 8); len(digits) <= 3 && err == nil && end-i == len(digits) {
			r.push(&asDecimal, t, i, from, end, len(digits), byte(n))
		} else {
			flush(&asDecimal, 0)
		}
		next, column := nextNumber(t, end)
		if next < 0 {
			flush(&asHex, column)
			flush(&asDecimal, 0)
			next = end
		}
		i = next
	}
	flush(&asHex, 0)
	flush(&asDecimal, 0)
	return out
}

func unhexed(digits string) ([]byte, bool) {
	if len(digits)%2 != 0 || !allHex(digits) {
		return nil, false
	}
	b, err := hex.DecodeString(digits)
	return b, err == nil
}

// numberAt is the word of letters and digits that t has at i, without what marks a number as hex, and its end.
func numberAt(t string, i int) (string, int) {
	from := i
	if rest := t[i:]; len(rest) > 2 && (rest[0] == '0' || rest[0] == '\\') && rest[1]|0x20 == 'x' {
		from += 2
	}
	end := from
	for end < len(t) && alnum(t[end]) {
		end++
	}
	return t[from:end], end
}

// nextNumber is where the number after the one that ends at i starts, or -1 where the run ends there. Between two of a run stand
// up to three signs, or the end of a line, with the column of text that a dump has there before it and the offset that the next
// line starts with after it. column is the end of the column of text at i, or 0.
func nextNumber(t string, i int) (next, column int) {
	n := i
	for n < len(t) && n-i < 3 && strings.IndexByte(" \t,;:-.", t[n]) >= 0 {
		n++
	}
	if n-i >= 2 && strings.Trim(t[i:n], " \t") == "" {
		for n < len(t) && (t[n] == ' ' || t[n] == '\t') {
			n++
		}
		line := t[n:]
		if len(line) > maxColumn+2 {
			line = line[:maxColumn+2]
		}
		line, _, _ = strings.Cut(line, "\n")
		line = strings.TrimSuffix(line, "\r")
		digits, _ := numberAt(line, 0)
		if len(line) <= maxColumn && (len(digits) != 2 || !allHex(digits)) {
			n += len(line)
			column = n
		}
	}
	rest := strings.TrimLeft(t[n:], "\r")
	if !strings.HasPrefix(rest, "\n") {
		if n < len(t) && column == 0 && (alnum(t[n]) || t[n] == '\\') {
			return n, 0
		}
		return -1, column
	}
	n = len(t) - len(strings.TrimLeft(rest, "\r\n \t"))
	if digits, end := numberAt(t, n); len(digits) >= 4 && allHex(digits) &&
		(strings.HasPrefix(t[end:], ":") || strings.HasPrefix(t[end:], "  ")) {
		n = end + len(t[end:]) - len(strings.TrimLeft(t[end:], ": \t"))
	}
	if n < len(t) && (alnum(t[n]) || t[n] == '\\') {
		return n, 0
	}
	return -1, column
}

// codedRuns are the parts of runs of base64 or hex that hold a value: the whole parts on each line, as far as it goes.
func (r *Replacer) codedRuns(t string, read [][2]int) [][2]int {
	var out [][2]int
	var run []byte
	var from []int // where in the run each line starts
	eachPacked(t, func(lines []line) {
		run, from = run[:0], from[:0]
		for _, l := range lines {
			from = append(from, len(run))
			run = append(run, t[l.start:l.ends]...)
		}
		if len(run) < 2*minBytes || len(lines) == 1 && len(run) < minCoded {
			return
		}
		last := -1 // the last line that is taken
		lineOf := func(at int) int {
			k, exact := slices.BinarySearch(from, at)
			if !exact {
				k--
			}
			return k
		}
		for _, sp := range r.codedIn(run) {
			first, end := lineOf(sp[0]), lineOf(sp[1]-1)
			start, stop := lines[first].start+sp[0]-from[first], lines[end].start+sp[1]-from[end]
			switch {
			case slices.ContainsFunc(read, func(o [2]int) bool { return o[0] <= start && stop <= o[1] }):
				continue
			case end <= last:
				continue
			case first <= last:
				out[len(out)-1][1] = lines[end].end
			default:
				out = append(out, [2]int{lines[first].start, lines[end].end})
			}
			last = end
		}
	})
	return out
}

// codedIn are where run, read as base64 or as hex from each byte that a group may start at, holds a value, in order. It changes
// run.
func (r *Replacer) codedIn(run []byte) [][2]int {
	var out [][2]int
	read := func(from, chars, bytes int, text []byte) {
		for _, m := range r.held(string(text)) {
			out = append(out, [2]int{from + m.start*chars/bytes, min(from+(m.end*chars+bytes-1)/bytes, len(run))})
		}
	}
	buf := make([]byte, len(run))
	if allHex(string(run)) {
		for from := range 2 {
			b := buf[:(len(run)-from)/2]
			if _, err := hex.Decode(b, run[from:from+2*len(b)]); err == nil {
				read(from, 2, 1, b)
			}
		}
	}
	for i, c := range run {
		switch c {
		case '-':
			run[i] = '+'
		case '_':
			run[i] = '/'
		}
	}
	for from := range 4 {
		part := run[from:]
		if len(part)%4 == 1 {
			part = part[:len(part)-1]
		}
		b := buf[:base64.RawStdEncoding.DecodedLen(len(part))]
		if _, err := base64.RawStdEncoding.Decode(b, part); err == nil {
			read(from, 4, 3, b)
		}
	}
	slices.SortFunc(out, func(a, b [2]int) int { return a[0] - b[0] })
	return out
}
