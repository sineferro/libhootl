// SPDX-License-Identifier: BSD-3-Clause

package iblink

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"strings"
	"testing"
)

const (
	guid = 0x02abcdfffe000101
	body = "\x64\x40\xff\xff\x01\x00\x00\x12-hdrdata"
)

func wrap(l Local, g *Global, body string) []byte {
	return Wrap(append(make([]byte, Room, Room+len(body)+Behind), body...), l, g, guid)
}

// datagram has a size and what its header says, and zeros.
func datagram(size, words int, lane, next byte) []byte {
	b := make([]byte, size)
	if size >= localSize {
		copy(b, []byte{0x12, 0x34, lane, next, 0x56, 0x78, byte(words >> 8), byte(words)})
	}
	return b
}

func TestParse(t *testing.T) {
	for _, c := range []struct {
		name       string
		b          []byte
		body, size int // where it begins, and its size. 0 for a datagram that is refused
	}{
		{"without a global header", datagram(88, 20, 0, 2), 8, 68},
		{"with a global header", datagram(128, 30, 0, 3), 48, 68},
		{"nothing after the base header", datagram(32, 6, 0, 2), 8, 12},
		{"reserved bits of the length", datagram(88, 0xf800|20, 0, 2), 8, 68},
		{"reserved bits before what is next", datagram(88, 20, 0, 0xe), 8, 68},
		{"the longest", datagram(MaxSize, 2047, 0, 2), 8, 8176},
		{"empty", nil, 0, 0},
		{"a sender and less than a header", datagram(12, 1, 0, 2), 0, 0},
		{"more than it says", datagram(88, 19, 0, 2), 0, 0},
		{"less than it says", datagram(88, 21, 0, 2), 0, 0},
		{"IPv6 alone", datagram(88, 20, 0, 1), 0, 0},
		{"a part of the global header", datagram(52, 11, 0, 3), 0, 0},
		{"nothing after the global header", datagram(56, 12, 0, 3), 0, 0},
		{"a part of the base header", datagram(24, 4, 0, 2), 0, 0},
		{"no place for the CRC", datagram(28, 5, 0, 2), 0, 0},
		{"no command", datagram(20, 3, 0, 0), 0, 0},
		{"a command that is none", Link(8, guid), 0, 0},
		{"a command that goes on", Total(Connect, 1, guid), 0, 0},
		{"a command without its total", Link(Credit, guid), 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.body == 0 {
				if p, err := Parse(c.b); !errors.Is(err, ErrPacket) || !reflect.DeepEqual(p, Packet{}) {
					t.Fatalf("it is %+v, %v", p, err)
				}
				return
			}
			copy(c.b[c.body+2:], []byte{0x80, 0x05, 0xff, 0x00, 0x01, 0x02})
			be.PutUint64(c.b[len(c.b)-senderSize:], guid)
			p, err := Parse(c.b)
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Body) != c.size || &p.Body[0] != &c.b[c.body] {
				t.Errorf("the body has %d bytes, or is elsewhere", len(p.Body))
			}
			want := Packet{Sender: guid, Local: Local{To: 0x1234, From: 0x5678}, Words: (len(c.b) - senderSize) / 4,
				Key: 0x8005, Pair: 0x102, Body: p.Body}
			if c.body == Room {
				want.Header = c.b[8:48]
			}
			if !reflect.DeepEqual(p, want) {
				t.Errorf("it is %+v, want %+v", p, want)
			}
		})
	}
}

func TestLocal(t *testing.T) {
	l := Local{To: 0x1234, From: 0x5678, Level: 5}
	b := wrap(l, nil, body)
	want := "1234" + "00" + "52" + "5678" + "0007" + hex.EncodeToString([]byte(body)) + "00000000" + "02abcdfffe000101"
	if got := hex.EncodeToString(b); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	p, err := Parse(b)
	if err != nil || p.Local != l || string(p.Body) != body || p.Global() != nil {
		t.Errorf("%+v, %v", p, err)
	}
	l = Local{To: Permissive, From: Permissive, Managed: true}
	if b = wrap(l, nil, body); b[2] != 0xf0 {
		t.Errorf("the lane is %#x", b[2])
	}
	if p, _ := Parse(b); !p.Managed {
		t.Error("the lane is not seen")
	}
}

func TestGlobal(t *testing.T) {
	g := Global{From: GID{0: 0xfe, 15: 1}, To: GID{0: 0xff, 15: 2}, Class: 0x81, Hops: 7, Flow: 0xabcde}
	l := Local{To: 0xc001, From: 3}
	b := wrap(l, &g, body)
	want := "c001000300030011" + "681abcde" + "00141b07" + hex.EncodeToString(g.From[:]) + hex.EncodeToString(g.To[:])
	if !strings.HasPrefix(hex.EncodeToString(b), want) {
		t.Errorf("got  %x\nwant %s", b[:48], want)
	}
	p, err := Parse(b)
	if err != nil || p.Local != l || p.Global() == nil || *p.Global() != g || string(p.Body) != body {
		t.Errorf("%+v, %v", p, err)
	}
	g.Flow |= 0xfff << 20
	if over := wrap(l, &g, body); !bytes.Equal(over, b) {
		t.Error("a flow of more than 20 bits is in the class")
	}
}

