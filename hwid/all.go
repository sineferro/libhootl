// SPDX-License-Identifier: BSD-3-Clause

package hwid

import (
	"slices"
	"strings"
)

// Place is where a number stands in a text.
type Place struct {
	Start, End int // of the number alone, with the 0x that it starts with
	Digits     Digits
	// Name is what says right before the number of which kind it is, as it is written there: naa., eui. or wwn-0x before the
	// World Wide Name of a drive or a port, and InterfacePrefix before a MAC address. It is mostly empty.
	Name string
	// Sure says that such a text is hardly anything but a number of hardware. It is false for one that may as well be a serial
	// number, a register or a PCI device's four IDs: 12 digits without a letter among them or without a decimal digit, 16 digits
	// alone, and a GUID with 0x or in groups of four with dashes.
	Sure bool
}

// InterfacePrefix is what Linux puts before the 12 digits of a MAC address to name a network interface by it.
const InterfacePrefix = "enx"

// All finds every MAC address, GUID and UUID in text, in all notations that Read knows, and the World Wide Names, in the order
// in which they stand, and pairs also where colons and dashes join them in turn. It gives placeholders too, for which
// Digits.Placeholder is true.
//
// Other text may stand beside a number, joined by a sign, as in NIC1-02:00:5e:a1:b2:c3 or
// GPU-2b0c7a51-6d3e-4f82-9a17-c45e08d1f36b. What is a piece of something longer is not given: of an IPv6 address, of more pairs
// or groups of the same kind, or of a longer run of letters and digits. To find the one number of a kind, take In.
func All(text string) []Place {
	var out []Place
	add := func(start, end int, name string, sure bool) {
		_, bare := cutMark(text[start:end])
		out = append(out, Place{start, end, Digits(Hex(bare)), name, sure})
	}
	pairs(text, add)
	dotted(text, add)
	uuids(text, add)
	quads(text, add)
	runs(text, add)
	marked(text, add)
	slices.SortStableFunc(out, func(a, b Place) int { return a.Start - b.Start })
	return withoutPieces(text, out)
}

// withoutPieces is all, in order, without the MAC addresses that are the last group of a UUID with underscores. An underscore
// does not join what stands beside it otherwise.
func withoutPieces(v string, all []Place) []Place {
	end := 0 // of the last such UUID that starts before the place
	next := strings.IndexByte(v, '_')
	return slices.DeleteFunc(all, func(p Place) bool {
		for next >= 0 && next-uuidWidths[0] <= p.Start {
			if at := next - uuidWidths[0]; at >= 0 && uuidAt(v, at) {
				end = at + uuidLen
			}
			k := strings.IndexByte(v[next+1:], '_')
			if next += k + 1; k < 0 {
				next = -1
			}
		}
		return len(p.Digits) == MACDigits && p.End <= end
	})
}

type adder = func(start, end int, name string, sure bool)

func alnum(c byte) bool { return c >= '0' && c <= '9' || isLetter(c) }

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isPairSep(c byte) bool { return c == ':' || c == '-' }

func allHex(t string) bool { return strings.Trim(t, hexDigits+"ABCDEF") == "" }

// glued says whether the text at [i, j) goes on in more letters or digits, directly or across one of seps.
func glued(v string, i, j int, seps string) bool {
	return i > 0 && alnum(v[i-1]) || i > 1 && strings.IndexByte(seps, v[i-1]) >= 0 && alnum(v[i-2]) ||
		j < len(v) && alnum(v[j]) || j+1 < len(v) && strings.IndexByte(seps, v[j]) >= 0 && alnum(v[j+1])
}

// wordStart is where the run of letters and digits that ends at e of v starts.
func wordStart(v string, e int) int {
	for e > 0 && alnum(v[e-1]) {
		e--
	}
	return e
}

// wordEnd is where the run of letters and digits that starts at i of v ends.
func wordEnd(v string, i int) int {
	for i < len(v) && alnum(v[i]) {
		i++
	}
	return i
}

// hexGroup says whether t is a group of an IPv6 address: one to four hex digits.
func hexGroup(t string) bool { return len(t) >= 1 && len(t) <= 4 && allHex(t) }

