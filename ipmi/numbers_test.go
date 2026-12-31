// SPDX-License-Identifier: BSD-3-Clause

package ipmi

import (
	"bytes"
	"errors"
	"reflect"
	"testing"
)

func TestSessionless(t *testing.T) {
	for c, want := range map[Command]bool{{NetFnApp, 0x38}: true, {NetFnApp, 0x54}: true, {NetFnApp, 0x37}: true,
		{NetFnApp, 0x01}: false, {NetFnApp, 0x3b}: false, {NetFnStorage, 0x37}: false,
		{NetFnStorage, 0x38}: false} {
		if got := c.Sessionless(); got != want {
			t.Errorf("%+v: %v, want %v", c, got, want)
		}
	}
}

func TestIsRequest(t *testing.T) {
	for fn, want := range map[uint8]bool{0: true, 0x2e: true, 0x3e: true, 0x3f: false, 7: false, 0x40: false} {
		if got := IsRequest(fn); got != want {
			t.Errorf("0x%02x: %v, want %v", fn, got, want)
		}
	}
}

func TestGroupOf(t *testing.T) {
	for _, c := range []struct {
		netFn uint8
		data  []byte
		want  []byte
		ok    bool
	}{
		{NetFnApp, []byte{1, 2}, nil, true}, {NetFnApp, nil, nil, true},
		{NetFnGroup, []byte{BodyRedfish, 2}, []byte{BodyRedfish}, true}, {NetFnGroup, nil, nil, false},
		{NetFnOEMGroup, []byte{1, 2, 3, 4}, []byte{1, 2, 3}, true}, {NetFnOEMGroup, []byte{1, 2}, nil, false},
	} {
		if got, ok := GroupOf(c.netFn, c.data); ok != c.ok || !bytes.Equal(got, c.want) {
			t.Errorf("0x%02x of % x: % x, %v", c.netFn, c.data, got, ok)
		}
	}
}

func TestIsBootOption(t *testing.T) {
	for parameter, want := range map[uint8]bool{0: true, 7: true, 8: false, 95: false, 96: true, 127: true, 128: false} {
		if got := IsBootOption(parameter); got != want {
			t.Errorf("%d: %v, want %v", parameter, got, want)
		}
	}
}

func TestParseAnswer(t *testing.T) {
	r := Request{NetFn: NetFnApp, LUN: 2, Command: 1}
	for _, c := range []struct {
		name string
		b    []byte
		want Answer
		err  error
	}{
		{"with data", []byte{0x1e, 1, 0xc1, 5, 6}, Answer{0xc1, []byte{5, 6}}, nil},
		{"without", []byte{0x1e, 1, 0}, Answer{0, []byte{}}, nil},
		{"from another LUN", []byte{0x1c, 1, 0}, Answer{0, []byte{}}, nil},
		{"without a completion code", []byte{0x1e, 1}, Answer{}, ErrMalformed},
		{"to another function", []byte{0x22, 1, 0}, Answer{}, ErrMalformed},
		{"to another command", []byte{0x1e, 2, 0}, Answer{}, ErrMalformed},
		{"nothing", nil, Answer{}, ErrMalformed},
	} {
		if got, err := r.ParseAnswer(c.b); !errors.Is(err, c.err) || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
	}
}

func TestRequest(t *testing.T) {
	r := Request{NetFn: NetFnApp, LUN: 2, Command: 1, Data: []byte{9}}
	if got := r.Bytes(); !bytes.Equal(got, []byte{0x1a, 1, 9}) {
		t.Errorf("the request is % x", got)
	}
	if got := r.AnswerBytes(Answer{0xc1, []byte{5, 6}}); !bytes.Equal(got, []byte{0x1e, 1, 0xc1, 5, 6}) {
		t.Errorf("the answer is % x", got)
	}
	r.LUN = 0x22 // of which two bits have room
	if got := r.Bytes()[0]; got != 0x1a {
		t.Errorf("the request begins with %#x", got)
	}
	if got := r.AnswerBytes(Answer{})[0]; got != 0x1e {
		t.Errorf("the answer begins with %#x", got)
	}
}

func FuzzParseRequest(f *testing.F) {
	for _, b := range [][]byte{nil, {0x18}, {0x18, 1}, {0x1a, 1, 9}, {0xff, 0xff, 0}} {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		r, err := ParseRequest(b)
		if len(b) < 2 {
			if !errors.Is(err, ErrMalformed) {
				t.Fatalf("% x: %v", b, err)
			}
			return
		}
		if err != nil || !bytes.Equal(r.Bytes(), b) {
			t.Fatalf("% x reads as %+v, %v", b, r, err)
		}
	})
}

func FuzzParseAnswer(f *testing.F) {
	for _, b := range [][]byte{nil, {0x1c, 1}, {0x1c, 1, 0}, {0x1c, 1, 0xc1, 9}, {0x20, 1, 0}} {
		f.Add(uint8(NetFnApp), uint8(0), uint8(1), b)
	}
	f.Fuzz(func(t *testing.T, netFn, lun, command uint8, b []byte) {
		r := Request{NetFn: netFn & 0x3e, LUN: lun & 3, Command: command}
		a, err := r.ParseAnswer(b)
		if err != nil {
			if !errors.Is(err, ErrMalformed) {
				t.Fatalf("% x: %v", b, err)
			}
			return
		}
		r.LUN = b[0] & 3 // which ParseAnswer does not look at
		if got := r.AnswerBytes(a); !bytes.Equal(got, b) {
			t.Fatalf("% x reads as %+v, which is % x", b, a, got)
		}
	})
}

var vlans = []struct {
	data []byte
	vlan VLAN
}{
	{[]byte{0x12, 0x84}, VLAN{1042, true}}, {[]byte{0x12, 4}, VLAN{1042, false}}, {[]byte{0, 0}, VLAN{}},
	{[]byte{0xfe, 0x8f}, VLAN{maxVLAN, true}},
}

func TestVLAN(t *testing.T) {
	for _, c := range vlans {
		if got, err := ParseVLAN(c.data); err != nil || got != c.vlan {
			t.Errorf("% x reads as %+v, %v", c.data, got, err)
		}
		if got, err := c.vlan.MarshalBinary(); err != nil || !bytes.Equal(got, c.data) {
			t.Errorf("%+v is % x, %v", c.vlan, got, err)
		}
	}
	for name, data := range map[string][]byte{"none turned on": {0, 0x80}, "past the last": {0xff, 0x8f},
		"a reserved bit": {1, 0x90}, "a byte": {1}, "three": {1, 0, 0}} {
		if _, err := ParseVLAN(data); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := (VLAN{ID: maxVLAN + 1}).MarshalBinary(); !errors.Is(err, ErrValue) {
		t.Errorf("past the last: %v", err)
	}
}

func FuzzParseVLAN(f *testing.F) {
	for _, c := range vlans {
		f.Add(c.data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		v, err := ParseVLAN(data)
		if err != nil {
			return
		}
		if again, err := v.MarshalBinary(); err != nil || !bytes.Equal(again, data) {
			t.Fatalf("% x reads as %+v, which is % x, %v", data, v, again, err)
		}
	})
}