func TestWrapInPlace(t *testing.T) {
	for _, g := range []*Global{nil, {}} {
		room := append(bytes.Repeat([]byte{0xee}, Room), body...)
		b := append(make([]byte, 0, len(room)+Behind), room...)
		got := Wrap(b, Local{To: 1, From: 2}, g, guid)
		if want := wrap(Local{To: 1, From: 2}, g, body); !bytes.Equal(got, want) {
			t.Errorf("what was there before is in\n%x, want\n%x", got, want)
		}
		if p, _ := Parse(got); &p.Body[0] != &b[Room] {
			t.Error("the body was copied")
		}
	}
}

func TestLink(t *testing.T) {
	if got := hex.EncodeToString(Link(Shutdown, guid)); got != "ffff0000ffff000300000005"+"02abcdfffe000101" {
		t.Error(got)
	}
	if got := hex.EncodeToString(Total(Credit, 0x1234, guid)); got != "ffff0000ffff000500000007"+"0000000000001234"+
		"02abcdfffe000101" {
		t.Error(got)
	}
}

func TestManagement(t *testing.T) {
	mad := []byte(strings.Repeat("mad!", MADSize/4))
	for pair, lane := range map[uint32]byte{0: 0xf0, 1: 0} {
		b := Management(7, 9, pair, mad, guid)
		p, err := Parse(b)
		if err != nil || p.Local != (Local{To: 7, From: 9, Managed: pair == 0}) || p.Pair != pair || p.Key != 0xffff ||
			p.Sender != guid || p.Command != 0 {
			t.Fatalf("it is %+v, %v", p, err)
		}
		if got, from := p.MAD(); !bytes.Equal(got, mad) || from != pair {
			t.Errorf("the datagram is %q, from %d", got, from)
		}
		if b[2] != lane || b[localSize] != 0x64 {
			t.Errorf("the lane is %x, and the opcode %x", b[2], b[localSize])
		}
		// Queue pair 1 has a Q_Key that everybody knows.
		if key := be.Uint32(b[20:]); pair == 1 && key != 0x80010000 || pair == 0 && key != 0 {
			t.Errorf("the Q_Key of pair %d is %x", pair, key)
		}
	}
	for _, p := range []Packet{{Pair: 2, Body: make([]byte, 276)}, {Pair: 1, Body: make([]byte, 272)}, {}} {
		if mad, _ := p.MAD(); mad != nil {
			t.Errorf("%d bytes to %d are a management datagram", len(p.Body), p.Pair)
		}
	}
}

func TestIsGroup(t *testing.T) {
	for lid, want := range map[uint16]bool{0: false, 0xbfff: false, Multicast: true, 0xfffe: true, Permissive: false} {
		if IsGroup(lid) != want {
			t.Errorf("%#x: %v", lid, !want)
		}
	}
}

func TestCounted(t *testing.T) {
	for name, c := range map[string]struct {
		b    []byte
		want uint64
	}{
		"data":              {wrap(Local{}, nil, body), 28},
		"with an address":   {wrap(Local{}, &Global{}, body), 68},
		"the first of data": {wrap(Local{}, nil, "\x64\x40\xff\xff\xff\x00\x00\x02-hdr"), 24},
		"pair 0":            {wrap(Local{}, nil, "\x64\x40\xff\xff\xff\x00\x00\x00-hdr"), 0},
		"pair 1":            {wrap(Local{}, &Global{}, "\x64\x40\xff\xff\xff\x00\x00\x01-hdr"), 0},
		"pair 65536":        {wrap(Local{}, nil, "\x64\x40\xff\xff\x00\x01\x00\x00-hdr"), 24},
		"a command":         {Link(Connect, 1<<40), 0},
		"a total":           {Total(Waits, 1<<40, guid), 0},
	} {
		if got := Counted(c.b); got != c.want {
			t.Errorf("%s counts %d, want %d", name, got, c.want)
		}
	}
	for _, g := range []*Global{nil, {}} {
		if got, want := Size(g != nil, len(body)), Counted(wrap(Local{}, g, body)); got != want {
			t.Errorf("%d bytes are to be sent, and %d count", got, want)
		}
	}
}

