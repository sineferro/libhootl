// SPDX-License-Identifier: BSD-3-Clause

package i2c

import (
	"bytes"
	"sync"
)

const blank = 0xff // a byte that was never written

// pages has the page size of each 24C part, by the size of the part. Parts of up to 2048 bytes use one byte to address their
// memory, and one address on the bus for each 256 bytes of it. Larger ones use two bytes and one address.
var pages = map[int]int{128: 8, 256: 8, 512: 16, 1 << 10: 16, 2 << 10: 16, 4 << 10: 32, 8 << 10: 32,
	16 << 10: 64, 32 << 10: 64, 64 << 10: 128}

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

// NewEEPROM returns a part of size bytes. It returns false if no 24C part has that size. A part of 512, 1024 or 2048 bytes needs
// more than one address on the bus: see Addresses.
func NewEEPROM(size int) (*EEPROM, bool) {
	page, ok := pages[size]
	if !ok {
		return nil, false
	}
	e := &EEPROM{mem: bytes.Repeat([]byte{blank}, size), width: 1, page: page}
	if size > oneByte {
		e.width = 2
	}
	return e, true
}

// oneByte is the largest part whose memory is addressed by one byte.
const oneByte = 2 << 10

// Addresses returns what the part is at each of its addresses on the bus, from the lowest on, which follow one another. Serve
// each by a device of its own. A part of 512, 1024 or 2048 bytes has 2, 4 or 8, and any other only one, which is the part itself.
func (e *EEPROM) Addresses() []Device {
	all := []Device{e}
	for block := 1; len(e.mem) <= oneByte && block<<8 < len(e.mem); block++ {
		all = append(all, upperBlock{e, block})
	}
	return all
}

// upperBlock is a part at an address after its first, which stands for the upper bits of the address in its memory.
type upperBlock struct {
	*EEPROM
	block int
}

// Start implements Device.
func (u upperBlock) Start(read bool) bool { return u.start(read, u.block) }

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
func (e *EEPROM) Start(read bool) bool { return e.start(read, 0) }

func (e *EEPROM) start(read bool, block int) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !read {
		e.have, e.setup = 0, block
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
