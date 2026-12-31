// SPDX-License-Identifier: BSD-3-Clause

package configspace

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

var full = Description{
	Vendor: 0x15b3, Device: 0x1021, SubsystemVendor: 0x15b3, Subsystem: 0x40, Revision: 1, Class: 0x020000,
	BARs: []BAR{{32 << 20, true, true}, {}, {Size: 16 << 10}}, Vectors: 64, Table: Place{0, 0x2000}, Pending: Place{2, 0x3000},
	Speed: 5, Width: 16, Serial: 0x0011223344556677,
	VPD:            VPD("A card", []Field{{"PN", "P-1"}, {"SN", "S-1"}}),
	VendorSpecific: &VendorSpecific{Size: 0x18, Registers: &gateway{}},
	VFs:            &VFs{Count: 8, Device: 0x101e, BAR: 2 << 20},
}

// gateway has registers of a vendor's own. It keeps what is written, and notes each access.
type gateway struct {
	holds [0x18]byte
	did   []string
}

func (g *gateway) Read(offset int, p []byte) {
	g.did = append(g.did, fmt.Sprintf("read %#x+%d", offset, len(p)))
	copy(p, g.holds[offset:])
}

func (g *gateway) Write(offset int, p []byte) {
	g.did = append(g.did, fmt.Sprintf("write %#x+%d", offset, len(p)))
	copy(g.holds[offset:], p)
}

func (s *Space) get(at, n int) (v uint32) {
	var b [4]byte
	s.Read(uint64(at), b[:n])
	return le.Uint32(b[:])
}

func (s *Space) put(at, n int, v uint32) bool {
	return s.Write(uint64(at), le.AppendUint32(nil, v)[:n])
}

func walk(t *testing.T, s *Space) (plain, extended []uint32) {
	t.Helper()
	for at := s.get(0x34, 1); at != 0; at = s.get(int(at)+1, 1) {
		if plain = append(plain, s.get(int(at), 1)); len(plain) > 20 {
			t.Fatal("a loop")
		}
	}
	for at := 0x100; at != 0; at = int(s.get(at, 4) >> 20) {
		if extended = append(extended, s.get(at, 2)); len(extended) > 20 {
			t.Fatal("a loop")
		}
	}
	return plain, extended
}

func TestCapabilities(t *testing.T) {
	plain, extended := walk(t, New(full))
	if !reflect.DeepEqual(plain, []uint32{0x10, 3, 0x11, 9, 1}) || !reflect.DeepEqual(extended, []uint32{1, 3, 0x10}) {
		t.Errorf("%x %x", plain, extended)
	}
	vf := full
	vf.VPD, vf.Serial, vf.VendorSpecific, vf.VFs = nil, 0, nil, nil
	plain, extended = walk(t, New(vf))
	if !reflect.DeepEqual(plain, []uint32{0x10, 0x11, 1}) || !reflect.DeepEqual(extended, []uint32{1}) {
		t.Errorf("%x %x", plain, extended)
	}
}

func TestRegisters(t *testing.T) {
	s := New(full)
	for _, c := range []struct {
		name        string
		at, n       int
		want, after uint32 // after a write of all ones
	}{
		{"vendor and device", 0, 4, 0x102115b3, 0x102115b3},
		{"command", 4, 2, 0, 0x546},
		{"class and revision", 8, 4, 0x02000001, 0x02000001},
		{"BAR", 0x10, 4, 0xc, 0xfe00000c},
		{"BAR, high", 0x14, 4, 0, 0xffffffff},
		{"subsystem", 0x2c, 4, 0x004015b3, 0x004015b3},
		{"MSI-X control", 0x9e, 2, 63, 0xc03f},
		{"MSI-X table", 0xa0, 4, 0x2000, 0x2000},
		{"MSI-X pending bits", 0xa4, 4, 0x3002, 0x3002},
		{"power state", 0x44, 2, 8, 11},
		{"link capability", 0x6c, 2, 0x105, 0x105},
		{"link status", 0x72, 2, 0x1105, 0x1105},
		{"link speeds", 0x8c, 4, 0x3e, 0x3e},
		{"serial number", 0x154, 4, 0x44556677, 0x44556677},
		{"serial number, high", 0x158, 4, 0x00112233, 0x00112233},
		{"VFs, first and at most", 0x18c, 4, 0x00080008, 0x00080008},
		{"VFs wanted", 0x190, 2, 0, 0xffff},
		{"VF offset and stride", 0x194, 4, 0x00010001, 0x00010001},
		{"pages that VFs may have", 0x19c, 4, 0x7ff, 0x7ff},
		{"pages that they have", 0x1a0, 4, 1, 0x7ff},
		{"VF device", 0x19a, 2, 0x101e, 0x101e},
		{"VF BAR", 0x1a4, 4, 0xc, 0xffe0000c},
		{"room for an emulator's own", 0x1c0, 4, 0, 0},
	} {
		if got := s.get(c.at, c.n); got != c.want {
			t.Errorf("%s: %#x, want %#x", c.name, got, c.want)
		}
		s.put(c.at, c.n, 0xffffffff)
		if got := s.get(c.at, c.n); got != c.after {
			t.Errorf("%s: %#x after a write, want %#x", c.name, got, c.after)
		}
	}
}

