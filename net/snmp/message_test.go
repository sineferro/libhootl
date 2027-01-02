// SPDX-License-Identifier: BSD-3-Clause

package snmp

import (
	"bytes"
	"encoding/hex"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func fromHex(s string) []byte {
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		panic(err)
	}
	return b
}

// encode writes a message with its bindings.
func encode(community string, p pdu) ([]byte, error) {
	var list []byte
	for _, b := range p.bindings {
		var err error
		if list, err = appendBinding(list, b); err != nil {
			return nil, err
		}
	}
	return encodeMessage([]byte(community), p, list), nil
}

// asks returns bindings of names alone.
func asks(oids ...OID) (bindings []Binding) {
	for _, o := range oids {
		bindings = append(bindings, Binding{OID: o})
	}
	return bindings
}

func set(o OID, v Value) Binding { return Binding{OID: o, Value: v} }

// Messages as gosnmp 1.47.0, which shares no code with this package, wrote them with SnmpEncodePacket.
var messages = []struct {
	name      string
	wire      string
	community string
	want      pdu
}{
	{"get", "302602010104067075626c6963a019020101020100020100300e300c06082b060102010101000500", "public",
		pdu{kind: pduGet, requestID: 1, bindings: asks(OID{1, 3, 6, 1, 2, 1, 1, 1, 0})}},
	{"next", "302802010104067075626c6963a11b0201010201000201003010300506012b0500300706038837030500", "public",
		pdu{kind: pduNext, requestID: 1, bindings: asks(OID{1, 3}, OID{2, 999, 3})}},
	{"bulk", "303802010104067075626c6963a52b0201010201010202012c301f300d06092b0601040181fd59010500" +
		"300e060a2b060104018fffffff7f0500", "public",
		pdu{kind: pduBulk, requestID: 1, status: 1, index: 300,
			bindings: asks(OID{1, 3, 6, 1, 4, 1, 32473, 1}, OID{1, 3, 6, 1, 4, 1, math.MaxUint32})}},
	{"set", "3051020101040770726976617465a3430201010201000201003038300806022b010202ff7f300806022b0204026f6e" +
		"300906022b0306032b0601300a06022b044004c0000207300b06022b05420500ffffffff", "private",
		pdu{kind: pduSet, requestID: 1, bindings: []Binding{
			set(OID{1, 3, 1}, Integer(-129)), set(OID{1, 3, 2}, Text("on")), set(OID{1, 3, 3}, ObjectID(OID{1, 3, 6, 1})),
			set(OID{1, 3, 4}, Address([4]byte{192, 0, 2, 7})), set(OID{1, 3, 5}, Gauge(math.MaxUint32)),
		}}},
	{"response", "3082015c02010104067075626c6963a282014d02010102010002010030820140" +
		"300a06022b0102047fffffff300a06022b02020480000000300806022b0302020080300706022b04410100" +
		"300806022b0543020080300f06022b06460900ffffffffffffffff3081cf06022b070481c8" + strings.Repeat("00", 200) +
		"300606022b088000300606022b098100300606022b0a8200300606022b0b0500300606022b0c0400", "public",
		pdu{kind: pduResponse, requestID: 1, bindings: []Binding{
			set(OID{1, 3, 1}, Integer(math.MaxInt32)), set(OID{1, 3, 2}, Integer(math.MinInt32)), set(OID{1, 3, 3}, Integer(128)),
			set(OID{1, 3, 4}, Counter(0)), set(OID{1, 3, 5}, Ticks(128)), set(OID{1, 3, 6}, Counter64(math.MaxUint64)),
			set(OID{1, 3, 7}, Text(string(make([]byte, 200)))),
			set(OID{1, 3, 8}, NoSuchObject),
			set(OID{1, 3, 9}, NoSuchInstance), set(OID{1, 3, 10}, EndOfView),
			set(OID{1, 3, 11}, Null), set(OID{1, 3, 12}, Text("")),
		}}},
}

func TestMessage(t *testing.T) {
	for _, c := range messages {
		t.Run(c.name, func(t *testing.T) {
			b := fromHex(c.wire)
			community, p, err := decodeMessage(b)
			if err != nil || string(community) != c.community || !reflect.DeepEqual(p, c.want) {
				t.Errorf("read %q, %+v, %v, want %+v", community, p, err, c.want)
			}
			if got, err := encode(c.community, c.want); err != nil || !bytes.Equal(got, b) {
				t.Errorf("wrote %x, %v, want %x", got, err, b)
			}
			for n := range b {
				if _, _, err := decodeMessage(b[:n]); !errors.Is(err, errMalformed) {
					t.Errorf("the first %d bytes: %v, want malformed", n, err)
				}
			}
		})
	}
}

// element writes an element of the parts of its content.
func element(tag byte, parts ...[]byte) []byte {
	return appendElement(nil, tag, slices.Concat(parts...))
}

// message is a get with one binding of the content given, which follows the name 1.3.
func message(value string) []byte {
	binding := element(tagSequence, fromHex("06012b"), fromHex(value))
	return get(element(tagSequence, binding))
}

// get is a get whose list of bindings is given, with its tag and length.
func get(list []byte) []byte { return carry(pduGet, list) }

// carry is a message of a PDU with a list of bindings.
func carry(kind byte, list []byte) []byte {
	body := element(kind, fromHex("020101 020100 020100"), list)
	return element(tagSequence, fromHex("020101 0400"), body)
}

// named is a get of one binding with the content of a name.
func named(name string) []byte {
	return get(element(tagSequence, element(tagSequence, element(tagObjectID, fromHex(name)), fromHex("0500"))))
}

