// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
)

// A kernel of Linux has the names of its functions and data in a table of its own, kallsyms, also without the symbols of ELF. No
// head says where that is. Its parts are found from the one that looks the same in every kernel, the tokens that the names are
// made of.

const (
	tokens       = 256
	marked       = 256 // a marker says where each name of so many begins
	maxNames     = 1 << 22
	maxNameBytes = 1024
	maxPlaces    = 4096    // that look like tokens, of which a kernel has some ten
	maxNear      = 1 << 20 // how far the parts may be from one another, but for the names
)

var errNoTable = errors.New("there is no kallsyms table that this program understands")

// finder has a kallsyms table as far as it has been found.
type finder struct {
	b        []byte
	o        binary.ByteOrder
	tokens   [tokens]string
	at, end  int // of the tokens and their index
	n        int
	countAt  int // where the number of the names is, which the names follow
	skew     int // the bytes that were left out before b
	allNames []string
}

// origin tells what the addresses of a table count from.
type origin struct {
	from int
	at   int // where the addresses are in the file, for fromPlace
}

const (
	fromZero  = iota // they are addresses in memory
	fromStart        // the first symbol, as a kernel that can be moved gets its base only when it starts
	fromPlace        // the beginning of the file. The table has distances from its own place
)

// kallsyms returns the symbols of the kernel in b, in the order of their addresses, and what these count from.
func kallsyms(b []byte) (all []symbol, table origin, err error) {
	digits := []byte("0\x001\x002\x003\x004\x005\x006\x007\x008\x009\x00")
	for at, places := 0, 0; places < maxPlaces; at, places = at+1, places+1 {
		next := bytes.Index(b[at:], digits)
		if next < 0 {
			break
		}
		at += next
		for _, o := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
			t := &finder{b: b, o: o}
			if t.findTokens(at) && t.findNames() {
				if all, table, ok := t.addresses(); ok {
					return all, table, nil
				}
			}
		}
	}
	return nil, origin{}, errNoTable
}

// findTokens looks behind the digits, which are tokens of their own, for the index: where each token begins.
func (t *finder) findTokens(digits int) bool {
	for at := digits; at+2*tokens <= len(t.b) && at < digits+tokens*64; at++ {
		index := t.b[at:]
		if t.o.Uint16(index) != 0 || t.o.Uint16(index[2:]) < 1 {
			continue
		}
		start := digits - int(t.o.Uint16(index[2*'0':]))
		if start < 0 || t.o.Uint16(index[2*'9':])-t.o.Uint16(index[2*'0':]) != 18 {
			continue
		}
		ok, from := true, start
		for i := range tokens {
			end := bytes.IndexByte(t.b[from:at], 0)
			if ok = end >= 0 && from-start == int(t.o.Uint16(index[2*i:])); !ok {
				break
			}
			t.tokens[i] = string(t.b[from:][:end])
			from += end + 1
		}
		if ok {
			// Each part of a table is at a multiple of 8, or of 4 for 32 bits. If it is not here, something is before the kernel.
			t.skew = start % 8
			t.b, t.at, t.end = t.b[t.skew:], start-t.skew, at+2*tokens-t.skew
			return true
		}
	}
	return false
}

// findNames goes back from the tokens to the markers, and from these to the names and their number.
func (t *finder) findNames() bool {
	for first := t.at &^ 3; first >= 8 && first > t.at-16*maxNear; first -= 4 {
		for _, wide := range []int{4, 8} { // up to 4.19 the markers of a kernel of 64 bits have 8 bytes
			if t.markers(first, wide) {
				return true
			}
		}
	}
	return false
}

func (t *finder) markers(first, wide int) bool {
	marker := func(i int) int { return t.count(first+wide*i, wide) }
	if first+3*wide > t.at || marker(0) != 0 || marker(1) < marked*2 || marker(1) > marked*128 {
		return false
	}
	k := 2
	for first+wide*(k+1) <= t.at && marker(k) > marker(k-1)+marked && marker(k)-marker(k-1) < marked*128 {
		k++
	}
	// The names end close before the markers, so the number of them is that far before.
	last := marker(k - 1)
	for start := (first - last) &^ 3; start >= 8 && start > first-last-marked*128; start -= 4 {
		// The number is followed by the names, or by four zero bytes first, or has 8 bytes.
		for _, number := range []struct{ before, wide int }{{4, 4}, {8, 4}, {8, 8}} {
			n := t.count(start-number.before, number.wide)
			if n > marked*(k-1) && n <= marked*k && t.names(start, first, n, marker) {
				t.n, t.countAt = n, start-number.before
				return true
			}
		}
	}
	return false
}