// A range tells its size by the bits that take no write, and its kind by the lowest four.
func TestRanges(t *testing.T) {
	few := full
	few.BARs = []BAR{{Size: 16 << 20}, {64 << 30, true, true}, {},
		{Size: 4 << 10, Prefetchable: true}, {Size: 8 << 10, Wide: true}, {}}
	few.Pending = few.Table
	few.Pending.Offset += 0x1000
	s := New(few)
	for i, c := range []struct{ before, after uint32 }{
		{0, 0xff000000}, {0xc, 0xc}, {0, 0xfffffff0}, {8, 0xfffff008}, {4, 0xffffe004}, {0, 0xffffffff},
	} {
		at := 0x10 + 4*i
		before := s.get(at, 4)
		if s.put(at, 4, 0xffffffff); before != c.before || s.get(at, 4) != c.after {
			t.Errorf("register %d: %#x, and %#x after a write", i, before, s.get(at, 4))
		}
	}
}

// Without vectors there is no table for them, which would be in a range that may not be there.
func TestNoInterrupts(t *testing.T) {
	few := full
	few.Vectors = 0
	if plain, _ := walk(t, New(few)); !reflect.DeepEqual(plain, []uint32{0x10, 3, 9, 1}) {
		t.Errorf("%x", plain)
	}
}

// The vendor's registers are asked for their own bytes alone, however an access lies. The head of the capability is the space's.
func TestVendorSpecific(t *testing.T) {
	const at, size = 0xc0, 0x18
	for _, c := range []struct {
		name        string
		offset, n   int
		read, wrote string
	}{
		{"one register", at + 8, 4, "read 0x8+4", "write 0x8+4"},
		{"half of one", at + 0xa, 2, "read 0xa+2", "write 0xa+2"},
		{"the head", at, 4, "", ""},
		{"the head and a register", at, 8, "read 0x4+4", "write 0x4+4"},
		{"the last and more", at + size - 4, 8, "read 0x14+4", "write 0x14+4"},
		{"before it", at - 4, 4, "", ""},
		{"after it", at + size, 4, "", ""},
		{"all of the space", 0, Size, "read 0x4+20", "write 0x4+20"},
	} {
		g, f := &gateway{}, full
		f.VendorSpecific = &VendorSpecific{Size: size, Registers: g}
		s := New(f)
		s.Write(uint64(c.offset), bytes.Repeat([]byte{0xee}, c.n))
		if got := strings.Join(g.did, ", "); got != c.wrote {
			t.Errorf("a write of %s: %q, want %q", c.name, got, c.wrote)
		}
		g.did = nil
		b := make([]byte, c.n)
		s.Read(uint64(c.offset), b)
		if got := strings.Join(g.did, ", "); got != c.read {
			t.Errorf("a read of %s: %q, want %q", c.name, got, c.read)
		}
		for i, v := range b {
			if in := c.offset+i >= at+4 && c.offset+i < at+size; in && v != 0xee {
				t.Errorf("a read of %s: %#x at %#x", c.name, v, c.offset+i)
			}
		}
		if got := s.get(at, 4); got != size<<16|0x4009 {
			t.Errorf("after a write of %s the head is %#x", c.name, got)
		}
	}
}

