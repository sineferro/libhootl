// SPDX-License-Identifier: BSD-3-Clause

// Package hwid reads and writes the numbers that tell one piece of hardware from another: a MAC address, a GUID of 64 bits and
// a UUID, in the ways that firmware, tools and people write them.
//
// One number is written in many ways: 02:00:5E:A1:B2:C3, 0200.5ea1.b2c3 and 02005ea1b2c3 are one MAC address. Each way is a
// notation. The hex digits that they have in common, in lower case, are the number's digits, here of the type Digits. A text
// as somebody wrote it is a string. Compare digits, never texts.
//
// A placeholder is what firmware shows where nobody set a number: digits that are all 0 or all f, as 00:00:00:00:00:00.
//
//   - Read gives the digits of a text that is a number, and none for a placeholder. ReadAny gives those of a placeholder too.
//   - ReadIn gives the digits of the one number in a longer text, and In says where it stands.
//   - All gives every number in a text, with its place.
//   - Digits.WriteAs writes a number in the notation of another, and Digits.Notations in every one.
//
// The first six digits of a MAC address are its maker's. The maker counts its cards, and their ports, by the last six, which
// are the count. CardAddress is an address so taken apart, by which one finds the next address of a card. An address may also
// be that of a group of machines, which no card has as its own.
//
// Many a GUID is made from a MAC address, with four digits put in its middle. Digits.MAC gives the address that a GUID is made
// from, and Digits.GUIDs the GUIDs that may be made from an address.
package hwid

import (
	"cmp"
	"regexp"
	"strings"
)

// How many digits a number has, by which its kind is told.
const (
	MACDigits  = 12
	GUIDDigits = 16
	UUIDDigits = 32
)

const hexDigits = "0123456789abcdef"

// Digits are the hex digits of a number, or "" for none: in lower case, with no separator, 0x or space. Read makes them.
// Convert a string to Digits only where it is known to be so, as when a program drew it. All else that a conversion lets in,
// upper case too, is no number: each method then gives nothing, and none panics.
type Digits string

// form is a way to group a run of hex digits: widths of digits between separators.
type form struct {
	sep    string
	widths []int
}

var (
	macForms = []form{
		{":", []int{2, 2, 2, 2, 2, 2}}, {"-", []int{2, 2, 2, 2, 2, 2}}, {".", []int{4, 4, 4}}, {"", []int{12}},
	}
	uuidForms = []form{{"-", []int{8, 4, 4, 4, 12}}, {"", []int{32}}, {"_", []int{8, 4, 4, 4, 12}}}
)

// guidForms are those of a GUID of 64 bits, as InfiniBand's are, after its 0x where it has one.
var guidForms = []form{
	{"", []int{16}}, {":", []int{4, 4, 4, 4}}, {"-", []int{4, 4, 4, 4}},
	{":", []int{2, 2, 2, 2, 2, 2, 2, 2}}, {"-", []int{2, 2, 2, 2, 2, 2, 2, 2}},
}

func (f form) digits() int {
	n := 0
	for _, w := range f.widths {
		n += w
	}
	return n
}

func (f form) write(digits string) string {
	groups := make([]string, len(f.widths))
	for i, w := range f.widths {
		groups[i], digits = digits[:w], digits[w:]
	}
	return strings.Join(groups, f.sep)
}

// readForms is the digits of a value written in any of forms, with either case of digit, and empty for any other.
func readForms(value string, forms []form) Digits {
	for _, f := range forms {
		digits := strings.ReplaceAll(value, f.sep, "")
		if len(digits) != f.digits() || strings.Trim(digits, hexDigits+"ABCDEF") != "" || f.write(digits) != value {
			continue
		}
		return Digits(strings.ToLower(digits))
	}
	return ""
}

// Read is the digits of the MAC address, GUID or UUID that text is, in any notation, with nothing before or after it. A GUID
// may start with 0x or 0X, the others may not. It is empty for any other text and for a placeholder. A serial number of 16
// decimal digits reads as a GUID, so ask only where a GUID may stand.
func Read(text string) Digits {
	if d := ReadAny(text); !d.Placeholder() {
		return d
	}
	return ""
}

// ReadAny is Read, but that it gives the digits of a placeholder too.
func ReadAny(text string) Digits {
	_, bare := cutMark(text)
	return cmp.Or(readForms(bare, guidForms), readForms(text, macForms), readForms(text, uuidForms))
}

// Placeholder says whether d tells no hardware from other: its digits are all 0 or all f, or it has none. Of any other digit a
// maker may have made a number.
func (d Digits) Placeholder() bool {
	return strings.Trim(string(d), "0") == "" || strings.Trim(string(d), "f") == ""
}

