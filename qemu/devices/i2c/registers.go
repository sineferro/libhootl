// SPDX-License-Identifier: BSD-3-Clause

package i2c

import "sync"

// Registers is a part with 256 registers of one byte, such as a CPLD. The firmware can read the registers but not change them.
// All bytes of one read come from the same moment, even if Set is called meanwhile. Registers start as 0.
type Registers struct {
	silence

	mu      sync.Mutex
	regs    [256]byte
	snap    [256]byte // regs at the start of the current read
	ptr     byte
	pointed bool
}

// NewRegisters returns a part whose registers are all 0.
func NewRegisters() *Registers { return &Registers{} }

// Set changes all registers at once.
func (c *Registers) Set(regs [256]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.regs = regs
}

// Start implements Device.
func (c *Registers) Start(read bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pointed = !read
	if read {
		c.snap = c.regs
	}
	return !c.on.Load()
}

// Write implements Device. It accepts one byte in a transfer, which selects the register to read.
func (c *Registers) Write(b byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.pointed {
		return false
	}
	c.pointed, c.ptr = false, b
	return true
}

// Read implements Device. It returns the selected register, and selects the next.
func (c *Registers) Read() byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.snap[c.ptr]
	c.ptr++
	return b
}