func TestMaster(t *testing.T) {
	s := New(full)
	for _, c := range []struct {
		at   int
		v    uint32
		want bool
	}{{4, 2, false}, {4, 6, true}, {0x44, 3, false}, {0x44, 0, true}, {4, 0, false}} {
		if s.put(c.at, 2, c.v); s.Master() != c.want {
			t.Errorf("%#x at %#x: %v", c.v, c.at, !c.want)
		}
	}
}

func TestFunctionReset(t *testing.T) {
	s := New(full)
	if s.put(0x68, 2, 0x7fff) {
		t.Error("no reset was asked for")
	}
	if !s.put(0x68, 2, 0x8000) || !s.put(0x68, 4, 0x8000) || !s.put(0x69, 1, 0x80) {
		t.Error("a reset was asked for")
	}
	if got := s.get(0x68, 2); got != 0 {
		t.Errorf("the bit reads %#x", got)
	}
}

func TestVPD(t *testing.T) {
	const text = "\x82\x06\x00A card\x90\x13\x00PN\x03P-1SN\x03S-1RV\x04\x8a\x00\x00\x00x"
	if string(full.VPD) != text {
		t.Fatalf("%q", full.VPD)
	}
	for _, name := range []string{"a", "bb", "ccc", "dddd"} {
		b, sum := VPD(name, []Field{{"SN", "1"}}), byte(0)
		checked, spare, _ := bytes.Cut(b, []byte("RV"))
		for _, v := range append(bytes.Clone(checked), 'R'+'V', spare[0], spare[1]) {
			sum += v
		}
		if len(b)%4 != 0 || sum != 0 || int(spare[0]) != len(spare)-2 || len(spare) > 6 {
			t.Errorf("%s: %q", name, b)
		}
	}

	s := New(full)
	var got []byte
	for at := range (len(full.VPD) + 3) / 4 {
		s.put(0x4a, 2, uint32(4*at))
		if v := s.get(0x4a, 2); v != uint32(4*at)|0x8000 {
			t.Fatalf("address %#x", v)
		}
		got = le.AppendUint32(got, s.get(0x4c, 4))
	}
	if !bytes.Equal(got[:len(full.VPD)], full.VPD) {
		t.Errorf("%q", got)
	}
	s.put(0x4a, 2, 0x7ffc)
	if v := s.get(0x4c, 4); v != 0 {
		t.Errorf("past the end: %#x", v)
	}
	fresh := New(full)
	fresh.put(0x4a, 2, 0x8004)
	if v := fresh.get(0x4a, 2); v != 0x8004 {
		t.Errorf("a write is told as done: %#x", v)
	}
	s.put(0x48, 4, 0x0004_0000)
	if v := s.get(0x4c, 4); v != le.Uint32(full.VPD[4:]) {
		t.Errorf("by a write of the whole register: %#x", v)
	}
	s.put(0x4a, 1, 8)
	if s.put(0x4b, 1, 0); s.get(0x4c, 4) != le.Uint32(full.VPD[8:]) {
		t.Errorf("by a write of each byte: %#x", s.get(0x4c, 4))
	}
	s.put(0x4a, 2, 4)
	if s.put(0x4a, 2, 0x8004); s.get(0x4c, 4) != le.Uint32(full.VPD[4:]) {
		t.Errorf("a write took the data for a read: %#x", s.get(0x4c, 4))
	}
}

func TestLink(t *testing.T) {
	s := New(full)
	s.SetLink(3, 8)
	if got := s.get(0x72, 2); got != 0x1083 {
		t.Errorf("%#x", got)
	}
	if got := s.get(0x6c, 2); got != 0x105 {
		t.Errorf("what it can do has changed: %#x", got)
	}
	s.SetLink(0, 0)
	if got := s.get(0x72, 2); got != 0x1105 {
		t.Errorf("%#x", got)
	}
}

// panics reports whether f panics.
func panics(f func()) (did bool) {
	defer func() { did = recover() != nil }()
	f()
	return false
}