// names reads n names from start on, which have to end at the markers, and to be where these say.
func (t *finder) names(start, end, n int, marker func(int) int) bool {
	all := make([]string, 0, min(n, maxNames))
	at := start
	for i := range n {
		if i%marked == 0 && at-start != marker(i/marked) {
			return false
		}
		if at+2 > end {
			return false
		}
		size := int(t.b[at])
		if at++; size >= 0x80 { // long names have their size in two bytes
			size = size&0x7f | int(t.b[at])<<7
			at++
		}
		if size == 0 || size > end-at || size > maxNameBytes {
			return false
		}
		var name strings.Builder
		for _, c := range t.b[at : at+size] {
			name.WriteString(t.tokens[c])
		}
		if name.Len() < 2 {
			return false
		}
		all = append(all, name.String())
		at += size
	}
	t.allNames = all
	return end-at < 16 && filledWith(t.b[at:end], 0)
}

func filledWith(b []byte, c byte) bool { return len(bytes.Trim(b, string(rune(c)))) == 0 }

// addresses reads the addresses, which are behind the tokens in newer kernels, and before the number of the names in others. They
// are offsets with a base behind them, or whole addresses. The newest kernels have the distance of each from its own place.
func (t *finder) addresses() (all []symbol, table origin, ok bool) {
	for _, wide := range []int{8, 4} {
		behind, base := align(t.end, wide), t.countAt&^(wide-1)-wide
		for _, at := range [][2]int{{behind, align(behind+4*t.n, wide)}, {base - 4*t.n, base}, {(base - 4*t.n) &^ 7, base}} {
			if all, table, ok := t.relative(at[0], at[1], wide); ok {
				return all, table, true
			}
		}
	}
	if all, ok := t.fromPlaces(align(t.end, 4)); ok {
		return all, origin{fromPlace, align(t.end, 4) + t.skew}, true
	}
	for _, wide := range []int{8, 4} {
		for _, from := range []int{align(t.end, wide), t.countAt&^(wide-1) - wide*t.n} {
			if all, ok := t.whole(from, wide); ok {
				return all, origin{}, true
			}
		}
	}
	return nil, origin{}, false
}

// fromPlaces reads distances, and returns where in the file they lead.
func (t *finder) fromPlaces(from int) ([]symbol, bool) {
	if from+4*t.n > len(t.b) {
		return nil, false
	}
	all := make([]uint64, t.n)
	for i := range all {
		at := from + 4*i
		place := at + t.skew + int(int32(t.o.Uint32(t.b[at:]))) //nolint:gosec // it has a sign
		if place < 0 || place > maxImage {
			return nil, false
		}
		all[i] = uint64(place)
	}
	return t.symbols(all), slices.IsSorted(all) && all[t.n-1] > all[0]
}

func (t *finder) whole(from, wide int) ([]symbol, bool) {
	if from < 0 || from+wide*t.n > len(t.b) {
		return nil, false
	}
	all := make([]uint64, t.n)
	for i := range all {
		all[i] = t.word(from+wide*i, wide)
	}
	return t.symbols(all), slices.IsSorted(all) && all[t.n-1] > all[0] && t.kernel(all[t.n-1], wide)
}

// count reads a number that is small if it is one of a table.
func (t *finder) count(at, wide int) int { return int(t.word(at, wide)) } //nolint:gosec // others are refused anyway

func (t *finder) word(at, wide int) uint64 {
	if wide == 4 {
		return uint64(t.o.Uint32(t.b[at:]))
	}
	return t.o.Uint64(t.b[at:])
}

// kernel tells whether an address is one of a kernel, which has the upper part of the memory.
func (t *finder) kernel(address uint64, wide int) bool {
	if wide == 4 {
		return address >= 1<<30
	}
	return address >= 0xffff<<48
}

// relative reads offsets of 32 bits from a base, which is the address of the first symbol. If some are negative, those are from
// the base downwards, less one, and the others are no offsets but addresses, which the data of each processor has.
func (t *finder) relative(from, baseAt, wide int) ([]symbol, origin, bool) {
	if from < 0 || baseAt+wide > len(t.b) {
		return nil, origin{}, false
	}
	base := t.word(baseAt, wide)
	if base != 0 && !t.kernel(base, wide) {
		return nil, origin{}, false
	}
	split := false
	for i := range t.n {
		split = split || t.o.Uint32(t.b[from+4*i:])>>31 == 1
	}
	all := make([]uint64, t.n)
	first := false
	for i := range all {
		offset := t.o.Uint32(t.b[from+4*i:])
		switch {
		case !split:
			all[i] = base + uint64(offset)
		case offset>>31 == 1:
			offset = ^offset
			all[i] = base + uint64(offset)
		default:
			all[i] = uint64(offset)
		}
		if wide == 4 {
			all[i] &= 1<<32 - 1
		}
		first = first || all[i] == base
	}
	table := origin{}
	if base == 0 {
		table.from = fromStart
	}
	return t.symbols(all), table, first && slices.IsSorted(all) && all[t.n-1] > all[0]
}

func (t *finder) symbols(addresses []uint64) []symbol {
	all := make([]symbol, t.n)
	for i, name := range t.allNames {
		all[i] = symbol{Address: addresses[i], Type: name[:1], Name: name[1:]}
	}
	return all
}

func align(n, to int) int { return (n + to - 1) &^ (to - 1) }
