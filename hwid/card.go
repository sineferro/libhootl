// SPDX-License-Identifier: BSD-3-Clause

package hwid

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	countDigits = 6 // the last digits of an address, by which a maker counts
	makerDigits = MACDigits - countDigits
	counts      = 1 << (4 * countDigits)
)

// CardAddress is a MAC address, taken apart as its maker counts, or a GUID or UUID. A GUID that is made from a MAC address is
// taken for that address. Of any other GUID the maker is all but the last six digits. A UUID is all maker, as no other is
// counted from it.
type CardAddress struct {
	Maker string // hex digits in lower case: a piece of a number, so no Digits
	Count uint32
}

// Move leads from one address of a card to another: to the maker that it names, and By counts further.
type Move struct {
	Maker string
	By    uint32
}

// Address is the address that d is, or that it is made from. There is none where d is no number.
func (d Digits) Address() (CardAddress, bool) { return d.AddressLike(d) }

// AddressLike is Address where another number tells how d is made. 02005efffe002001 may be made from 00005e002001, with a bit
// of the maker's turned, or from 02005e002001 as it is, and Address takes the first. Where d stands in the place of like, or
// follows it, the two are made alike, and like tells which. There is no address where one of them is no number, or where they
// are not made alike, as a MAC address and a GUID.
func (d Digits) AddressLike(like Digits) (CardAddress, bool) {
	if len(d) != len(like) || !d.valid() || !like.valid() {
		return CardAddress{}, false
	}
	switch len(d) {
	case UUIDDigits:
		return CardAddress{Maker: string(d)}, true
	case MACDigits, GUIDDigits:
	default:
		return CardAddress{}, false
	}
	maker, count := string(d[:len(d)-countDigits]), string(d[len(d)-countDigits:])
	if middle := middleOf(like); middle != "" {
		if middleOf(d) != middle {
			return CardAddress{}, false
		}
		maker = turned(maker[:makerDigits], like)
	}
	n, err := strconv.ParseUint(count, 16, 32)
	return CardAddress{maker, uint32(n)}, err == nil
}

// As is the number that is made from a as like is made from its own address: a MAC address for a MAC address, a GUID for a
// GUID. It is empty where like is no number, and where a cannot be made so, as an address without a maker.
func (a CardAddress) As(like Digits) Digits {
	if !bare(a.Maker) || !like.valid() {
		return ""
	}
	if middle := middleOf(like); middle != "" && len(a.Maker) == makerDigits {
		a.Maker = turned(a.Maker, like) + middle
	}
	if d := a.Digits(); len(d) == len(like) {
		return d
	}
	return ""
}

// Digits are those of the address itself, empty where a has no maker.
func (a CardAddress) Digits() Digits {
	switch {
	case !bare(a.Maker):
		return ""
	case len(a.Maker) == UUIDDigits:
		return Digits(a.Maker)
	}
	return Digits(fmt.Sprintf("%s%0*x", a.Maker, countDigits, a.Count))
}

// Group says whether a is the MAC address of a group, which no card has as its own.
func (a CardAddress) Group() bool {
	return len(a.Maker) == makerDigits && hexVal(a.Maker[1])&groupBit != 0
}

// Moved is a after a move. After the last count comes the first, of the same maker.
func (a CardAddress) Moved(by Move) CardAddress {
	return CardAddress{by.Maker, (a.Count + by.By) % counts}
}

// From is the move that led to a from the count was, and goes round as Moved does.
func (a CardAddress) From(was uint32) Move {
	return Move{a.Maker, (a.Count - was) % counts}
}

// FromMAC says whether d is a GUID that looks as if made from a MAC address: with fffe in its middle, as IPv6 has it, or 0300.
// One with ffff there does not count, though old guidelines of IEEE had it: it may be chance, and is met only in the serial
// numbers of PCI Express devices.
func (d Digits) FromMAC() bool { return middleOf(d) != "" && d.valid() }

// MAC is the MAC address that the GUID d is made from. It is empty where FromMAC is false, and where the address is a
// placeholder. A GUID with fffe has the bit 0x02 of its first octet turned, or not. Where it is set it is taken for turned, as
// a card's own address has it clear.
func (d Digits) MAC() Digits {
	a, ok := d.Address()
	if mac := a.Digits(); ok && d.FromMAC() && !mac.Placeholder() {
		return mac
	}
	return ""
}

// GUIDs are the GUIDs that may be made from the MAC address d: with fffe in its middle, the bit 0x02 of the first octet as it
// is and turned, and with 0300. There are none of any other number, nor of a placeholder.
func (d Digits) GUIDs() []Digits {
	if len(d) != MACDigits || !d.valid() || d.Placeholder() {
		return nil
	}
	maker, count := d[:makerDigits], d[makerDigits:]
	return []Digits{maker + "fffe" + count, Digits(turn(string(maker))) + "fffe" + count, maker + "0300" + count}
}

// middleOf is what a GUID that is made from a MAC address has in the middle of that, "" for any other number.
func middleOf(d Digits) string {
	if len(d) != GUIDDigits {
		return ""
	}
	if middle := string(d[6:10]); middle == "0300" || middle == "fffe" {
		return middle
	}
	return ""
}

// turned is maker with the bit of a locally administered address turned, if like is an EUI-64 that has it set: a maker's own
// address has it clear.
func turned(maker string, like Digits) string {
	if middleOf(like) != "fffe" || hexVal(like[1])&localBit == 0 {
		return maker
	}
	return turn(maker)
}

// Of the second digit.
const (
	groupBit = 1
	localBit = 2
)

func turn(maker string) string {
	return maker[:1] + string(hexDigits[hexVal(maker[1])^localBit]) + maker[2:]
}

// bare says whether s is hex digits in lower case and nothing else.
func bare(s string) bool { return s != "" && strings.Trim(s, hexDigits) == "" }

func hexVal(c byte) byte {
	if c >= 'a' {
		return c - 'a' + 10
	}
	return c - '0'
}