func TestVersions(t *testing.T) {
	b := wrap(Local{}, nil, body)
	b[2] |= 3
	var other VersionError
	if p, err := Parse(b); !errors.As(err, &other) || other != 3 || !reflect.DeepEqual(p, Packet{}) {
		t.Errorf("%+v, %v", p, err)
	}
	if text := other.Error(); !strings.Contains(text, "but of version 3") {
		t.Error(text)
	}
}

// The datagrams of the file are read as it says, and written again as they are. Readers in other languages take the file too.
func TestDatagrams(t *testing.T) {
	file, err := os.ReadFile("testdata/datagrams.txt")
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for record := range strings.SplitSeq(string(file), "\n\n") {
		of := map[string]string{}
		for line := range strings.Lines(record) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), ": ")
			of[key] += value
		}
		name, is := of["name"], of["is"]
		if name == "" {
			continue // the comment at the top
		}
		b, err := hex.DecodeString(of["hex"])
		if err != nil {
			t.Fatal(name, err)
		}
		kind, _, _ := strings.Cut(is, " ")
		kinds[kind]++
		p, err := Parse(b)
		got, again := "", b
		var other VersionError
		switch {
		case errors.As(err, &other):
			got = "another version"
		case err != nil:
			got = "none"
		case p.Command == Waits || p.Command == Credit:
			got = fmt.Sprintf("command %x bytes %016x guid %016x", uint32(p.Command), p.Total, p.Sender)
			again = Total(p.Command, p.Total, p.Sender)
		case p.Command != 0:
			got = fmt.Sprintf("command %x guid %016x", uint32(p.Command), p.Sender)
			again = Link(p.Command, p.Sender)
		default:
			got = fmt.Sprintf("packet to %04x from %04x key %04x pair %06x guid %016x", p.To, p.From, p.Key, p.Pair, p.Sender)
			again = Wrap(append(make([]byte, Room), p.Body...), p.Local, p.Global(), p.Sender)
			if mad, _ := p.MAD(); mad != nil && !bytes.Equal(Management(p.To, p.From, p.Pair, mad, p.Sender), b) {
				t.Errorf("%s: it is not what Management writes", name)
			}
		}
		if got != is {
			t.Errorf("%s: it is %q, want %q", name, got, is)
		}
		if !bytes.Equal(again, b) {
			t.Errorf("%s: it is written as\n%x, want\n%x", name, again, b)
		}
	}
	if want := map[string]int{"command": 8, "packet": 5, "another": 2, "none": 8}; !maps.Equal(kinds, want) {
		t.Errorf("the file has %v, want %v", kinds, want)
	}
}

func TestParseTakesNoMemory(t *testing.T) {
	b := wrap(Local{}, &Global{}, body)
	if n := testing.AllocsPerRun(100, func() { Parse(b) }); n != 0 {
		t.Errorf("it allocates %v times", n)
	}
}

func FuzzParse(f *testing.F) {
	file, err := os.ReadFile("testdata/datagrams.txt")
	if err != nil {
		f.Fatal(err)
	}
	for record := range strings.SplitSeq(string(file), "\n\n") {
		var digits strings.Builder
		for line := range strings.Lines(record) {
			if part, is := strings.CutPrefix(strings.TrimSpace(line), "hex: "); is {
				digits.WriteString(part)
			}
		}
		if b, err := hex.DecodeString(digits.String()); err == nil {
			f.Add(b)
		}
	}
	f.Add(wrap(Local{}, &Global{}, body))
	f.Add(datagram(56, 12, 0, 3))
	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := Parse(b)
		if err != nil {
			return
		}
		var again []byte
		switch {
		case p.Command == Waits || p.Command == Credit:
			again = Total(p.Command, p.Total, p.Sender)
		case p.Command != 0:
			again = Link(p.Command, p.Sender)
		default:
			again = Wrap(append(make([]byte, Room), p.Body...), p.Local, p.Global(), p.Sender)
			if want := Size(p.Header != nil, len(p.Body)); p.Pair > 1 && Counted(b) != want || p.Pair <= 1 && Counted(b) != 0 {
				t.Errorf("%x counts %d", b, Counted(b))
			}
		}
		if mad, _ := p.MAD(); mad != nil && len(mad) != MADSize {
			t.Errorf("a management datagram has %d bytes", len(mad))
		}
		q, err := Parse(again)
		if err != nil || len(again) != len(b) || q.Words != p.Words {
			t.Fatalf("%x is written as %x, %v", b, again, err)
		}
		if p.Command != 0 { // whose local header may say anything
			p.Local = q.Local
		}
		if g, h := p.Global(), q.Global(); g != nil && *g != *h {
			t.Errorf("the global header %+v is written as %+v", g, h)
		}
		p.Header, q.Header = nil, nil // which has what nobody needs in it too
		if !reflect.DeepEqual(p, q) {
			t.Errorf("%+v is written as %+v", p, q)
		}
	})
}
