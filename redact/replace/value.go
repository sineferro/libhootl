// SPDX-License-Identifier: BSD-3-Clause

package replace

import (
	"net/netip"
	"strings"

	"github.com/sineferro/libhootl/hwid"
	"github.com/sineferro/libhootl/redact/credential"
)

// Value is something to look for, and what stands in its place. Text, Number, Address and Secret make the usual ones. A program
// that has a rule of its own for what to write sets Write.
type Value struct {
	Kind string // the caller's word for what it is, such as serial, which Found gives back
	Text string // the value, which is found whatever its case
	// Write, if it is set, returns what stands in place of the value, given as it was found, with its escapes undone.
	Write func(found string) string
	// Only says that the value is an ordinary word. It is replaced only where a URL or the name of a password beside it says that
	// it stands there, and nowhere else.
	Only bool
	// Within says that the value is replaced within a longer word too, as a serial number is that a tool puts a mark before. It
	// is for a text that stands in none by chance. Of a number, an address and a secret it says nothing.
	Within bool

	sort sort
	also []string // other writings of Text
	now  string   // what stands in its place, where that is known beforehand
}

// sort is how a value is looked for.
type sort uint8

const (
	asText sort = iota
	asNumber
	asAddress
	asSecret
)

// Text is a name, a serial number or any other text that becomes now. Where it is found in lower or in upper case, now is
// written so too. also are other ways in which was is written, such as with the blanks that a tool pads it with. They become now
// as well, where two Values may not.
func Text(kind, was, now string, also ...string) Value {
	return Value{Kind: kind, Text: was, now: now, also: also}
}

// Number is a MAC address, a GUID or a UUID, which is found in every notation and becomes now in the same. A GUID that is made
// from a MAC address needs no Value of its own. Both must have as many digits. Of a placeholder nothing is looked for.
func Number(kind string, was, now hwid.Digits) Value {
	return Value{Kind: kind, Text: string(was), now: string(now), sort: asNumber}
}

// Address is an IP address, which is found in every notation, and also as an address of IPv4 in one of IPv6. Both must be of the
// same version.
func Address(kind string, was, now netip.Addr) Value {
	return Value{Kind: kind, Text: was.Unmap().String(), now: now.Unmap().String(), sort: asAddress}
}

// Secret is a text that is hidden in every form that credential.Scrub knows, unless it is Ordinary, for which see Only. Within a
// longer word it is left, and told as Glued.
func Secret(kind, text string) Value {
	return Value{Kind: kind, Text: text, sort: asSecret, Only: Ordinary(text)}
}

// written is what stands in place of v where found is the writing was of it, and the form.
func (v *Value) written(found, was string) (string, Form) {
	switch {
	case v.sort == asNumber && len(hwid.ReadAny(found)) == len(v.now):
		f := Form{Notation: notationOf(found)}
		return f.Write(v.now), f
	case v.sort == asAddress:
		f := Form{Notation: addressNotation(found), Case: caseOf(found, strings.ToLower(found))}
		return f.Write(v.now), f
	}
	f := Form{Case: caseOf(found, was)}
	switch {
	case v.Write != nil:
		return v.Write(found), f
	case v.now != "":
		return f.Write(v.now), f
	}
	return credential.Redaction(len(found)), f
}

func valid(v Value) bool {
	switch v.sort {
	case asNumber:
		was, now := hwid.Digits(v.Text), hwid.Digits(v.now)
		return len(was) == len(now) && hwid.ReadAny(v.Text) == was && hwid.ReadAny(v.now) == now
	case asAddress:
		was, err := netip.ParseAddr(v.Text)
		now, err2 := netip.ParseAddr(v.now)
		return err == nil && err2 == nil && was.Is4() == now.Is4()
	}
	return true
}

// key is what of a value makes it the same as another.
func key(text string) string { return strings.ToLower(text) }
