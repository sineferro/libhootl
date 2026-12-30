// SPDX-License-Identifier: BSD-3-Clause

package i2c

import (
	"bytes"
	"sync"
)

const blank = 0xff // a byte that was never written

// pages has the page size of each 24C part, by the size of the part. Parts that use more than one address on the bus are
// missing. Parts of up to 256 bytes use one byte to address their memory, larger ones two.
var pages = map[int]int{128: 8, 256: 8, 4 << 10: 32, 8 << 10: 32, 16 << 10: 64, 32 << 10: 64, 64 << 10: 128}

// EEPROM is an EEPROM of the 24C series. All its bytes are 0xFF until Set gives it an image.
type EEPROM struct {
	silence

	mu    sync.Mutex
	mem   []byte
	width int // bytes of address
	page  int

	ptr   int
	have  int // bytes of the address received in this write
	setup int
}

// NewEEPROM returns a part of size bytes. It returns false if no 24C part has that size, or if such a part uses more than one
// address on the bus.
func NewEEPROM(size int) (*EEPROM, bool) {
	page, ok := pages[size]
	if !ok {
		return nil, false
	}
	e := &EEPROM{mem: bytes.Repeat([]byte{blank}, size), width: 1, page: page}
	if size > 256 {
		e.width = 2
	}
	return e, true
}

// Set replaces everything that the part holds, including what the firmware wrote. The bytes after the image are 0xFF. If
// the image is longer than the part, Set changes nothing and returns false.
func (e *EEPROM) Set(image []byte) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(image) > len(e.mem) {
		return false
	}
	for i := copy(e.mem, image); i < len(e.mem); i++ {
		e.mem[i] = blank
	}
	return true
}

// Start implements Device.
func (e *EEPROM) Start(read bool) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !read {
		e.have, e.setup = 0, 0
	}
	return !e.on.Load()
}

// Write implements Device. The first one or two bytes of a transfer are the address. Later bytes are stored from there on. At the
// end of a page, writing goes on at the start of the same page.
func (e *EEPROM) Write(b byte) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.have < e.width {
		e.setup = e.setup<<8 | int(b)
		if e.have++; e.have == e.width {
			e.ptr = e.setup & (len(e.mem) - 1)
		}
		return true
	}
	e.mem[e.ptr] = b
	e.ptr = e.ptr&^(e.page-1) | (e.ptr+1)&(e.page-1)
	return true
}

// Read implements Device. It returns the byte at the address and moves on by one. After the last byte comes the first.
func (e *EEPROM) Read() byte {
	e.mu.Lock()
	defer e.mu.Unlock()
	b := e.mem[e.ptr]
	e.ptr = (e.ptr + 1) & (len(e.mem) - 1)
	return b
}
