// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"golang.org/x/arch/arm/armasm"
	"golang.org/x/arch/arm64/arm64asm"

	"github.com/sineferro/libhootl/tools/internal/tool"
)

const maxCode = 1 << 20 // the bytes of a function

// code is the part of an image that a function is in, with the names for its addresses.
type code struct {
	arch   string
	order  binary.ByteOrder       // of data, as instructions are always little-endian here
	read   func(at uint64) []byte // four bytes, or nil if they are not in the image
	names  []symbol               // by their addresses
	placed map[uint64]string      // what a relocation puts at a place
	data   map[uint64]string      // the literals that were read, which often follow the code
}

const (
	arm   = "arm"
	arm64 = "arm64"
)

// disassemble writes the instructions of the function of that name.
func (i *image) disassemble(w io.Writer, name, arch string) (err error) {
	defer tool.Caught(&err)
	f, err := i.function(name)
	if err != nil {
		return err
	}
	c, err := i.code(f, arch)
	if err != nil {
		return err
	}
	if c.arch == arm && f.Address%2 == 1 {
		return errors.New("it is in Thumb code, which this program does not read")
	}
	size := f.Size
	if size == 0 {
		next := sort.Search(len(c.names), func(n int) bool { return c.names[n].Address > f.Address })
		if next == len(c.names) {
			return errors.New("it has no size, and nothing is behind it")
		}
		size = c.names[next].Address - f.Address
	}
	if size < 4 {
		return errors.New("it has no instruction: another symbol is right behind it, or its size is wrong")
	}
	if size > maxCode {
		return fmt.Errorf("it has 0x%x bytes, and the limit is 0x%x", size, maxCode)
	}
	return c.write(w, f.Address, size)
}

// function returns the one of that name, or at that address.
func (i *image) function(name string) (f symbol, err error) {
	var places []string
	for _, s := range i.symbols {
		at := s.place()
		// In ELF a small w is a symbol that need not be anywhere.
		if s.Name != name && at != name || !strings.ContainsAny(s.Type, "tTwWi") || s.Type == "w" && s.Address == 0 {
			continue
		}
		if !slices.Contains(places, at) {
			places = append(places, at)
		}
		if f.Name == "" || s.Size > f.Size { // several names of one place are the same function
			f = s
		}
	}
	switch n := len(places); {
	case n == 0:
		return f, fmt.Errorf("there is no function %s", tool.Text(name))
	case n > 1:
		return f, fmt.Errorf("there are %d functions %s: give the address of one in place of the name, such as %s", n,
			tool.Text(name), strings.Join(places[:min(n, 8)], " or "))
	}
	return f, nil
}

func (i *image) code(f symbol, arch string) (*code, error) {
	c := &code{arch: arch, order: i.order(), data: map[uint64]string{}}
	switch {
	case i.file != nil && i.file.Machine == elf.EM_AARCH64:
		c.arch = arm64
	case i.file != nil && i.file.Machine == elf.EM_ARM:
		c.arch = arm
	case i.file != nil:
		return nil, errors.New("it is neither for arm nor for arm64")
	case len(i.b) >= 64 && string(i.b[56:60]) == "ARM\x64": // the head of a flat kernel
		c.arch = arm64
	case arch == arm64:
		return nil, errors.New("it does not begin as a kernel for arm64 does: --at has to be its first byte")
	case arch == "":
		return nil, errors.New("it does not say for which processor it is: give --arch")
	}
	word := func(b []byte, at uint64) []byte {
		if at > uint64(len(b)) || uint64(len(b))-at < 4 {
			return nil
		}
		return b[at : at+4]
	}
	c.names = i.symbols
	switch {
	case i.relocatable():
		in := i.section(f.in)
		if in == nil {
			return nil, errors.New("it is in no section")
		}
		b, err := in.Data()
		if err != nil {
			return nil, errors.New("its section is damaged")
		}
		c.read = func(at uint64) []byte { return word(b, at) }
		c.names = nil
		for _, s := range i.symbols {
			if s.in == f.in {
				c.names = append(c.names, s)
			}
		}
		if c.placed, err = i.relocations(f.in, b); err != nil {
			return nil, err
		}
	case i.file != nil:
		c.read = func(at uint64) []byte {
			for _, p := range i.file.Progs {
				if p.Type == elf.PT_LOAD && at >= p.Vaddr && at-p.Vaddr < p.Filesz {
					return word(i.b, p.Off+at-p.Vaddr)
				}
			}
			return nil
		}
	default:
		first := uint64(0)
		if !i.flat {
			begin := slices.IndexFunc(i.symbols, func(s symbol) bool { return s.Name == "_text" })
			if begin < 0 {
				return nil, errors.New("it has no symbol _text, which tells the address of its first byte")
			}
			first = i.symbols[begin].Address
		}
		c.read = func(at uint64) []byte { return word(i.b, at-first) }
	}
	// Some symbols only mark where code and data begin.
	names := make([]symbol, 0, len(c.names))
	for _, s := range c.names {
		if !strings.HasPrefix(s.Name, "$") && s.Type != "U" && s.Type != "a" && s.Type != "A" {
			names = append(names, s)
		}
	}
	c.names = names
	return c, nil
}