// Notations are all notations of a MAC address or a UUID, each in upper case and then in lower. Any other number has none
// here.
func (d Digits) Notations() []string {
	if !d.valid() {
		return nil
	}
	var out []string
	for _, f := range map[int][]form{MACDigits: macForms, UUIDDigits: uuidForms}[len(d)] {
		out = append(out, f.write(strings.ToUpper(string(d))), f.write(string(d)))
	}
	return out
}

// valid says whether d is hex digits in lower case and nothing else.
func (d Digits) valid() bool { return bare(string(d)) }

// words are the runs of letters and digits of a text. A number in any spelling is of maxWords of them at most.
var words = regexp.MustCompile(`[\pL\pN]+`)

const maxWords = 8

// In finds the one number of n digits in text, and gives it as it is written there, with what stands before and after it. All
// three are empty where text has no such number, or several. Numbers of other digits do not count, nor do placeholders.
//
// The number has to stand apart: no letter or digit touches it, and it is no piece of a longer run of the same groups, as six
// pairs out of seven are.
func In(text string, n int) (before, number, after string) {
	at := words.FindAllStringIndex(text, -1)
	for i := 0; i < len(at); i++ {
		for run := min(maxWords, len(at)-i); run > 0; run-- {
			from, to := at[i][0], at[i+run-1][1]
			d := Read(text[from:to])
			if d == "" {
				continue
			}
			if len(d) == n && (run == 1 || !goesOn(text, at, i, run)) {
				if number != "" {
					return "", "", ""
				}
				before, number, after = text[:from], text[from:to], text[to:]
			}
			i += run - 1
			break
		}
	}
	return before, number, after
}

// ReadIn is the digits of the number that In finds in text, empty where it finds none.
func ReadIn(text string, n int) Digits {
	_, number, _ := In(text, n)
	return Read(number)
}

// goesOn says whether the number of the n words of text from the i-th on is part of a longer run.
func goesOn(text string, at [][]int, i, n int) bool {
	separator := text[at[i][1]:at[i+1][0]]
	joined := func(a, b int) bool {
		if a < 0 || b == len(at) || text[at[a][1]:at[b][0]] != separator {
			return false
		}
		_, one := cutMark(text[at[a][0]:at[a][1]]) // the 0x is no part of a group's width
		other := text[at[b][0]:at[b][1]]
		return len(one) == len(other) && len(Hex(one+other)) == len(one+other)
	}
	return joined(i-1, i) || joined(i+n-1, i+n)
}

// WriteAs writes d in the notation of like: with its 0x, its separators and its case. It is empty where like has not as many
// hex digits as d. Like may be a placeholder, or any other text of so many hex digits, which are replaced where they stand.
func (d Digits) WriteAs(like string) string {
	_, bare := cutMark(like)
	if !d.valid() || len(Hex(bare)) != len(d) {
		return ""
	}
	return Overwrite(like, string(d))
}

// Overwrite puts the bytes of by, one after another, in place of the hex digits of text, but for the 0 of a 0x that text
// starts with. They are any letters or digits, as those drawn for a serial number. They are written in upper case where every
// letter from A to F in text is, and else as they are. Those that are left over are dropped, and the result is empty where
// there are too few. To write a number, take Digits.WriteAs.
func Overwrite(text, by string) string {
	mark, bare := cutMark(text)
	if len(by) < len(Hex(bare)) {
		return ""
	}
	upper := strings.ContainsAny(text, "ABCDEF") && !strings.ContainsAny(text, "abcdef")
	b := []byte(bare)
	k := 0
	for i, c := range b {
		if !isHexByte(c) {
			continue
		}
		b[i] = by[k]
		if upper && b[i] >= 'a' && b[i] <= 'z' {
			b[i] -= 'a' - 'A'
		}
		k++
	}
	return mark + string(b)
}

// cutMark is the 0x or 0X that v starts with, if any, and the rest, whatever that is.
func cutMark(v string) (mark, rest string) {
	if strings.HasPrefix(v, "0x") || strings.HasPrefix(v, "0X") {
		return v[:2], v[2:]
	}
	return "", v
}

// Hex is the hex digits of any text in lower case, with all else dropped. They need not be a number: to read one, take Read.
func Hex(s string) string {
	var b strings.Builder
	for i := range len(s) {
		if c := s[i]; isHexByte(c) {
			b.WriteByte(c | 0x20)
		}
	}
	return b.String()
}

func isHexByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}
