// SPDX-License-Identifier: BSD-3-Clause

package hwid_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/hwid"
)

func TestCardAddress(t *testing.T) {
	if by := (hwid.Move{Maker: "025a5a0102", By: 2}); (hwid.CardAddress{Maker: "aabbccddee", Count: 0xff}).Moved(by).As(
		"1122334455667701") != "025a5a0102000101" {
		t.Error("a GUID that is made from no address does not move")
	}
	by := hwid.Move{Maker: "025a5a", By: 2}
	for _, c := range []struct{ digits, like, address, moved hwid.Digits }{ // moved is written as like is
		{"00005e002001", "00005e002001", "00005e002001", "025a5a002003"},
		{"00005effffff", "00005effffff", "00005effffff", "025a5a000001"},
		{"00005e0300002001", "00005e0300002001", "00005e002001", "025a5a0300002003"},
		{"02005e0300002001", "02005e0300002001", "02005e002001", "025a5a0300002003"},
		{"00005efffe002001", "00005efffe002001", "00005e002001", "025a5afffe002003"},
		{"02005efffe002001", "02005efffe002001", "00005e002001", "005a5afffe002003"}, // the bit is turned
		{"02005efffe002001", "00005efffe002001", "02005e002001", "025a5afffe002003"}, // by like it is not
		{"aabbccddee0000ff", "1122334455667701", "aabbccddee0000ff", ""},             // another kind of maker,
		{"00005e0300002001", "00005efffe002001", "", ""},
		{"00005e002001", "00005e0300002001", "", ""},
		{"ae1f6bfffe000001", "ae1f6bfffe000001", "ac1f6b000001", "005a5afffe000003"},
		{"AE1F6BFFFE000001", "ae1f6bfffe000001", "", ""}, // digits are in lower case
		{"ae1f6bfffe000001", "AE1F6BFFFE000001", "", ""},
		{"00005e00200g", "00005e002001", "", ""},
		{"0z005e002001", "00005e002001", "", ""},
		{"00005e002001", "0z005e002001", "", ""},
		{"0zzzzzfffe000001", "0zzzzzfffe000001", "", ""},
		{"00005efffe000001", "0zzzzzfffe000001", "", ""},
		{"3f2a7c1e5b4d4e8a9c617d20e4b5a33g", "3f2a7c1e5b4d4e8a9c617d20e4b5a332", "", ""},
		{"00005e00200100", "00005e00200100", "", ""}, // of no number
		{"", "", "", ""},
	} {
		a, ok := c.digits.AddressLike(c.like)
		if ok != (c.address != "") || ok && (a.Digits() != c.address || a.Moved(by).As(c.like) != c.moved) {
			t.Errorf("%s as %s is %v, %v, and moved %s; want %s and %s", c.digits, c.like, a, ok, a.Moved(by).As(c.like),
				c.address, c.moved)
		}
		if to := a.Moved(by); ok && a.Moved(to.From(a.Count)) != to {
			t.Errorf("%s: the move from %v to %v is %v, which leads elsewhere", c.digits, a, to, to.From(a.Count))
		}
	}
	const uuid hwid.Digits = "3f2a7c1e5b4d4e8a9c617d20e4b5a332"
	if a, ok := uuid.Address(); !ok || a.As(uuid) != uuid || a.Maker != string(uuid) {
		t.Errorf("a UUID is %v, %v, want all of it its maker's", a, ok)
	}
}

// The count goes round in both.
func TestMoveGoesRound(t *testing.T) {
	last, second := hwid.CardAddress{Maker: "00005e", Count: 0xffffff}, hwid.CardAddress{Maker: "025a5a", Count: 1}
	if by := second.From(last.Count); by != (hwid.Move{Maker: "025a5a", By: 2}) || last.Moved(by) != second {
		t.Errorf("from the last count to the second the move is %v, which leads to %v", by, last.Moved(by))
	}
}

// What is no address, or has not the digits, is written as none.
func TestAsNone(t *testing.T) {
	const mac, eui hwid.Digits = "00005e002001", "02005efffe002001"
	for _, c := range []struct {
		a    hwid.CardAddress
		like hwid.Digits
	}{
		{hwid.CardAddress{}, eui}, {hwid.CardAddress{}, mac}, {hwid.CardAddress{Maker: "0"}, eui},
		{hwid.CardAddress{Maker: "0zzzzz"}, eui}, {hwid.CardAddress{Maker: "0zzzzz"}, mac},
		{hwid.CardAddress{Maker: "00005e", Count: 1 << 24}, mac}, {hwid.CardAddress{Maker: "00005e"}, "0zzzzzfffe000001"},
		{hwid.CardAddress{Maker: "00005e"}, ""}, {hwid.CardAddress{Maker: "aabbccddee"}, eui + eui},
	} {
		if got := c.a.As(c.like); got != "" {
			t.Errorf("%+v as %q is %q, want none", c.a, c.like, got)
		}
	}
}

func TestGroup(t *testing.T) {
	for digits, want := range map[hwid.Digits]bool{
		"01005e002001": true, "3d6d66003001": true, "0b005e002001": true, "02005e002001": false, "0a005e002001": false,
		"03005e0300002001": true, "03005efffe002001": true, "02005efffe002001": false, "0100ccddee0000ff": false,
		"3f2a7c1e5b4d4e8a9c617d20e4b5a332": false,
	} {
		if a, ok := digits.Address(); !ok || a.Group() != want {
			t.Errorf("%s: a group's address %v, want %v", digits, a.Group(), want)
		}
	}
	if (hwid.CardAddress{}).Group() {
		t.Error("no address is a group's")
	}
}

