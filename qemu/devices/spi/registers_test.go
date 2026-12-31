// SPDX-License-Identifier: BSD-3-Clause

package spi

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The layouts of the tests, of parts that are invented.
var (
	plain = Layout{Read: 0x52, Write: 0x57, Address: 1, Idle: 0xee}
	long  = Layout{Read: 0x0a, Write: 0x0c, Address: 3, Dummy: 2}
	fixed = Layout{Read: 0x52, Write: 0x57, Address: 1, Dummy: 1, Fixed: true, Idle: 0xee}
	wide  = Layout{Read: 0x52, Write: 0x57, Address: 4, Idle: 0xee}
)

// registers is a part with registers at both ends of its addresses and two in between.
func registers(t testing.TB, l Layout, written func(uint32, byte)) *Registers {
	t.Helper()
	last := ^uint32(0) >> (32 - 8*l.Address)
	r, err := NewRegisters(l, map[uint32]Register{0: {Value: 1}, last: {Value: 0x7f}, 0x10: {Value: 0xa0, Writable: 0x0f},
		0x11: {Value: 0xb0, Writable: 0xff}}, written)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type step struct{ script, want string }

type part struct {
	name   string
	layout Layout
	steps  []step
}

func parts() []part {
	return []part{
		{"a read", plain, []step{
			{"s 52 10 ff d", "ee ee a0"},
			{"s 52 10 00 00 00 d", "ee ee a0 b0 ee"}, // and an address without a register
			{"s 52 ff 00 00 d", "ee ee 7f 01"},       // after the last register comes the first
		}},
		{"a write", plain, []step{
			{"s 57 10 5c 12 d", "ee ee ee ee"},
			{"s 52 10 00 00 d", "ee ee ac 12"}, // only the bits that can be written
			{"s 57 00 ff ff d s 52 00 00 00 d", "ee ee ee ee ee ee 01 ee"},
			{"s 57 ff 00 d s 52 ff 00 d", "ee ee ee ee ee 7f"},
		}},
		{"a part with dummy bytes", long, []step{
			{"s 0a 00 00 10 00 00 00 00 d", "00 00 00 00 00 00 a0 b0"},
			{"s 0c 00 00 11 34 d", "00 00 00 00 00"}, // a write has none
			{"s 0a 00 00 11 00 00 00 d", "00 00 00 00 00 00 34"},
			{"s 0a 01 00 10 00 00 00 d", "00 00 00 00 00 00 00"}, // all bytes of an address count
			{"s 0a ff ff ff 00 00 00 00 d", "00 00 00 00 00 00 7f 01"},
		}},
		{"a part whose address stays", fixed, []step{
			{"s 52 10 00 00 00 d", "ee ee ee a0 a0"},
			{"s 57 11 01 02 d s 52 11 00 00 d", "ee ee ee ee ee ee ee 02"},
			{"s 52 12 00 00 d", "ee ee ee ee"},
		}},
		{"a part with addresses of four bytes", wide, []step{
			{"s 52 ff ff ff ff 00 00 d", "ee ee ee ee ee 7f 01"},
		}},
		{"what is no transaction of the part", plain, []step{
			{"s 53 10 00 00 d", "ee ee ee ee"},
			{"s d s 52 d s 52 10 d s 57 d s 57 10 d", "ee ee ee ee ee ee"},
			{"s 52 10 00 d", "ee ee a0"},
			{"s 52", "ee"}, // the connection is lost here
			{"s 57 11 01 d", "ee ee ee"},
			{"s 52 11 00 d", "ee ee 01"},
		}},
	}
}

func answers(t *testing.T, r *Registers, when, script, want string) {
	t.Helper()
	if got, err := play(t, r, frames(t, script)); got != strings.ReplaceAll(want, " ", "") || err != nil {
		t.Errorf("%s: %q is answered by %s (%v), want %s", when, script, got, err, want)
	}
}

func TestRegisters(t *testing.T) {
	for _, p := range parts() {
		t.Run(p.name, func(t *testing.T) {
			r := registers(t, p.layout, nil)
			for i, s := range p.steps {
				answers(t, r, fmt.Sprint("step ", i), s.script, s.want)
			}
		})
	}
}

func TestNewRegisters(t *testing.T) {
	for name, c := range map[string]struct {
		layout Layout
		at     uint32
		says   string // "" if the part can be
	}{
		"the last address of one byte":     {plain, 0xff, ""},
		"an address too long":              {plain, 0x100, "0x100"},
		"an address too long for three":    {long, 1 << 24, "0x1000000"},
		"one command for both":             {Layout{Read: 1, Write: 1, Address: 1}, 0, "same command"},
		"no address":                       {Layout{Read: 1}, 0, "0 bytes"},
		"an address of five bytes":         {Layout{Read: 1, Address: 5}, 0, "5 bytes"},
		"fewer dummy bytes than there are": {Layout{Read: 1, Address: 1, Dummy: -1}, 0, "-1 dummy"},
	} {
		t.Run(name, func(t *testing.T) {
			r, err := NewRegisters(c.layout, map[uint32]Register{c.at: {}}, nil)
			if c.says == "" && (r == nil || err != nil) {
				t.Errorf("no part: %v", err)
			}
			if c.says != "" && (r != nil || err == nil || !strings.Contains(err.Error(), c.says)) {
				t.Errorf("a part: %v, and the error %v, want one with %q", r != nil, err, c.says)
			}
		})
	}
	t.Run("the caller's map stays the caller's", func(t *testing.T) {
		regs := map[uint32]Register{0x10: {Value: 1, Writable: 0xff}}
		r, err := NewRegisters(plain, regs, nil)
		if err != nil {
			t.Fatal(err)
		}
		regs[0x10] = Register{Value: 2}
		answers(t, r, "after the map changed", "s 52 10 00 d s 57 10 03 d", "ee ee 01 ee ee ee")
		if regs[0x10].Value != 2 {
			t.Error("a write of the firmware changed the caller's map")
		}
	})
}

func TestSet(t *testing.T) {
	r := registers(t, plain, func(at uint32, v byte) { t.Errorf("told of a write of %#x to %#x", v, at) })
	if !r.Set(0x10, 0x55, 0x66) || !r.SetBits(0x11, 0x0f, 0xf9) || !r.Set(0, 9) {
		t.Fatal("a register that is there cannot be set")
	}
	if r.Set(0x11, 1, 2) || r.SetBits(0x12, 1, 1) {
		t.Error("a register that is not there was set")
	}
	if _, ok := r.Get(0x12); ok {
		t.Error("a register that is not there has a value")
	}
	if v, ok := r.Get(0x11); v != 0x69 || !ok {
		t.Errorf("the register holds %#x, %v", v, ok)
	}
	answers(t, r, "set", "s 52 10 00 00 00 d s 52 00 00 d", "ee ee 55 69 ee ee ee 09")
}

// exchange sends bytes in a transaction that is under way.
func exchange(r *Registers, sent ...byte) (got []byte) {
	for _, b := range sent {
		got = append(got, r.Exchange(b))
	}
	return got
}

// A number that stands in several registers is read whole. A register that is read again and again shows each change.
func TestSetWithinARead(t *testing.T) {
	for name, c := range map[string]struct {
		layout Layout
		begins []byte
		want   []byte
	}{
		"from register to register": {plain, []byte{0x52, 0x10}, []byte{0xa0, 0xb0}},
		"the same register":         {fixed, []byte{0x52, 0x10, 0}, []byte{0xa0, 0x02}},
	} {
		t.Run(name, func(t *testing.T) {
			r := registers(t, c.layout, nil)
			r.Select()
			exchange(r, c.begins...)
			got := exchange(r, 0)
			r.Set(0x10, 1, 1)
			r.Set(0x10, 2, 2)
			if got = append(got, exchange(r, 0)...); !slices.Equal(got, c.want) {
				t.Errorf("read % x, want % x", got, c.want)
			}
			r.Deselect()
			r.Select()
			if got := exchange(r, append(slices.Clone(c.begins), 0)...); got[len(got)-1] != 2 {
				t.Errorf("the next read gave % x", got)
			}
		})
	}
}

// The function is told what each register holds after a write, and may change the part there and then.
func TestWritten(t *testing.T) {
	var r *Registers
	var told []string
	r = registers(t, plain, func(at uint32, v byte) {
		told = append(told, fmt.Sprintf("%x=%02x", at, v))
		if held, _ := r.Get(at); held != v {
			t.Errorf("told of %#x, and the register holds %#x", v, held)
		}
		r.SetBits(0x11, 0x80, 0) // a bit that clears itself
	})
	answers(t, r, "written", "s 57 10 ff 81 77 d s 57 10 0f d s 57 00 05 d", "ee ee ee ee ee ee ee ee ee ee ee")
	if want := []string{"10=af", "11=81", "10=af"}; !slices.Equal(told, want) {
		t.Errorf("told of %q, want %q", told, want)
	}
	answers(t, r, "after it", "s 52 11 00 d", "ee ee 01")
}

func TestSetSilent(t *testing.T) {
	r := registers(t, plain, func(uint32, byte) { t.Error("a silent part took a write") })
	r.SetSilent(true)
	answers(t, r, "silent", "s 52 10 00 d s 57 10 0f d", "ee ee ee ee ee ee")
	r.Set(0x10, 0x33)
	r.Select()
	r.SetSilent(false)
	if got := exchange(r, 0x52, 0x10, 0); !slices.Equal(got, []byte{0xee, 0xee, 0xee}) {
		t.Errorf("a part that listens again within a transaction answers % x", got)
	}
	r.Deselect()
	answers(t, r, "again", "s 52 10 00 d", "ee ee 33")
}

// The program changes both registers of a pair while the firmware reads them.
func TestSetWhileServed(t *testing.T) {
	r := registers(t, plain, nil)
	r.Set(0x10, 0, 0)
	var gs sync.WaitGroup
	gs.Go(func() {
		for i := range 500 {
			r.Set(0x10, byte(i), byte(i))
		}
	})
	for range 500 {
		r.Select()
		if got := exchange(r, 0x52, 0x10, 0, 0); got[2] != got[3] {
			t.Fatalf("a read gave % x, of two moments", got)
		}
		r.Deselect()
	}
	gs.Wait()
}
