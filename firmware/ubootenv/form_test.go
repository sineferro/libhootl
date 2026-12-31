// SPDX-License-Identifier: BSD-3-Clause

package ubootenv

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"slices"
	"testing"
)

func TestSize(t *testing.T) {
	for _, v := range []Vars{nil, vars("a", ""), vars("a", "1", "bc", "23")} {
		if _, err := Write(v, v.Size()); err != nil {
			t.Errorf("%v does not fit in its size %d: %v", v, v.Size(), err)
		}
		if _, err := Write(v, v.Size()-1); !errors.Is(err, ErrFull) {
			t.Errorf("%v fits in %d, less than its size: %v", v, v.Size()-1, err)
		}
	}
}

func TestWriteRefusesWhatReadsAsAnother(t *testing.T) {
	for _, v := range []Var{{"a=b", "1"}, {"a\x00b", "1"}, {"a", "1\x00b=2"}} {
		if b, err := Write(Vars{v}, 64); !errors.Is(err, ErrVar) || b != nil {
			t.Errorf("Write(%q) = %q, %v", v, b, err)
		}
	}
}

func TestBigEndian(t *testing.T) {
	want := block(32, "a=1")
	slices.Reverse(want[:4])
	big := Form{BigEndian: true}
	got, err := big.Write(vars("a", "1"), 32)
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("Write = %x, %v, want %x", got, err, want)
	}
	if v, ok := big.Read(want); !ok || !slices.Equal(v, vars("a", "1")) {
		t.Errorf("Read = %v, %v", v, ok)
	}
	if _, ok := Read(want); ok {
		t.Error("the little endian form reads a big endian one")
	}
}

// flagged builds a copy by hand: the CRC is of what is behind the flag.
func flagged(flag byte, entry string) []byte {
	b := make([]byte, 32)
	b[4] = flag
	copy(b[5:], entry)
	binary.LittleEndian.PutUint32(b, crc32.ChecksumIEEE(b[5:]))
	return b
}

var erased = bytes.Repeat([]byte{0xff}, 32)

func TestReadCopies(t *testing.T) {
	for _, c := range []struct {
		name    string
		a, b    []byte
		current int // -1 for none
	}{
		{"the first counts, the other is marked old", flagged(1, "n=a"), flagged(0, "n=b"), 0},
		{"the second counts, the first is marked old", flagged(0, "n=a"), flagged(1, "n=b"), 1},
		{"the higher number is newer", flagged(7, "n=a"), flagged(8, "n=b"), 1},
		{"0 comes after 255", flagged(255, "n=a"), flagged(0, "n=b"), 1},
		{"0 comes after 255, in the first", flagged(0, "n=a"), flagged(255, "n=b"), 0},
		{"255 is newer than 254", flagged(255, "n=a"), flagged(254, "n=b"), 0},
		{"equal flags", flagged(3, "n=a"), flagged(3, "n=b"), 0},
		{"the newer is damaged", flagged(1, "n=a"), erased, 0},
		{"the first is damaged", erased, flagged(0, "n=b"), 1},
		{"both are damaged", erased, erased, -1},
		{"nothing", nil, nil, -1},
	} {
		t.Run(c.name, func(t *testing.T) {
			v, current, ok := Form{}.ReadCopies(c.a, c.b)
			if c.current < 0 {
				if ok || v != nil {
					t.Fatalf("it read %v", v)
				}
				return
			}
			if want := vars("n", []string{"a", "b"}[c.current]); !ok || current != c.current || !slices.Equal(v, want) {
				t.Errorf("ReadCopies = %v, %d, %v, want %v, %d", v, current, ok, want, c.current)
			}
		})
	}
}

func TestWriteCopies(t *testing.T) {
	for _, c := range []struct {
		name         string
		a, b         []byte
		flagA, flagB byte
	}{
		{"both keep their flags", flagged(0, "n=a"), flagged(1, "n=b"), 0, 1},
		{"numbers stay too", flagged(255, "n=a"), flagged(0, "n=b"), 255, 0},
		{"a damaged second becomes the older", flagged(1, "n=a"), erased, 1, 0},
		{"a damaged first becomes the older", erased, flagged(9, "n=b"), 8, 9},
		{"what is older than 0 is 255", flagged(0, "n=a"), erased, 0, 255},
		{"both are damaged", erased, erased, 1, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			wasA, wasB := bytes.Clone(c.a), bytes.Clone(c.b)
			a, b, err := Form{}.WriteCopies(vars("n", "x"), c.a, c.b)
			if err != nil || !bytes.Equal(a, flagged(c.flagA, "n=x")) || !bytes.Equal(b, flagged(c.flagB, "n=x")) {
				t.Errorf("WriteCopies = %x, %x, %v", a, b, err)
			}
			if !bytes.Equal(c.a, wasA) || !bytes.Equal(c.b, wasB) {
				t.Error("it changed what it was given")
			}
			_, was, ok := Form{}.ReadCopies(c.a, c.b)
			if _, is, _ := (Form{}).ReadCopies(a, b); ok && is != was {
				t.Errorf("copy %d counts, and before it was %d", is, was)
			}
		})
	}
	t.Run("what fits in one copy only is written to none", func(t *testing.T) {
		a, b, err := Form{}.WriteCopies(vars("n", "x"), make([]byte, 32), make([]byte, 5+len("n=x\x00\x00")-1))
		if !errors.Is(err, ErrFull) || a != nil || b != nil {
			t.Errorf("WriteCopies = %x, %x, %v", a, b, err)
		}
	})
}

// Whatever ReadCopies accepts, WriteCopies puts back as copies that read the same.
func FuzzCopies(f *testing.F) {
	f.Add(flagged(1, "n=a")[4:], flagged(0, "n=b")[4:])
	f.Add(flagged(255, "junk")[4:], []byte{})
	f.Fuzz(func(t *testing.T, a, b []byte) {
		sum := func(rest []byte) []byte {
			b := append(make([]byte, 4), rest...)
			if len(b) > 5 {
				binary.LittleEndian.PutUint32(b, crc32.ChecksumIEEE(b[5:]))
			}
			return b
		}
		a, b = sum(a), sum(b)
		v, current, ok := Form{}.ReadCopies(a, b)
		if !ok {
			return
		}
		newA, newB, err := Form{}.WriteCopies(v, a, b)
		if errors.Is(err, ErrFull) { // the other copy may be shorter
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if again, at, ok := (Form{}).ReadCopies(newA, newB); !ok || at != current || !slices.Equal(again, v) {
			t.Fatalf("read back %v from copy %d, %v, want %v from %d", again, at, ok, v, current)
		}
	})
}