// name returns the symbol that an address is in, with the distance from it.
func (c *code) name(at uint64) string {
	n := sort.Search(len(c.names), func(n int) bool { return c.names[n].Address > at }) - 1
	if n < 0 || at-c.names[n].Address > 1<<24 {
		return ""
	}
	for n > 0 && c.names[n-1].Address == c.names[n].Address {
		n--
	}
	return plus(c.names[n].Name, int64(at-c.names[n].Address)) //nolint:gosec // at most 1<<24
}

func (c *code) write(w io.Writer, from, size uint64) error {
	pages := map[uint32]uint64{} // what a register has after adrp, which only a part of an address comes from
	for at := from; at < from+size && size-(at-from) >= 4; at += 4 {
		b := c.read(at)
		if b == nil {
			return fmt.Errorf("the code at 0x%x is not in the image", at)
		}
		var text, about string
		if what, ok := c.data[at]; ok {
			text, about = ".word", what
		} else if c.arch == arm64 {
			text, about = c.arm64(b, at, pages)
		} else {
			text, about = c.arm(b, at)
		}
		if to := c.placed[at]; to != "" {
			about = to
		}
		if about != "" {
			about = " ; " + tool.Text(about)
		}
		if _, err := fmt.Fprintf(w, "%x: %08x %s%s\n", at, binary.LittleEndian.Uint32(b), text, about); err != nil {
			return err
		}
	}
	return nil
}

// literal tells what is at a place that an instruction reads.
func (c *code) literal(at uint64, wide bool) (what string) {
	defer func() {
		if c.data[at] = what; wide {
			c.data[at+4] = ""
		}
	}()
	if to := c.placed[at]; to != "" {
		return to
	}
	b := c.read(at)
	if b == nil {
		return c.name(at)
	}
	v := uint64(c.order.Uint32(b))
	if more := c.read(at + 4); wide && more != nil {
		if c.order == binary.LittleEndian {
			v |= uint64(c.order.Uint32(more)) << 32
		} else {
			v = v<<32 | uint64(c.order.Uint32(more))
		}
	}
	if name := c.name(v); name != "" && v > 1<<16 {
		return fmt.Sprintf("0x%x %s", v, name)
	}
	return fmt.Sprintf("0x%x", v)
}

// address puts an address in the place of a distance, which is written as .+0x10 at the end.
func address(text string, target uint64) string {
	if n := strings.LastIndex(text, " ."); n >= 0 {
		text = text[:n]
	}
	return fmt.Sprintf("%s 0x%x", text, target)
}

