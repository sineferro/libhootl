// SPDX-License-Identifier: BSD-3-Clause

// Package textform finds in a text what shows by its form alone what it is: the numbers of hardware, IP and e-mail addresses,
// long runs of hex digits and of base64, and the credentials that no other text looks like, which are password hashes and JSON
// web tokens. Such things tell one machine, site or person from another, or open a door, whatever is written beside them.
//
// It is for a program that shares a log or an answer of a machine, and has to know what of such kinds is in it. It cannot know a
// name, a serial number or a password: these look like any other word. For those take textset with the known values, textpair
// with the names that stand beside them, or texturl.
//
// In says where each stands and changes nothing. What to do about it is the caller's to say, as is what may stay:
// Options.Invented tells it of a value that stands for nobody.
package textform

import (
	"slices"
	"strings"

	"github.com/sineferro/libhootl/hwid"
)

// Kind says what a text looks like.
type Kind uint8

const (
	MAC         Kind = iota + 1 // the address of a network card
	GUID                        // a number of 64 bits as InfiniBand writes it, or a World Wide Name after naa., eui. or wwn-0x
	UUID                        // with its separators
	HexRun                      // 32 or more hex digits in a row, or nine pairs: a digest, a key, a UUID without separators
	IPv4                        // also with zeros before the digits of an octet
	IPv6                        // also one of IPv4 written in it
	HostAddress                 // a name that ends in a private IPv4 address with nothing between, as in node10.0.0.7
	Base64                      // 40 or more characters of base64, among them capitals, small letters and digits
	Email                       // an e-mail address, and what is written as one, such as a unit of systemd with an instance
	CryptHash                   // the hash of a password as crypt(5) writes it, such as $6$...
	JWT                         // a JSON web token
)

// Found is a part of a text and what it looks like.
type Found struct {
	Start, End int
	Kind       Kind
}

// Options say how to read a text. The zero value finds everything.
type Options struct {
	// Invented says that a value is none to tell of, such as a name that the caller wrote in place of a real one, or the address
	// 127.0.0.1. It is asked with what was found, written in one way only: the digits of a number in lower case with nothing
	// between, an address as netip writes it, of IPv4 where it is one in IPv6, and an e-mail address in lower case. It is not
	// asked of Base64, CryptHash, JWT and HostAddress; of the last it is asked with the address in it, as IPv4. A HexRun that is
	// invented is also cut out of a run of base64 that it stands in.
	Invented func(kind Kind, value string) bool
	// Path says that the text is a path. A run of base64 ends at a slash then.
	Path bool
	// Root is how a path of the service begins that the text may tell of, such as /redfish/v1/. In a word that holds it, runs of
	// base64 end at a slash too, as the names of a long path look like base64 together.
	Root string
}

func (o Options) invented(kind Kind, value string) bool {
	return o.Invented != nil && o.Invented(kind, value)
}

// In finds what text holds, in the order in which it starts. A part that looks like two kinds is given once for each, and
// parts may overlap, as an address in a run of base64 does.
func In(text string, o Options) []Found {
	var out []Found
	add := func(start, end int, k Kind) { out = append(out, Found{start, end, k}) }
	numbers(text, o, add)
	longPairs(text, o, add)
	longRuns(text, o, add)
	ipv4(text, o, add)
	ipv6(text, o, add)
	base64Runs(text, o, add)
	credentials(text, add)
	for _, a := range addresses(text) {
		if !o.invented(Email, strings.ToLower(text[a.start:a.end])) {
			add(a.start, a.end, Email)
		}
	}
	slices.SortStableFunc(out, func(a, b Found) int { return a.Start - b.Start })
	return slices.Compact(out)
}

type adder = func(start, end int, k Kind)

func alnum(c byte) bool    { return digit(c) || isLetter(c) }
func digit(c byte) bool    { return c >= '0' && c <= '9' }
func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isHex(c byte) bool    { return digit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }

// numbers finds the numbers of hardware that are sure to be some.
func numbers(v string, o Options, add adder) {
	for _, p := range hwid.All(v) {
		k, size := MAC, p.End-p.Start
		switch {
		case len(p.Digits) == hwid.UUIDDigits && size == hwid.UUIDDigits && p.Name == "":
			k = HexRun
		case len(p.Digits) == hwid.UUIDDigits && p.Name == "":
			k = UUID
		case len(p.Digits) != hwid.MACDigits:
			k = GUID
		}
		// A placeholder names no device. Many zeros in a row may be the start of a key, so they are told of.
		many := k == HexRun || size == len("00:00:00:00:00:00:00:00")
		if !p.Sure || p.Digits.Placeholder() && !many || o.invented(k, string(p.Digits)) {
			continue
		}
		if k == GUID {
			p.Start -= len(p.Name)
		}
		add(p.Start, p.End, k)
	}
}

// longPairs finds runs of pairs that are longer than a GUID, as of a digest or of the address of an InfiniBand port.
func longPairs(v string, o Options, add adder) {
	const longer = 9
	pair := func(i int) bool { return i+1 < len(v) && isHex(v[i]) && isHex(v[i+1]) }
	for i := 0; i < len(v); {
		if !pair(i) || i > 0 && alnum(v[i-1]) {
			i++
			continue
		}
		n, end := 1, i+2
		for ; end < len(v) && (v[end] == ':' || v[end] == '-') && pair(end+1); n++ {
			end += 3
		}
		if n >= longer && (end == len(v) || !alnum(v[end])) && !o.invented(HexRun, hwid.Hex(v[i:end])) {
			add(i, end, HexRun)
		}
		i = end
	}
}

// longRuns finds runs of hex digits that are longer than a UUID.
func longRuns(v string, o Options, add adder) {
	for i := 0; i < len(v); {
		j := i
		for j < len(v) && isHex(v[j]) {
			j++
		}
		if j-i > hwid.UUIDDigits && !goesOn(v, i, j) && !o.invented(HexRun, strings.ToLower(v[i:j])) {
			add(i, j, HexRun)
		}
		i = max(j, i+1)
	}
}

// goesOn says whether the text at [i, j) of v goes on in more letters or digits, directly or across a colon or a dash.
func goesOn(v string, i, j int) bool {
	sep := func(c byte) bool { return c == ':' || c == '-' }
	return i > 0 && alnum(v[i-1]) || i > 1 && sep(v[i-1]) && alnum(v[i-2]) ||
		j < len(v) && alnum(v[j]) || j+1 < len(v) && sep(v[j]) && alnum(v[j+1])
}
