// SPDX-License-Identifier: BSD-3-Clause

package hwid_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/hwid"
)

const guidDigits = "02005e0300a1b2c3"

// guidSpellings are the forms of the GUID of guidDigits, each in lower and in upper case.
var guidSpellings = []string{
	"02005e0300a1b2c3", "02005E0300A1B2C3", "0x02005e0300a1b2c3", "0X02005E0300A1B2C3", "0x02005E0300A1B2C3",
	"0200:5e03:00a1:b2c3", "0200:5E03:00A1:B2C3", "0200-5e03-00a1-b2c3", "0200-5E03-00A1-B2C3", "0x0200:5e03:00a1:b2c3",
	"02:00:5e:03:00:a1:b2:c3", "02:00:5E:03:00:A1:B2:C3", "02-00-5e-03-00-a1-b2-c3", "02-00-5E-03-00-A1-B2-C3",
}

func TestRead(t *testing.T) {
	const mac, uuid hwid.Digits = "02005ea1b2c3", "2b0c7a516d3e4f829a17c45e08d1f36b"
	cases := map[string]hwid.Digits{
		"02:00:5e:a1:b2:c3": mac, "02-00-5E-A1-B2-C3": mac, "0200.5ea1.b2c3": mac, "02005EA1B2C3": mac,
		"2b0c7a51-6d3e-4f82-9a17-c45e08d1f36b": uuid, "2B0C7A516D3E4F829A17C45E08D1F36B": uuid,
		"2b0c7a51_6d3e_4f82_9a17_c45e08d1f36b": uuid,
		"02005e0300A1b2c3":                     guidDigits, "1234567890123456": "1234567890123456",
		"1111:1111:1111:1111": "1111111111111111",
	}
	for _, s := range guidSpellings {
		cases[s] = guidDigits
	}
	for _, none := range []string{
		"", "0x", "00:00:00:00:00:00", "FF-FF-FF-FF-FF-FF", "0x0000000000000000", "ffff:ffff:ffff:ffff",
		"00000000-0000-0000-0000-000000000000", "02005e0300a1b2c", "02005e0300a1b2c3d", "0x02005e0300a1b2c",
		"02:00:5e:03:00:a1:b2",
		"0200:5e03-00a1:b2c3", "02:00:5e:03-00:a1:b2:c3", "0200.5e03.00a1.b2c3", "0200:5e03:00a1:b2cg", " 02005e0300a1b2c3",
		"0x02:00:5e:a1:b2:c3", "0x0x02005e0300a1b2c3", "{2b0c7a51-6d3e-4f82-9a17-c45e08d1f36b}",
		"urn:uuid:2b0c7a51-6d3e-4f82-9a17-c45e08d1f36b", "SYN-ACC-0001",
	} {
		cases[none] = ""
	}
	for text, want := range cases {
		if got := hwid.Read(text); got != want {
			t.Errorf("Read(%q) = %q, want %q", text, got, want)
		}
		if got := hwid.ReadAny(text); got != want && (want != "" || !got.Placeholder()) {
			t.Errorf("ReadAny(%q) = %q, want %q or a placeholder", text, got, want)
		}
	}
}