// EndsAddress says whether the pairs of digits at i of text, which stand after a colon, are the end of an IPv6 address and not a
// MAC address after a label. A label is a word such as eth0 or Port, also with a number of its own, as in Port:1:.
func EndsAddress(text string, i int) bool {
	if i < 1 || text[i-1] != ':' {
		return false
	}
	w := wordStart(text, i-1)
	if w == i-1 {
		return true
	}
	if !hexGroup(text[w:i-1]) || w == 0 || text[w-1] != ':' {
		return false
	}
	w2 := wordStart(text, w-1)
	return w2 == w-1 || w-1-w2 == 1 || hexGroup(text[w2:w-1])
}

// joined says whether the six pairs at [i, j) of v are a MAC address for all that a separator joins to them. A word such as NIC1
// may stand there, and no more pairs, nor a group of an address.
func joined(v string, i, j int) bool {
	own := v[i+2]
	apart := func(sep byte, word string) bool { return sep == '-' && own == ':' || !allHex(word) }
	if i > 1 && isPairSep(v[i-1]) && alnum(v[i-2]) {
		if v[i-1] == ':' && EndsAddress(v, i) || v[i-1] == '-' && !apart('-', v[wordStart(v, i-1):i-1]) {
			return false
		}
	}
	if j+1 < len(v) && isPairSep(v[j]) && alnum(v[j+1]) {
		return apart(v[j], v[j+1:wordEnd(v, j+1)])
	}
	return true
}

// pairRun is how many pairs of hex digits stand from i of v on, joined by colons or dashes, and where they end; none where i is
// within a word.
func pairRun(v string, i int) (n, end int) {
	pair := func(i int) bool { return i+1 < len(v) && isHexByte(v[i]) && isHexByte(v[i+1]) }
	if !pair(i) || i > 0 && alnum(v[i-1]) {
		return 0, i
	}
	for n, end = 1, i+2; end < len(v) && isPairSep(v[end]) && pair(end+1); n++ {
		end += 3
	}
	return n, end
}

func pairs(v string, add adder) {
	for i := 0; i < len(v); {
		n, end := pairRun(v, i)
		switch {
		case n == 0:
			i++
			continue
		case n == 8 && (end == len(v) || !alnum(v[end])), n == 6 && !glued(v, i, end, "") && joined(v, i, end):
			add(i, end, "", true)
		}
		i = end
	}
}

// dotted finds a MAC address in three groups.
func dotted(v string, add adder) {
	const size = 14
	for i := 0; i+size <= len(v); i++ {
		if isHexByte(v[i]) && v[i+4] == '.' && v[i+9] == '.' && !glued(v, i, i+size, ".") &&
			allHex(v[i:i+4]+v[i+5:i+9]+v[i+10:i+size]) {
			add(i, i+size, "", true)
		}
	}
}

const uuidLen = 36

var uuidWidths = [5]int{8, 4, 4, 4, 12}

// uuidAt says whether the groups of a UUID, joined by dashes or by underscores, start at i of v.
func uuidAt(v string, i int) bool {
	if i+uuidLen > len(v) {
		return false
	}
	sep := v[i+uuidWidths[0]]
	if sep != '-' && sep != '_' {
		return false
	}
	for k, w := range uuidWidths {
		if !allHex(v[i:i+w]) || k < len(uuidWidths)-1 && v[i+w] != sep {
			return false
		}
		i += w + 1
	}
	return true
}

func uuids(v string, add adder) {
	for i := 0; i+uuidLen <= len(v); i++ {
		if uuidAt(v, i) && !glued(v, i, i+uuidLen, "") {
			add(i, i+uuidLen, "", true)
		}
	}
}

// pciVendors are the vendors of common PCI devices, by whose numbers the four IDs of a device are told from the groups of a GUID.
var pciVendors = map[string]bool{"1000": true, "1002": true, "1014": true, "1022": true, "1028": true, "102b": true,
	"103c": true, "104c": true, "10b5": true, "10de": true, "10df": true, "10ec": true, "1137": true, "1344": true, "144d": true,
	"1458": true, "14e4": true, "1590": true, "15b3": true, "15b7": true, "15d9": true, "1734": true, "177d": true, "19e5": true,
	"1a03": true, "1af4": true, "1b36": true, "1b4b": true, "1bd4": true, "1c5c": true, "1d0f": true, "1e0f": true, "1f24": true,
	"8086": true, "9005": true}

// grouped says whether a colon joins the groups at [i, j) of v to more of an address: another colon, one more group, or nothing
// before it. A label, as in GUID:, is none of these.
func grouped(v string, i, j int) bool {
	if i > 0 && v[i-1] == ':' {
		w := wordStart(v, i-1)
		if hexGroup(v[w:i-1]) || w == i-1 && (w == 0 || v[w-1] == ':') {
			return true
		}
	}
	if j+1 >= len(v) || v[j] != ':' {
		return false
	}
	return v[j+1] == ':' || hexGroup(v[j+1:wordEnd(v, j+1)])
}