var broken = []struct {
	name string
	wire []byte
	want error
}{
	{"indefinite length", fromHex("3080 020101 0400 0000"), errMalformed},
	// Read as a length of 128, this would be a text.
	{"indefinite length before 128 bytes", message("0480" + strings.Repeat("00", 128)), errMalformed},
	{"a length of five bytes", fromHex("30850000000000"), errMalformed},
	{"a length past the end", fromHex("3084ffffffff00"), errMalformed},
	{"a tag of two bytes", fromHex("1f8100 00"), errMalformed},
	{"bytes after the message", append(message("0500"), 0), errMalformed},
	{"bytes after the PDU", element(tagSequence, fromHex("020101 0400 a000 00")), errMalformed},
	{"no sequence", fromHex("3100"), errMalformed},
	{"an empty integer", message("0200"), errMalformed},
	{"an integer of 5 bytes", message("02050100000000"), errMalformed},
	{"a gauge over 32 bits", message("42050100000000"), errMalformed},
	{"a counter64 over 64 bits", message("4609010000000000000000"), errMalformed},
	{"an empty counter", message("4100"), errMalformed},
	{"an address of 3 bytes", message("4003010203"), errMalformed},
	{"a null with content", message("050100"), errMalformed},
	{"an exception with content", message("820100"), errMalformed},
	{"a type of no meaning", message("440100"), errMalformed},
	{"a value that is an empty OID", message("0600"), errMalformed},
	{"two values", message("0500 0500"), errMalformed},
	{"an empty name", named(""), errMalformed},
	{"a part with a leading zero", named("2b8001"), errMalformed},
	{"a part that does not end", named("2b81"), errMalformed},
	{"a part over 32 bits", named("2b 9080808000"), errMalformed},
	{"a name of 129 parts", named("2b" + strings.Repeat("01", 127)), errMalformed},
	{"version 1", element(tagSequence, fromHex("020100 0400 a000")), errUnserved},
	{"version 3", element(tagSequence, fromHex("020103 3000")), errUnserved},
	{"a trap", element(tagSequence, fromHex("020101 0400 a700")), errUnserved},
}

func TestBroken(t *testing.T) {
	for _, c := range broken {
		t.Run(c.name, func(t *testing.T) {
			if _, _, err := decodeMessage(c.wire); !errors.Is(err, c.want) {
				t.Errorf("%x: %v, want %v", c.wire, err, c.want)
			}
		})
	}
}

// Forms that are longer than need be are read, as RFC 3417 allows them for lengths and some write numbers.
func TestLongForms(t *testing.T) {
	for _, c := range []struct {
		name, value string
		want        Value
	}{
		{"a length of four bytes", "04840000000161", Text("a")},
		{"a gauge without its leading zero", "4204ffffffff", Gauge(math.MaxUint32)},
		{"a counter64 without its leading zero", "4608ffffffffffffffff", Counter64(math.MaxUint64)},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, p, err := decodeMessage(message(c.value))
			if err != nil || !reflect.DeepEqual(p.bindings, []Binding{set(OID{1, 3}, c.want)}) {
				t.Errorf("read %+v, %v, want %+v", p.bindings, err, c.want)
			}
		})
	}
}

func TestMostBindings(t *testing.T) {
	list := func(n int) []byte { return element(tagSequence, bytes.Repeat(fromHex("3005 06012b 0500"), n)) }
	if _, p, err := decodeMessage(get(list(128))); err != nil || len(p.bindings) != 128 {
		t.Errorf("128 bindings: %d, %v", len(p.bindings), err)
	}
	// What is over is refused, and the rest of the PDU is there to answer with.
	if _, p, err := decodeMessage(get(list(129))); !errors.Is(err, errTooMany) || p.requestID != 1 || p.bindings != nil {
		t.Errorf("129 bindings: %+v, %v", p, err)
	}
	if _, p, err := decodeMessage(carry(pduResponse, list(129))); err != nil || len(p.bindings) != 129 {
		t.Errorf("129 bindings of a response: %d, %v", len(p.bindings), err)
	}
}

func TestUnwritable(t *testing.T) {
	long := make(OID, 129)
	long[0] = 1
	for name, b := range map[string]Binding{
		"a name of one part":       {OID: OID{1}},
		"a first part over 2":      {OID: OID{3, 1}},
		"a second part over 39":    {OID: OID{1, 40}},
		"a second part too large":  {OID: OID{2, math.MaxUint32 - 79}},
		"a name of 129 parts":      {OID: long},
		"an object id of no parts": set(OID{1, 3}, ObjectID(nil)),
		"a kind that there is not": set(OID{1, 3}, Value{kind: KindEndOfView + 1}),
	} {
		if _, err := appendBinding(nil, b); !errors.Is(err, ErrValue) {
			t.Errorf("%s: %v, want ErrValue", name, err)
		}
	}
}

// What is read can be written, and what is written is read as the same.
func FuzzDecode(f *testing.F) {
	for _, c := range messages {
		f.Add(fromHex(c.wire))
	}
	for _, c := range broken {
		f.Add(c.wire)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		community, p, err := decodeMessage(b)
		if err != nil {
			return
		}
		again, err := encode(string(community), p)
		if err != nil {
			t.Fatalf("read %+v, which cannot be written: %v", p, err)
		}
		community2, p2, err := decodeMessage(again)
		if err != nil || !bytes.Equal(community, community2) || !reflect.DeepEqual(p, p2) {
			t.Errorf("%x read as %+v, and written and read as %+v, %v", b, p, p2, err)
		}
	})
}