func TestReadAny(t *testing.T) {
	for text, want := range map[string]hwid.Digits{
		"00:00:00:00:00:00": "000000000000", "FF-FF-FF-FF-FF-FF": "ffffffffffff", "0x0000000000000000": "0000000000000000",
		"00000000-0000-0000-0000-000000000000": "00000000000000000000000000000000", "0x00:00:00:00:00:00": "", "0x": "", "": "",
	} {
		if got := hwid.ReadAny(text); got != want {
			t.Errorf("ReadAny(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestPlaceholder(t *testing.T) {
	for digits, want := range map[hwid.Digits]bool{"": true, "0": true, "ffffffffffff": true, "00000000000f": false,
		"0ffffffffffff": false, "111111111111": false, "aaaaaaaaaaaa": false} {
		if digits.Placeholder() != want {
			t.Errorf("%q is a placeholder: %v, want %v", digits, !want, want)
		}
	}
}

// Each notation reads as the number that all of them are of.
func TestNotations(t *testing.T) {
	for digits, want := range map[hwid.Digits][]string{
		"020000a1b2c3": {"02:00:00:A1:B2:C3", "02:00:00:a1:b2:c3", "02-00-00-A1-B2-C3", "02-00-00-a1-b2-c3",
			"0200.00A1.B2C3", "0200.00a1.b2c3", "020000A1B2C3", "020000a1b2c3"},
		"5f1a6c3e9b2d4e7f8a01c2d3e4f5a6b7": {
			"5F1A6C3E-9B2D-4E7F-8A01-C2D3E4F5A6B7", "5f1a6c3e-9b2d-4e7f-8a01-c2d3e4f5a6b7",
			"5F1A6C3E9B2D4E7F8A01C2D3E4F5A6B7", "5f1a6c3e9b2d4e7f8a01c2d3e4f5a6b7",
			"5F1A6C3E_9B2D_4E7F_8A01_C2D3E4F5A6B7", "5f1a6c3e_9b2d_4e7f_8a01_c2d3e4f5a6b7"},
		guidDigits: nil, "": nil, "020000A1B2C3": nil, "02:00:00:a1:": nil,
	} {
		got := digits.Notations()
		if !slices.Equal(got, want) {
			t.Errorf("the notations of %q are %q, want %q", digits, got, want)
		}
		for _, n := range got {
			if back := hwid.Read(n); back != digits {
				t.Errorf("%q reads as %q, want %q", n, back, digits)
			}
		}
	}
}

// Overwrite takes any text, and any letters and digits, as a draw of a serial number has them.
func TestOverwrite(t *testing.T) {
	for _, c := range []struct{ text, by, want string }{
		{"0x02005E0300A1B2C3", "9c63c0fe014fab2b", "0x9C63C0FE014FAB2B"}, {"AB-12", "wxyz", "WX-YZ"}, {"Ab:c", "123", "12:3"},
		{"aB:1C", "deF9", "de:F9"}, {"AB:1C", "deF9", "DE:F9"}, {"aB:1C", "deF90", "de:F9"}, {"AB:1C", "de9", ""}, {"a", "", ""},
		{"0x", "", "0x"}, {"xyz", "1", "xyz"},
		{"0Xzz1", "ab", "0Xzza"}, {"0x0x1", "ab", "0xaxb"}, {"00x1", "abc", "abxc"}, {"x1", "ab", "xa"}, // one 0x, at the start
	} {
		if got := hwid.Overwrite(c.text, c.by); got != c.want {
			t.Errorf("Overwrite(%q, %q) = %q, want %q", c.text, c.by, got, c.want)
		}
	}
}

func TestHex(t *testing.T) {
	if got := hwid.Hex("GPU-0A1b_zF\u00e9"); got != "0a1bf" {
		t.Errorf("Hex is %q", got)
	}
}

func TestWriteAs(t *testing.T) {
	const other = "9c63c0fe014fab2b"
	for _, c := range []struct {
		like   string
		digits hwid.Digits
		want   string
	}{
		{"0x02005E0300A1B2C3", other, "0x9C63C0FE014FAB2B"}, {"0X02005e0300a1b2c3", other, "0X9c63c0fe014fab2b"},
		{"0x0200:5e03:00a1:b2c3", other, "0x9c63:c0fe:014f:ab2b"}, {"0200-5E03-00A1-B2C3", other, "9C63-C0FE-014F-AB2B"},
		{"02:00:5e:03:00:a1:b2:c3", other, "9c:63:c0:fe:01:4f:ab:2b"}, {"0000000000000000", other, other},
		{"02-00-5E-A1-B2-C3", "9c63c0fe014f", "9C-63-C0-FE-01-4F"},
		{"2b0c7a51-6d3e-4f82-9a17-c45e08d1f36b", other + other, "9c63c0fe-014f-ab2b-9c63-c0fe014fab2b"},
		{"02:00:5e:a1:b2:c3", other, ""}, {"0200:5e03:00a1", other, ""}, {"SYN-ACC-0001", other, ""}, {"0x", "", ""},
		{"0200:5e03:00a1:b2c3", "9C63C0FE014FAB2B", ""}, {guidDigits, "9c63c0fe014fab2g", ""},
	} {
		if got := c.digits.WriteAs(c.like); got != c.want {
			t.Errorf("%q as %q is %q, want %q", c.digits, c.like, got, c.want)
		}
	}
}

func TestIn(t *testing.T) {
	const (
		mac, guid = "02:00:5E:a1:b2:c3", "0x0200:5e03:00a1:b2c3"
		uuid      = "2b0c7a51-6d3e-4f82-9a17-c45e08d1f36b"
	)
	one := func(digits int, before, number, after string) {
		t.Helper()
		if b, n, a := hwid.In(before+number+after, digits); b != before || n != number || a != after {
			t.Errorf("In(%q, %d) = %q, %q, %q; want %q", before+number+after, digits, b, n, a, number)
		}
		if got := hwid.ReadIn(before+number+after, digits); got != hwid.Read(number) {
			t.Errorf("ReadIn(%q, %d) = %q, want those of %q", before+number+after, digits, got, number)
		}
	}
	for _, s := range guidSpellings {
		one(16, "", s, "")
		one(16, "ACC-", s, ".")
	}
	for _, around := range [][2]string{{"", ""}, {"ACC-", ""}, {"Slot 3-1 ", ""}, {"{", "}"}, {"urn:uuid:", ""}, {"GPU-", "-1"},
		{"00000000-0000-0000-0000-000000000000 ", ""}, {mac + " ", " " + guid}} {
		one(32, around[0], uuid, around[1])
	}
	for _, around := range [][2]string{{"Port 10 ", ""}, {"eth0 ", " up"}, {"MAC: ", ""}, {"mac=", ","}, {"ACC-", ""},
		{"10-", ""}, {"", ":"}, {"up:", ":up"}, {"MAC(", ",0x1)/IPv4"}, {uuid + "/", ""}, {"\xff", "\xff"},
		{"02:00 ", " 5e:03"}} {
		one(12, around[0], mac, around[1])
		one(12, around[0], "02005ea1b2c3", around[1])
	}
	one(12, "ACC-", "02-00-5e-a1-b2-c3", "-1")
	for _, c := range []struct {
		digits int
		text   string
	}{
		{12, ""}, {12, "N/A"}, {12, "00:00:00:00:00:00"}, {32, mac}, {16, mac}, {0, mac}, {0, ""},
		{12, mac + " " + mac}, {12, mac + " 02005ea1b2c4"}, {12, "02005ea1b2c3-02005ea1b2c4"},
		{12, mac + ":03"}, {12, "03:" + mac}, {12, mac + ":" + mac}, {12, "10-02-00-5e-a1-b2-c3"},
		{12, "02:00:5e:03:00:a1:b2:c3"}, {12, "02005ea1b2c3d"}, {12, "02005e0300a1b2c3"}, {12, uuid},
		{12, mac + "x"}, {12, "x" + mac}, {12, "x02005ea1b2c3"}, {12, "\u00e9" + mac}, {12, mac + "\u00e9"},
		{12, "0x02005ea1b2c3"},
		{16, "0x0000:0000:0000:0000:0001"}, {16, "0X00-00-00-00-00-00-00-00-01"}, {12, "0x00:02:00:5e:a1:b2:c3"},
		{16, "0200:5e03:00a1:b2c3:0001"}, {16, "fe80:0000:0000:0000:0200:5e03:00a1:b2c3"}, {16, uuid},
		{32, uuid + "0"}, {32, "0" + uuid},
	} {
		if b, n, a := hwid.In(c.text, c.digits); b+n+a != "" {
			t.Errorf("In(%q, %d) = %q, %q, %q; want none", c.text, c.digits, b, n, a)
		}
		if got := hwid.ReadIn(c.text, c.digits); got != "" {
			t.Errorf("ReadIn(%q, %d) = %q, want none", c.text, c.digits, got)
		}
	}
}

// A number found is one, all that is around it is told, and another in its place is found there too.
func FuzzIn(f *testing.F) {
	for _, s := range append(guidSpellings, "Port 10 02:00:5e:a1:b2:c3", "ACC-2b0c7a51-6d3e-4f82-9a17-c45e08d1f36b",
		"a-0200.5ea1.b2c3.", "02005ea1b2c3 02005ea1b2c4", "02:00:5e:03:00:a1:b2", "\xff02005ea1b2c3",
		"0X0000:0000:0000:0000:0001") {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		for _, digits := range []int{hwid.MACDigits, hwid.GUIDDigits, hwid.UUIDDigits} {
			before, number, after := hwid.In(text, digits)
			if number == "" && before+after == "" {
				continue
			}
			if before+number+after != text || len(hwid.Read(number)) != digits {
				t.Fatalf("In(%q, %d) = %q, %q, %q", text, digits, before, number, after)
			}
			other := hwid.Digits(strings.Repeat("a", digits-1) + "1").WriteAs(number)
			if b, n, a := hwid.In(before+other+after, digits); b != before || n != other || a != after {
				t.Fatalf("In(%q, %d) = %q, %q, %q", before+other+after, digits, b, n, a)
			}
		}
	})
}

// What is written in the notation of a text reads as the number it was, and the text's own number gives the text again but for
// letters of both cases.
func FuzzRead(f *testing.F) {
	for _, s := range append(guidSpellings, "02:00:5e:a1:b2:c3", "0200.5ea1.b2c3",
		"2b0c7a51-6d3e-4f82-9a17-c45e08d1f36b", "0x", "") {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		d := hwid.Read(text)
		if d == "" {
			return
		}
		if len(d) != 12 && len(d) != 16 && len(d) != 32 || strings.Trim(string(d), "0123456789abcdef") != "" {
			t.Fatalf("Read(%q) = %q", text, d)
		}
		if back := d.WriteAs(text); !strings.EqualFold(back, text) {
			t.Errorf("%q with its own digits became %q", text, back)
		}
		other := hwid.Digits(strings.Repeat("a", len(d)-1) + "1")
		if w := other.WriteAs(text); hwid.Read(w) != other {
			t.Errorf("%q in the notation of %q became %q", other, text, w)
		}
	})
}