func (c *code) arm64(b []byte, at uint64, pages map[uint32]uint64) (text, about string) {
	word := binary.LittleEndian.Uint32(b)
	to, from := word&31, word>>5&31
	page, known := pages[from]
	i, err := arm64asm.Decode(b)
	if err != nil {
		clear(pages) // nobody knows what it changes
		return ".word", ""
	}
	forget(pages, i, word)
	text = strings.TrimSpace(arm64asm.GNUSyntax(i))
	for _, arg := range i.Args {
		rel, ok := arg.(arm64asm.PCRel)
		if !ok {
			continue
		}
		target := at + uint64(rel) //nolint:gosec // it wraps as an address does
		switch i.Op {
		case arm64asm.ADRP:
			target = at&^0xfff + uint64(rel) //nolint:gosec // as above
			pages[to] = target
			return address(text, target), ""
		case arm64asm.LDR, arm64asm.LDRSW:
			if word>>26&1 == 1 && word>>31 == 1 { // 16 bytes
				return address(text, target), c.name(target)
			}
			return address(text, target), c.literal(target, word>>30 == 1)
		default:
			return address(text, target), c.name(target)
		}
	}
	if known {
		offset := uint64(word >> 10 & 0xfff)
		switch {
		case word&0xffc00000 == 0x91000000: // add with a number
			return text, c.name(page + offset)
		case word&0x3b000000 == 0x39000000: // a load or a store, with an offset in units of its size
			size := word >> 30
			if size == 0 && word>>26&1 == 1 && word>>23&1 == 1 { // a register of 16 bytes
				size = 4
			}
			return text, c.name(page + offset<<size)
		}
	}
	return text, ""
}

// forget takes out the registers that an instruction changes, or that what runs before the next one may have changed.
func forget(pages map[uint32]uint64, i arm64asm.Inst, word uint32) {
	switch i.Op {
	case arm64asm.BL, arm64asm.BLR, arm64asm.SVC, arm64asm.HVC, arm64asm.SMC:
		for n := range uint32(31) {
			if n < 19 || n == 30 { // a function keeps the others
				delete(pages, n)
			}
		}
		return
	case arm64asm.B, arm64asm.BR, arm64asm.RET, arm64asm.ERET:
		if _, some := i.Args[0].(arm64asm.Cond); !some { // what follows is reached from elsewhere
			clear(pages)
		}
		return
	case arm64asm.CBZ, arm64asm.CBNZ, arm64asm.TBZ, arm64asm.TBNZ:
		return
	case arm64asm.LDP, arm64asm.LDPSW, arm64asm.LDNP, arm64asm.LDXP, arm64asm.LDAXP:
		delete(pages, word>>10&31)
	case arm64asm.STXR, arm64asm.STXRB, arm64asm.STXRH, arm64asm.STLXR, arm64asm.STLXRB, arm64asm.STLXRH, arm64asm.STXP,
		arm64asm.STLXP:
		delete(pages, word>>16&31)
	}
	delete(pages, word&31)
	for _, arg := range i.Args {
		if m, ok := arg.(arm64asm.MemImmediate); ok && m.Mode != arm64asm.AddrOffset {
			delete(pages, word>>5&31)
		}
	}
}

func (c *code) arm(b []byte, at uint64) (text, about string) {
	i, err := armasm.Decode(b, armasm.ModeARM)
	if err != nil {
		return ".word", c.name(uint64(c.order.Uint32(b)))
	}
	text = strings.TrimSpace(armasm.GNUSyntax(i))
	const ahead = 8 // the program counter is two instructions further
	for _, arg := range i.Args {
		switch arg := arg.(type) {
		case armasm.PCRel:
			target := (at + ahead + uint64(int64(arg))) & (1<<32 - 1) //nolint:gosec // it wraps as an address does
			return address(text, target), c.name(target)
		case armasm.Mem:
			fixed := arg.Base == armasm.PC && arg.Mode == armasm.AddrOffset && arg.Sign == 0
			if fixed && strings.HasPrefix(i.Op.String(), "LDR") {
				return text, c.literal((at+ahead+uint64(int64(arg.Offset)))&(1<<32-1), false) //nolint:gosec // as above
			}
		}
	}
	return text, ""
}