// A link that SetLink takes can be saved and loaded. Any other is a mistake of the program, and changes nothing.
func TestLinksThatFit(t *testing.T) {
	untold := full
	untold.Speed, untold.Width = 0, 0
	for _, c := range []struct {
		name         string
		is           Description
		speed, width int
		fits         bool
	}{
		{"the best", full, full.Speed, full.Width, true},
		{"the slowest and narrowest", full, 1, 1, true},
		{"a speed alone", full, 2, 0, true},
		{"one faster than the best", full, full.Speed + 1, 0, false},
		{"a speed that spills into the width", full, 1 << 4, 0, false},
		{"one wider than the best", full, 0, 2 * full.Width, false},
		{"lanes that no link has", full, 0, 3, false},
		{"a speed below 0", full, -1, 0, false},
		{"a width below 0", full, 0, -1, false},
		{"a speed where the best is not told", untold, 1, 0, false},
		{"a width where the best is not told", untold, 0, 1, false},
		{"none where the best is not told", untold, 0, 0, true},
	} {
		s := New(c.is)
		before := s.Save()
		if panics(func() { s.SetLink(c.speed, c.width) }) == c.fits {
			t.Errorf("%s: taken %t, want %t", c.name, !c.fits, c.fits)
		}
		saved := s.Save()
		if !c.fits && saved != before {
			t.Errorf("%s: it is refused and has changed the function", c.name)
		}
		if err := New(c.is).Load(saved); err != nil {
			t.Errorf("%s: saved, it cannot be loaded: %v", c.name, err)
		}
		saved.Speed, saved.Width = c.speed, c.width
		if err := New(c.is).Load(saved); (err == nil) != c.fits {
			t.Errorf("%s: a saved one gives %v", c.name, err)
		}
	}
	s, slower := New(full), full
	slower.Speed--
	s.SetLink(full.Speed, 0)
	if !panics(func() { s.Describe(slower) }) {
		t.Error("a description whose best is below the link that was set is taken")
	}
	s.SetLink(slower.Speed, 0)
	s.Describe(slower)
}

// The bits are those of the specification's two status registers.
func TestErrorBits(t *testing.T) {
	const correctable, uncorrectable = 0x110, 0x104
	bits := map[string][2]int{
		"receiver-error": {correctable, 0}, "bad-tlp": {correctable, 6}, "bad-dllp": {correctable, 7},
		"replay-rollover": {correctable, 8}, "replay-timeout": {correctable, 12},

		"data-link": {uncorrectable, 4}, "surprise-down": {uncorrectable, 5}, "poisoned-tlp": {uncorrectable, 12},
		"flow-control": {uncorrectable, 13}, "completion-timeout": {uncorrectable, 14}, "completer-abort": {uncorrectable, 15},
		"unexpected-completion": {uncorrectable, 16}, "receiver-overflow": {uncorrectable, 17},
		"malformed-tlp": {uncorrectable, 18}, "ecrc": {uncorrectable, 19}, "unsupported-request": {uncorrectable, 20},
	}
	first, others := Errors()
	if len(first)+len(others) != len(bits) {
		t.Error(first, others)
	}
	for _, name := range append(first, others...) {
		s := New(full)
		if err := s.Raise(name); err != nil || s.get(bits[name][0], 4) != 1<<bits[name][1] {
			t.Errorf("%s: %#x, %v", name, s.get(bits[name][0], 4), err)
		}
	}
}

func TestErrors(t *testing.T) {
	for _, c := range []struct {
		name          string
		status        int
		bit, reported uint32
	}{
		{"bad-tlp", 0x110, 1 << 6, 1}, {"completion-timeout", 0x104, 1 << 14, 2}, {"malformed-tlp", 0x104, 1 << 18, 4},
		{"unsupported-request", 0x104, 1 << 20, 2 | 8},
	} {
		s := New(full)
		if err := s.Raise(c.name); err != nil {
			t.Fatal(err)
		}
		if got := s.get(c.status, 4); got != c.bit {
			t.Errorf("%s: status %#x", c.name, got)
		}
		if got := s.get(0x6a, 2); got != c.reported {
			t.Errorf("%s: device status %#x", c.name, got)
		}
		s.put(c.status, 4, ^c.bit)
		if s.get(c.status, 4) != c.bit {
			t.Errorf("%s: cleared by a 0", c.name)
		}
		s.put(c.status, 4, c.bit)
		s.put(0x6a, 2, c.reported)
		if got := fmt.Sprint(s.get(c.status, 4), s.get(0x6a, 2)); got != "0 0" {
			t.Errorf("%s: %s left", c.name, got)
		}
	}
	s := New(full)
	_, _ = s.Raise("ecrc"), s.Raise("poisoned-tlp")
	if _ = s.Raise("bad-tlp"); s.get(0x6a, 2) != 3 {
		t.Errorf("two kinds of error are told as %#x", s.get(0x6a, 2))
	}
	if got := s.get(0x118, 4) & 0x1f; got != 19 {
		t.Error("first error", got)
	}
	if err := s.Raise("spilt-coffee"); !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
}

