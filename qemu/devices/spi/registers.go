// SPDX-License-Identifier: BSD-3-Clause

package spi

import (
	"errors"
	"fmt"
	"maps"
	"sync"
)

// Layout is the form of the transactions of a part with registers. Each begins with a command of one byte and the address of a
// register, its highest byte first. In a read, the bytes of the registers follow after Dummy more bytes. In a write, they follow
// at once.
type Layout struct {
	Read, Write byte // the two commands; after any other, the part ignores the rest of the transaction
	Address     int  // the bytes of an address, 1 to 4
	Dummy       int  // the bytes between the address and the first byte that is read
	Fixed       bool // all bytes of a transaction are of the same register; if false, each is of the next register
	Idle        byte // what the part sends while it has nothing to say
}

// Register is a register of one byte.
type Register struct {
	Value    byte
	Writable byte // the bits that the firmware can change
}

// Registers is a part with registers of one byte, such as a CPLD. Where the firmware reads an address without a register, it
// gets Idle, and what it writes there is lost.
//
// If a read goes on from register to register, all its bytes come from the moment at which its address was complete, even if the
// registers change meanwhile. If the Layout is Fixed, each byte is the register's value at that time, so that the firmware can
// wait for a bit within one transaction.
type Registers struct {
	layout  Layout
	last    uint32 // the highest address
	written func(address uint32, value byte)

	mu     sync.Mutex
	silent bool
	regs   map[uint32]Register
	// view is what the current read shows. It is regs itself until those change, and nil if nothing is read.
	view map[uint32]Register

	phase phase
	reads bool
	have  int // bytes of the address, and then dummy bytes, that have come
	at    uint32
}

// phase is what the next byte of a transaction is.
type phase int

const (
	ignored phase = iota
	command
	address
	dummy
	data
)

// NewRegisters returns a part with these registers, by their addresses. It returns an error if the layout is none that a part can
// have, or if a register has an address that is too long for it.
//
// Each time that the firmware writes to a register with a writable bit, written is called with the value that the register then
// has, even if that is the same as before. It must return at once, as the methods of a Device, and may call those of the part.
// Nil means that nobody is told.
func NewRegisters(l Layout, regs map[uint32]Register, written func(address uint32, value byte)) (*Registers, error) {
	switch {
	case l.Read == l.Write:
		return nil, errors.New("spi: a part has the same command to read and to write")
	case l.Address < 1 || l.Address > 4:
		return nil, fmt.Errorf("spi: a part has addresses of %d bytes, which are to be 1 to 4", l.Address)
	case l.Dummy < 0:
		return nil, fmt.Errorf("spi: a part has %d dummy bytes", l.Dummy)
	}
	r := &Registers{layout: l, last: ^uint32(0) >> (32 - 8*l.Address), written: written, regs: map[uint32]Register{}}
	for at := range regs {
		if at > r.last {
			return nil, fmt.Errorf("spi: a register is at %#x, and the last address is %#x", at, r.last)
		}
	}
	maps.Copy(r.regs, regs)
	return r, nil
}

// Get returns the value of a register, and false if there is none at this address.
func (r *Registers) Get(address uint32) (value byte, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	reg, ok := r.regs[address]
	return reg.Value, ok
}

// Set changes registers that follow each other, the first of them at address, all at once. It can change every bit, whatever the
// firmware can write, and does not call the function that is told of writes. If one of the registers does not exist, Set changes
// nothing and returns false.
func (r *Registers) Set(address uint32, values ...byte) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range values {
		if _, ok := r.regs[address+uint32(i)]; !ok { //nolint:gosec // no more than there are registers
			return false
		}
	}
	for i, v := range values {
		r.change(address+uint32(i), 0xff, v) //nolint:gosec // the same
	}
	return true
}

// SetBits is Set for the bits of mask in one register. The others keep what the firmware or the program last gave them.
func (r *Registers) SetBits(address uint32, mask, value byte) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.regs[address]
	if ok {
		r.change(address, mask, value)
	}
	return ok
}

// SetSilent makes the part ignore the bus, as one that is not there or has no power, or listen again. A part listens from the
// start. While it is silent, the firmware reads Idle. The part keeps what it holds, and can be given new values. A transaction
// that is under way is not changed.
func (r *Registers) SetSilent(silent bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.silent = silent
}

// change sets the bits of mask in a register that exists. The caller holds the lock.
func (r *Registers) change(at uint32, mask, value byte) (now byte) {
	if r.view != nil {
		r.regs = maps.Clone(r.regs)
	}
	reg := r.regs[at]
	reg.Value = reg.Value&^mask | value&mask
	r.regs[at] = reg
	return reg.Value
}

// Select implements Device.
func (r *Registers) Select() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.phase, r.view = command, nil
	if r.silent {
		r.phase = ignored
	}
}

// Deselect implements Device.
func (r *Registers) Deselect() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.view = nil
}

// Exchange implements Device.
func (r *Registers) Exchange(in byte) byte {
	out, at, value, wrote := r.exchange(in)
	if wrote && r.written != nil {
		r.written(at, value)
	}
	return out
}

func (r *Registers) exchange(in byte) (out byte, at uint32, value byte, wrote bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out = r.layout.Idle
	switch r.phase {
	case command:
		r.phase, r.reads, r.have, r.at = address, in == r.layout.Read, 0, 0
		if !r.reads && in != r.layout.Write {
			r.phase = ignored
		}
	case address:
		r.at = r.at<<8 | uint32(in)
		if r.have++; r.have < r.layout.Address {
			break
		}
		r.phase, r.have = data, 0
		if r.reads && !r.layout.Fixed {
			r.view = r.regs
		}
		if r.reads && r.layout.Dummy > 0 {
			r.phase = dummy
		}
	case dummy:
		if r.have++; r.have == r.layout.Dummy {
			r.phase = data
		}
	case data:
		at = r.at
		if r.reads {
			from := r.view
			if from == nil {
				from = r.regs
			}
			if reg, ok := from[at]; ok {
				out = reg.Value
			}
		} else if mask := r.regs[at].Writable; mask != 0 {
			value, wrote = r.change(at, mask, in), true
		}
		if !r.layout.Fixed {
			r.at = (at + 1) & r.last
		}
	}
	return out, at, value, wrote
}
