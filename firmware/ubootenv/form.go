// SPDX-License-Identifier: BSD-3-Clause

package ubootenv

import (
	"encoding/binary"
	"hash/crc32"
	"strings"
)

// Form is how a boot loader keeps its environment. The zero value is the form of Read and Write.
type Form struct {
	BigEndian bool // the CRC is big endian, as on a processor that is
}

func (f Form) order() binary.ByteOrder {
	if f.BigEndian {
		return binary.BigEndian
	}
	return binary.LittleEndian
}

// Read is the function Read for the form f.
func (f Form) Read(b []byte) (Vars, bool) { return f.read(b, crcSize) }

// Write is the function Write for the form f.
func (f Form) Write(v Vars, size int) ([]byte, error) { return f.write(v, size, crcSize) }

// read reads a region whose variables begin at head. The CRC is of the variables alone, and not of a flag before them.
func (f Form) read(b []byte, head int) (Vars, bool) {
	if len(b) <= head || f.order().Uint32(b) != crc32.ChecksumIEEE(b[head:]) {
		return nil, false
	}
	return entries(b[head:], false)
}

func (f Form) write(v Vars, size, head int) ([]byte, error) {
	for _, e := range v {
		if strings.ContainsAny(e.Name, "=\x00") || strings.Contains(e.Value, "\x00") {
			return nil, ErrVar
		}
	}
	if v.Size()-crcSize+head > size {
		return nil, ErrFull
	}
	b := make([]byte, size)
	at := head
	for _, e := range v {
		at += copy(b[at:], e.Name+"="+e.Value) + 1
	}
	f.order().PutUint32(b, crc32.ChecksumIEEE(b[head:]))
	return b, nil
}

const copyHead = crcSize + 1 // of a region that is kept twice: the flag is between the CRC and the variables

// ReadCopies returns the variables of an environment that is kept twice, so that one copy is whole while the other is written.
// Each copy has a byte behind its CRC that says which is newer. current is the copy that the boot loader takes, 0 or 1. It is
// ok if one copy at least can be read.
//
// The byte is a number that grows with each write and begins again after 255, or it is 1 in the copy that counts and 0 in the
// other. One rule reads both. If the bytes are equal, the first copy counts.
func (f Form) ReadCopies(a, b []byte) (v Vars, current int, ok bool) {
	first, readsFirst := f.read(a, copyHead)
	second, readsSecond := f.read(b, copyHead)
	if readsSecond && (!readsFirst || newer(b[crcSize], a[crcSize])) {
		return second, 1, true
	}
	return first, 0, readsFirst
}

func newer(flag, than byte) bool {
	if flag == 0 && than == 255 || flag == 255 && than == 0 {
		return flag == 0
	}
	return flag > than
}

// WriteCopies returns both copies with the variables v in them, each as long as the one that it is for. a and b are the copies
// as they are now, which it does not change. A copy that can be read keeps its flag, so the boot loader goes on with the one that
// it had. One that cannot be read becomes the older one. Where neither can be read, the first becomes the newer one.
func (f Form) WriteCopies(v Vars, a, b []byte) (newA, newB []byte, err error) {
	_, readsA := f.read(a, copyHead)
	_, readsB := f.read(b, copyHead)
	flagA, flagB := byte(1), byte(0)
	switch {
	case readsA && readsB:
		flagA, flagB = a[crcSize], b[crcSize]
	case readsA:
		flagA, flagB = a[crcSize], a[crcSize]-1
	case readsB:
		flagA, flagB = b[crcSize]-1, b[crcSize]
	}
	if newA, err = f.write(v, len(a), copyHead); err != nil {
		return nil, nil, err
	}
	if newB, err = f.write(v, len(b), copyHead); err != nil {
		return nil, nil, err
	}
	newA[crcSize], newB[crcSize] = flagA, flagB
	return newA, newB, nil
}