func TestFromMAC(t *testing.T) {
	for digits, want := range map[hwid.Digits]bool{
		"00005efffe002001": true, "00005EFFFE002001": false, "0zzzzzfffe000001": false,
		"00005e0300002001": true, "000000fffe000000": true,
		"00005effff002001": false, "00005e0400002001": false, "00005e002001": false, "": false,
		"00005efffe002001000000000000000a": false,
	} {
		if got := digits.FromMAC(); got != want {
			t.Errorf("%q is from a MAC address: %v", digits, got)
		}
	}
}

func TestGUIDs(t *testing.T) {
	want := []hwid.Digits{"02005efffea1b2c3", "00005efffea1b2c3", "02005e0300a1b2c3"}
	if got := hwid.Digits("02005ea1b2c3").GUIDs(); !slices.Equal(got, want) {
		t.Errorf("the GUIDs of 02005ea1b2c3 are %q, want %q", got, want)
	}
	if got := hwid.Digits("0a005ea1b2c3").GUIDs(); len(got) != 3 || got[1] != "08005efffea1b2c3" {
		t.Errorf("of an address with a letter there: %q", got)
	}
	for _, none := range []hwid.Digits{"", "000000000000", "02:00:5e:a1:b2:c3", "02005EA1B2C3", "0zzzzzzzzzzz", guidDigits} {
		if got := none.GUIDs(); got != nil {
			t.Errorf("the GUIDs of %q are %q, want none", none, got)
		}
	}
}

func TestMAC(t *testing.T) {
	for guid, want := range map[hwid.Digits]hwid.Digits{
		"00005efffea1b2c3": "00005ea1b2c3", "02005efffea1b2c3": "00005ea1b2c3", // the bit is turned
		"02005e0300a1b2c3": "02005ea1b2c3", "02005e0400a1b2c3": "", "0000000300000000": "", "02005ea1b2c3": "", "": "",
		"ae1f6bfffe000001": "ac1f6b000001", "AE1F6BFFFE000001": "", "0zzzzzfffe000001": "", "00005e0300zzzzzz": "",
	} {
		if got := guid.MAC(); got != want {
			t.Errorf("the MAC address of %q is %q, want %q", guid, got, want)
		}
	}
}

// An address is written as it was read, and a move and the move back lead to it.
func FuzzCardAddress(f *testing.F) {
	for _, s := range []string{"00005e002001", "00005e0300002001", "02005efffe002001", "3f2a7c1e5b4d4e8a9c617d20e4b5a332",
		"00005e00200g"} {
		f.Add(s, uint32(2))
	}
	f.Fuzz(func(t *testing.T, text string, by uint32) {
		digits := hwid.Read(text)
		a, ok := digits.Address()
		if ok != (digits != "") {
			t.Fatalf("whether %q has an address: %v", digits, ok)
		}
		if !ok {
			return
		}
		if got := a.As(digits); got != digits {
			t.Fatalf("%q is written as %q", digits, got)
		}
		if to := a.Moved(hwid.Move{Maker: a.Maker, By: by & 0xffffff}); a.Moved(to.From(a.Count)) != to {
			t.Fatalf("the move from %v to %v leads elsewhere", a, to)
		}
	})
}

// Digits converted from any text have no method panic, and what they give is digits of that text.
func FuzzRaw(f *testing.F) {
	for _, s := range []string{"00005e002001", "0zzzzzfffe000001", "AE1F6Bfffe000001", "?_005e0300002001", "0x02005e0300002001",
		"", "\xff\xff\xff\xff\xff\xfffffe\xff\xff\xff\xff\xff\xff", "aB:1c", "0A"} {
		f.Add(s, "00005efffe002001", uint32(1))
		f.Add("00005efffe002001", s, uint32(1<<24))
	}
	f.Add("0A", "\x80\x80", uint32(0))
	f.Fuzz(func(t *testing.T, text, like string, count uint32) {
		d, other := hwid.Digits(text), hwid.Digits(like)
		valid := text != "" && strings.Trim(text, "0123456789abcdef") == ""
		a, ok := d.AddressLike(other)
		if ok && (!valid || a.As(other) != d) {
			t.Fatalf("%q as %q is %v, and is written as %q", text, like, a, a.As(other))
		}
		made := hwid.CardAddress{Maker: text, Count: count}
		if made.Group() && len(text) != 6 {
			t.Fatalf("%v is a group's address", made)
		}
		if as := made.As(other); as != "" && (len(as) != len(like) || hwid.Hex(string(as)) != string(as)) {
			t.Fatalf("%v as %q is %q", made, like, as)
		}
		if mac := d.MAC(); mac != "" && (!valid || !d.FromMAC() || len(mac) != hwid.MACDigits) {
			t.Fatalf("the MAC address of %q is %q", text, mac)
		}
		if !valid && (len(d.GUIDs()) > 0 || len(d.Notations()) > 0 || d.WriteAs(like) != "" || d.WriteAs(text) != "") {
			t.Fatalf("%q is taken for a number", text)
		}
		if got := made.Digits(); !valid && got != "" {
			t.Fatalf("the digits of %+v are %q", made, got)
		}
		bare := text
		if strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X") {
			bare = text[2:]
		}
		if got := hwid.Overwrite(text, like); len(hwid.Hex(bare)) > len(like) && got != "" ||
			len(hwid.Hex(bare)) <= len(like) && len(got) != len(text) {
			t.Fatalf("Overwrite(%q, %q) = %q", text, like, got)
		}
	})
}