// quads finds a GUID in four groups, as the tools of InfiniBand write it.
func quads(v string, add adder) {
	const size = 19
	for i := 0; i+size <= len(v); i++ {
		sep := v[i+4]
		if !isPairSep(sep) || v[i+9] != sep || v[i+14] != sep || glued(v, i, i+size, "") ||
			!allHex(v[i:i+4]+v[i+5:i+9]+v[i+10:i+14]+v[i+15:i+size]) {
			continue
		}
		if sep == '-' {
			if !glued(v, i, i+size, "-") {
				add(i, i+size, "", false)
			}
			continue
		}
		if !grouped(v, i, i+size) {
			d := Digits(Hex(v[i : i+size]))
			// The addresses of some makers start as the number of a PCI vendor does.
			add(i, i+size, "", d.FromMAC() || !pciVendors[string(d[:4])] && !pciVendors[string(d[8:12])])
		}
	}
}

// nameBefore is the name that says before the digits at i of v of what kind they are, one of names, whatever its case.
func nameBefore(v string, i int, names ...string) string {
	for _, name := range names {
		if at := i - len(name); at >= 0 && strings.EqualFold(v[at:i], name) && (at == 0 || !alnum(v[at-1])) {
			return v[at:i]
		}
	}
	return ""
}

// labelled says whether 12 digits at i of v stand after a label: two or more letters, one of them no hex digit, then any
// digits and an index in brackets, standing apart from what is before them, and a colon or an equals sign with any
// blanks around it.
func labelled(v string, i int) bool {
	before := strings.TrimRight(v[:i], " \t")
	if before == "" || before[len(before)-1] != ':' && before[len(before)-1] != '=' {
		return false
	}
	before = strings.TrimRight(before[:len(before)-1], " \t")
	if inner, ok := strings.CutSuffix(before, "]"); ok {
		rest := strings.TrimRight(inner, "0123456789")
		if len(rest) == len(inner) || !strings.HasSuffix(rest, "[") {
			return false
		}
		before = rest[:len(rest)-1]
	}
	for len(before) > 0 && isDigit(before[len(before)-1]) {
		before = before[:len(before)-1]
	}
	at := len(before)
	for at > 0 && isLetter(before[at-1]) {
		at--
	}
	return len(before)-at >= 2 && !allHex(before[at:]) && (at == 0 || !alnum(before[at-1]))
}

// runs finds the numbers that are written without separators.
func runs(v string, add adder) {
	for i := 0; i < len(v); {
		if !isHexByte(v[i]) {
			i++
			continue
		}
		j := i
		for j < len(v) && isHexByte(v[j]) {
			j++
		}
		run, ends := v[i:j], j == len(v) || !alnum(v[j])
		mixed := strings.ContainsAny(run, "0123456789") && strings.Trim(run, "0123456789") != ""
		switch n := len(run); {
		case n != MACDigits && n != GUIDDigits && n != UUIDDigits:
		case n == MACDigits && ends && nameBefore(v, i, InterfacePrefix) == InterfacePrefix:
			add(i, j, InterfacePrefix, true)
		case n == MACDigits && ends && strings.Trim(run, "0123456789") != "" && labelled(v, i):
			add(i, j, "", true)
		case n != MACDigits && ends && nameBefore(v, i, "naa.", "eui.", "wwn-0x") != "":
			add(i, j, nameBefore(v, i, "naa.", "eui.", "wwn-0x"), true)
		case !glued(v, i, j, "-:"):
			add(i, j, "", n == UUIDDigits || n == MACDigits && mixed)
		}
		i = j
	}
}

// marked finds a GUID with its 0x.
func marked(v string, add adder) {
	for i := 0; i+2 < len(v); i++ {
		if v[i] != '0' || v[i+1]|0x20 != 'x' || i > 0 && alnum(v[i-1]) || nameBefore(v, i+2, "wwn-0x") != "" {
			continue
		}
		for _, f := range guidForms {
			end := i + 2 + GUIDDigits + len(f.widths) - 1
			if end <= len(v) && !glued(v, i, end, f.sep) && readForms(v[i+2:end], []form{f}) != "" {
				add(i, end, "", false)
			}
		}
	}
}