// A reset leaves the errors with their masks, and what SetLink did. A loss of power leaves only the latter.
func TestResetAndPowerCycle(t *testing.T) {
	const command, reported, status, mask, header = 4, 0x6a, 0x104, 0x108, 0x118
	used := func() *Space {
		s := New(full)
		s.put(command, 2, 6)
		s.put(mask, 4, 1<<12)
		s.SetLink(3, 0)
		if err := s.Raise("ecrc"); err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, c := range []struct {
		name                string
		do                  func(*Space)
		status, mask, first uint32
	}{{"a reset", (*Space).Reset, 1 << 19, 1 << 12, 19}, {"a power cycle", (*Space).PowerCycle, 0, 0, 0}} {
		s := used()
		c.do(s)
		if s.get(command, 2) != 0 || s.get(reported, 2) != 0 {
			t.Errorf("after %s the command register is %#x, and the device status %#x", c.name, s.get(command, 2),
				s.get(reported, 2))
		}
		if s.get(status, 4) != c.status || s.get(mask, 4) != c.mask || s.get(header, 4)&0x1f != c.first {
			t.Errorf("after %s the errors are %#x, their mask %#x, the first %d", c.name, s.get(status, 4), s.get(mask, 4),
				s.get(header, 4)&0x1f)
		}
		if s.get(0x72, 2) != 0x1103 {
			t.Errorf("after %s the link is %#x", c.name, s.get(0x72, 2))
		}
	}
}

func TestDescribe(t *testing.T) {
	for name, renew := range map[string]func(*Space){"reset": (*Space).Reset, "power cycle": (*Space).PowerCycle} {
		s, other := New(full), full
		other.Class, other.VPD, other.VendorSpecific = 0x020700, VPD("Another", nil), nil
		s.Describe(other)
		s.put(0x48, 4, 0)
		if s.get(8, 4) != 0x02000001 || s.get(0x4c, 4) != le.Uint32(full.VPD) || s.get(0xc0, 1) != 9 {
			t.Errorf("before the %s it already is another function", name)
		}
		renew(s)
		s.put(0x48, 4, 0)
		if s.get(8, 4) != 0x02070001 || s.get(0x4c, 4) != le.Uint32(other.VPD) || s.get(0xc0, 1) != 0 {
			t.Errorf("after the %s it is no other function", name)
		}
	}
}

func TestSaveAndLoad(t *testing.T) {
	s := New(full)
	s.put(4, 2, 6)
	s.SetLink(3, 8)
	saved := s.Save()

	few := full
	few.VFs = nil
	o := New(few)
	o.Describe(full)
	if err := o.Load(saved); err != nil {
		t.Fatal(err)
	}
	if o.Save() != saved || !o.Master() {
		t.Error("another space was loaded")
	}
	if o.put(0x190, 2, 0xffff); o.get(0x190, 2) != 0xffff {
		t.Error("its registers take writes as those of the old description")
	}
	if o.Reset(); o.get(0x72, 2) != 0x1083 {
		t.Errorf("a reset has mended the link: %#x", o.get(0x72, 2))
	}
	for name, link := range map[string][2]int{"too fast": {6, 0}, "too wide": {0, 32}, "a speed below 0": {-1, 0},
		"a width below 0": {0, -1}} {
		before, bad := o.Save(), saved
		bad.Speed, bad.Width = link[0], link[1]
		if err := o.Load(bad); !errors.Is(err, errState) || o.Save() != before {
			t.Errorf("a link that is %s: %v", name, err)
		}
	}
}

// caller has the vendor's registers use the space, as a device does whose own lock another goroutine holds in a call of it.
type caller struct{ s *Space }

func (c caller) Read(int, []byte)  { c.s.Link() }
func (c caller) Write(int, []byte) { c.s.SetLink(1, 1) }

func TestRegistersAreCalledWithoutTheLock(t *testing.T) {
	c := &caller{}
	f := full
	f.VendorSpecific = &VendorSpecific{Size: 8, Registers: c}
	c.s = New(f)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.s.put(0xc4, 4, 0)
		c.s.get(0xc4, 4)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the space waits for itself")
	}
}
