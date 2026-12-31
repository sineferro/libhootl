// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/tools/internal/tool"
	"github.com/sineferro/libhootl/tools/internal/tooltest"
)

var little = binary.LittleEndian

func words(all ...uint32) []byte {
	b, _ := binary.Append(nil, little, all)
	return b
}

const textAt, dataAt = 0x401000, 0x402000 // where the parts of a program are in memory

// makeELF makes a file with code, data, symbols and relocations of the code. In a program the values of symbols are addresses.
func makeELF(kind elf.Type, machine elf.Machine, text, data []byte, symbols []elf.Sym64, names string,
	relocations ...elf.Rela64,
) []byte {
	shift := func(at uint64) uint64 { return at }
	if kind == elf.ET_REL {
		shift = func(uint64) uint64 { return 0 }
	}
	write := func(v ...any) []byte {
		var out bytes.Buffer
		for _, one := range v {
			_ = binary.Write(&out, little, one)
		}
		return out.Bytes()
	}
	if kind == elf.ET_REL && len(relocations) == 0 {
		relocations = []elf.Rela64{{}}
	}
	parts := [][]byte{text, data, write(append([]elf.Sym64{{}}, symbols...)), []byte("\x00" + names), write(relocations),
		[]byte("\x00.text\x00.data\x00.symtab\x00.strtab\x00.rela.text\x00")}
	heads := []elf.Section64{{},
		{Name: 1, Type: uint32(elf.SHT_PROGBITS), Flags: uint64(elf.SHF_ALLOC | elf.SHF_EXECINSTR), Addr: shift(textAt)},
		{Name: 7, Type: uint32(elf.SHT_PROGBITS), Flags: uint64(elf.SHF_ALLOC | elf.SHF_WRITE), Addr: shift(dataAt)},
		{Name: 13, Type: uint32(elf.SHT_SYMTAB), Link: 4, Entsize: 24},
		{Name: 21, Type: uint32(elf.SHT_STRTAB)},
		{Name: 29, Type: uint32(elf.SHT_RELA), Link: 3, Info: 1, Entsize: 24},
		{Name: 1, Type: uint32(elf.SHT_STRTAB)}}
	h := elf.Header64{Type: uint16(kind), Machine: uint16(machine), Version: 1, Phoff: 64, Ehsize: 64, Phentsize: 56, Phnum: 2,
		Shentsize: 64, Shnum: uint16(len(heads)), Shstrndx: 6}
	copy(h.Ident[:], "\x7fELF\x02\x01\x01")
	at := uint64(64 + 2*56)
	var body []byte
	for i, p := range parts {
		p = append(slices.Clone(p), make([]byte, align(len(p), 8)-len(p))...)
		heads[i+1].Off, heads[i+1].Size = at, uint64(len(parts[i]))
		body, at = append(body, p...), at+uint64(len(p))
	}
	h.Shoff = at
	load := func(i int) elf.Prog64 {
		flags := uint32(elf.PF_R | elf.PF_X)
		if i == 2 {
			flags = uint32(elf.PF_R | elf.PF_W)
		}
		return elf.Prog64{Type: uint32(elf.PT_LOAD), Flags: flags, Off: heads[i].Off, Vaddr: heads[i].Addr, Filesz: heads[i].Size}
	}
	return slices.Concat(write(h, load(1), load(2)), body, write(heads))
}

func named(names string, all ...elf.Sym64) ([]elf.Sym64, string) {
	at := uint32(1)
	for i, name := range strings.Fields(names) {
		all[i].Name = at
		at += uint32(len(name)) + 1
	}
	return all, strings.ReplaceAll(names, " ", "\x00") + "\x00"
}

const global, local, weak = uint8(elf.STB_GLOBAL) << 4, uint8(elf.STB_LOCAL) << 4, uint8(elf.STB_WEAK) << 4

func linked() []byte {
	text := words(
		0x94000006,    // main: bl .+0x18
		0xb0000000,    // adrp x0, .+0x1000
		0xf9400401,    // ldr x1, [x0,#8]
		0x58000062,    // ldr x2, .+0xc
		0xd65f03c0,    // ret
		0xd503201f,    // nop
		0x00402000, 0, // which is the first literal, and behind it another function
	)
	copy(text[0x18:], words(0x00402000, 0))
	symbols, names := named("helper main table entry other", elf.Sym64{Info: local, Shndx: 1, Value: textAt + 0x18},
		elf.Sym64{Info: global, Shndx: 1, Value: textAt, Size: 0x20}, elf.Sym64{Info: global, Shndx: 2, Value: dataAt},
		elf.Sym64{Info: local, Shndx: 2, Value: dataAt + 8}, elf.Sym64{Info: global})
	return makeELF(elf.ET_EXEC, elf.EM_AARCH64, text, make([]byte, 16), symbols, names)
}

func module() []byte {
	symbols, names := named("start printk message maybe weakly nowhere object chosen absent",
		elf.Sym64{Info: global, Shndx: 1, Value: 4, Size: 12},
		elf.Sym64{Info: global}, elf.Sym64{Info: local, Shndx: 2, Value: 8}, elf.Sym64{Info: weak},
		elf.Sym64{Info: weak, Shndx: 1, Value: 16}, elf.Sym64{Info: weak, Shndx: uint16(elf.SHN_ABS), Size: 4},
		elf.Sym64{Info: weak | uint8(elf.STT_OBJECT), Shndx: 2, Value: 12},
		elf.Sym64{Info: global | uint8(elf.STT_GNU_IFUNC), Shndx: 1, Value: 20}, elf.Sym64{Info: weak | uint8(elf.STT_OBJECT)})
	symbols = append(symbols, elf.Sym64{Info: local | uint8(elf.STT_SECTION), Shndx: 2})
	rela := func(at uint64, symbol, kind elf.R_AARCH64, add int64) elf.Rela64 {
		return elf.Rela64{Off: at, Info: uint64(symbol)<<32 | uint64(kind), Addend: add}
	}
	return makeELF(elf.ET_REL, elf.EM_AARCH64, words(0xd503201f, 0x90000000, 0x94000000, 0xd65f03c0, 0xd65f03c0),
		make([]byte, 16), symbols, names, rela(8, 2, elf.R_AARCH64_CALL26, 0), rela(4, 10, elf.R_AARCH64_ADR_PREL_PG_HI21, 8),
		rela(12, 0, elf.R_AARCH64_ABS64, -1), rela(16, 99, 9999, 0))
}

func TestSymbols(t *testing.T) {
	for _, c := range []struct {
		name string
		b    []byte
		want string
	}{
		{"a program", linked(), `0000000000000000 U other
0000000000401000 T main
0000000000401018 t helper
0000000000402000 D table
0000000000402008 d entry
`},
		{"a module", module(), `0000000000000000 U printk
0000000000000000 w maybe
0000000000000000 v absent
.text+0x4 T start
.text+0x10 W weakly
.text+0x14 i chosen
.data+0x8 d message
.data+0xc V object
0000000000000000 W nowhere
`},
	} {
		in := tooltest.File(t, append([]byte("before"), c.b...))
		if got := tooltest.OK(t, root(), "symbols", "--in", in, "--at", "6"); got != c.want {
			t.Errorf("%s: it prints\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
	var all []symbol
	in := tooltest.File(t, module())
	if err := json.Unmarshal([]byte(tooltest.OK(t, root(), "symbols", "--json", "--in", in)), &all); err != nil ||
		all[3] != (symbol{Address: 4, Section: ".text", Size: 12, Type: "T", Name: "start"}) {
		t.Errorf("as JSON it has %+v, %v", all, err)
	}
	for _, b := range [][]byte{[]byte("nothing"), module()[:200], makeELF(elf.ET_EXEC, elf.EM_AARCH64, words(0), nil, nil, "")} {
		tooltest.Fails(t, 1, root(), "symbols", "--in", tooltest.File(t, b))
	}
}

func TestWithoutSymbols(t *testing.T) {
	in := tooltest.File(t, makeELF(elf.ET_EXEC, elf.EM_AARCH64, words(0), flat(form{own: true}), nil, ""))
	if got := tooltest.OK(t, root(), "symbols", "--in", in); !strings.Contains(got, "\n0000000000402008 T second\n") {
		t.Errorf("it prints\n%.200s", got)
	}
	// If the base is 0, the addresses count from the beginning of the code, and not from that of the segment with the table.
	code := words(0, 0, 0xd65f03c0, 0xd503201f)
	in = tooltest.File(t, makeELF(elf.ET_EXEC, elf.EM_AARCH64, code, flat(form{zero: true}), nil, ""))
	if got := tooltest.OK(t, root(), "symbols", "--in", in); !strings.HasPrefix(got, "0000000000401000 T _text\n") {
		t.Errorf("with base 0 it prints\n%.200s", got)
	}
	got := tooltest.OK(t, root(), "disassemble", "second", "--in", in, "--at", "0")
	if !strings.HasPrefix(got, "401008: d65f03c0 ret\n") {
		t.Errorf("with base 0 the code is\n%s", got)
	}
	flags := tooltest.Read(t, in)
	flags[64+4], flags[64+56+4] = 6, 6
	tooltest.Fails(t, 1, root(), "symbols", "--in", tooltest.File(t, flags))
}

func TestDisassemble(t *testing.T) {
	armText := words(
		0xeb000001, // bl .+0xc
		0xe59f1004, // ldr r1, [pc, #4]
		0xe12fff1e, // bx lr
		0xe1a00000, // nop
		dataAt)
	symbols, names := named("main helper table thumb", elf.Sym64{Info: global, Shndx: 1, Value: textAt},
		elf.Sym64{Info: local, Shndx: 1, Value: textAt + 0xc}, elf.Sym64{Info: global, Shndx: 2, Value: dataAt},
		elf.Sym64{Info: global, Shndx: 1, Value: textAt + 9, Size: 4})
	symbols[0].Size = 0x14
	short := slices.Clone(symbols)
	short[0].Size = 3
	arm32 := makeELF(elf.ET_EXEC, elf.EM_ARM, armText, make([]byte, 16), symbols, names)
	for _, c := range []struct {
		name, function string
		b              []byte
		want           string
	}{
		{"a program", "main", linked(), `401000: 94000006 bl 0x401018 ; helper
401004: b0000000 adrp x0, 0x402000
401008: f9400401 ldr x1, [x0,#8] ; entry
40100c: 58000062 ldr x2, 0x401018 ; 0x402000 table
401010: d65f03c0 ret
401014: d503201f nop
401018: 00402000 .word ; 0x402000 table
40101c: 00000000 .word
`},
		{"a module", "start", module(), `4: 90000000 adrp x0, 0x0 ; .data+0x8
8: 94000000 bl 0x8 ; printk
c: d65f03c0 ret ; *ABS*-0x1
`},
		{"for arm", "main", arm32, `401000: eb000001 bl 0x40100c ; helper
401004: e59f1004 ldr r1, [pc, #4] ; 0x402000 table
401008: e12fff1e bx lr
40100c: e1a00000 mov r0, r0
401010: 00402000 .word ; 0x402000 table
`},
		{"by the next symbol", "_text", flat(form{}), `ffff800080000000: d503201f nop
ffff800080000004: 94000001 bl 0xffff800080000008 ; second
`},
		{"at offsets", "_text", flat(form{own: true}), "0: d503201f nop\n4: 94000001 bl 0x8 ; second\n"},
		{"without a function", "table", linked(), ""},
		{"with less than an instruction", "main", makeELF(elf.ET_EXEC, elf.EM_ARM, armText, nil, short, names), ""},
		{"with one that is elsewhere", "other", linked(), ""},
		{"of an unknown name", "nobody", linked(), ""},
		{"with Thumb code", "thumb", arm32, ""},
		{"up to the end", "weakly", module(), "10: d65f03c0 ret ; symbol 99, which is not there\n"},
		{"with nothing behind", "chosen", module(), ""},
		{"in no section", "nowhere", module(), ""},
		{"for another processor", "main", makeELF(elf.ET_EXEC, elf.EM_X86_64, armText, nil, symbols, names), ""},
	} {
		in := tooltest.File(t, c.b)
		if c.want == "" {
			tooltest.Fails(t, 1, root(), "disassemble", c.function, "--in", in)
		} else if got := tooltest.OK(t, root(), "disassemble", c.function, "--in", in); got != c.want {
			t.Errorf("%s: it prints\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
	mute := flat(form{})
	copy(mute[56:], "none")
	in := tooltest.File(t, mute)
	tooltest.Fails(t, 1, root(), "disassemble", "_text", "--in", in)
	tooltest.OK(t, root(), "disassemble", "_text", "--in", in, "--arch", "arm")
	tooltest.Fails(t, 2, root(), "disassemble", "_text", "--in", in, "--arch", "mips")
	// With something before the kernel, its first byte is not known.
	headed := tooltest.File(t, slices.Concat(make([]byte, 64), flat(form{})))
	tooltest.Fails(t, 1, root(), "disassemble", "_text", "--in", headed, "--arch", "arm64")
	tooltest.OK(t, root(), "disassemble", "_text", "--in", headed, "--at", "64")
	unnamed := tooltest.File(t, bytes.Replace(flat(form{}), []byte("T_text"), []byte("T_next"), 1))
	tooltest.Fails(t, 1, root(), "disassemble", "_next", "--in", unnamed)
}

// Each case is code with a name table1 for 0x402008, 8 bytes behind table, and what is told of its last instruction.
func TestAddresses(t *testing.T) {
	const page, load = 0xb0000003, 0xf9400462 // adrp x3, 0x402000 and ldr x2, [x3,#8]
	for _, c := range []struct {
		name string
		code []uint32
		want string
	}{
		{"8 bytes", []uint32{page, load}, "ldr x2, [x3,#8] ; table1"},
		{"16 bytes", []uint32{page, 0x3dc00464}, "ldr q4, [x3,#16] ; table1+0x8"},
		{"one byte of a vector", []uint32{page, 0x3d402064}, "ldr b4, [x3,#8] ; table1"},
		{"a literal of 16 bytes", []uint32{0x9c008044}, "ldr q4, 0x402008 ; table1"},
		{"after another instruction", []uint32{page, 0xd2800004, load}, "ldr x2, [x3,#8] ; table1"},
		{"after a branch that may not be taken", []uint32{page, 0xb4000043, 0x54000040, load}, "ldr x2, [x3,#8] ; table1"},
		{"after it was changed", []uint32{page, 0xd2800003, load}, "ldr x2, [x3,#8]"},
		{"after a load of a pair", []uint32{page, 0xa9400c44, load}, "ldr x2, [x3,#8]"},
		{"after a load that moved it", []uint32{page, 0xf8408c64, load}, "ldr x2, [x3,#8]"},
		{"after a store that tells how it went", []uint32{page, 0xc8037c44, load}, "ldr x2, [x3,#8]"},
		{"after a call", []uint32{page, 0x94000000, load}, "ldr x2, [x3,#8]"},
		{"after a call by a register", []uint32{page, 0xd63f0100, load}, "ldr x2, [x3,#8]"},
		{"after a call, in a register that it keeps", []uint32{0xb0000013, 0x94000000, 0xf9400662}, "ldr x2, [x19,#8] ; table1"},
		{"after a jump", []uint32{page, 0x14000002, load}, "ldr x2, [x3,#8]"},
		{"after an unknown instruction", []uint32{page, 0xf8e30044, load}, "ldr x2, [x3,#8]"},
	} {
		symbols, names := named("main table table1",
			elf.Sym64{Info: global, Shndx: 1, Value: textAt, Size: uint64(4 * len(c.code))},
			elf.Sym64{Info: global, Shndx: 2, Value: dataAt}, elf.Sym64{Info: global, Shndx: 2, Value: dataAt + 8})
		in := tooltest.File(t, makeELF(elf.ET_EXEC, elf.EM_AARCH64, words(c.code...), make([]byte, 32), symbols, names))
		got := strings.TrimSpace(tooltest.OK(t, root(), "disassemble", "main", "--in", in))
		got = got[strings.LastIndex(got, "\n")+1:]
		if _, got, _ = strings.Cut(got, ": "); len(got) < 9 || got[9:] != c.want {
			t.Errorf("%s: it prints %q, want %q", c.name, got, c.want)
		}
	}
}

// Of several functions of one name, the user names one by its address.
func TestSameName(t *testing.T) {
	symbols, names := named("init init again", elf.Sym64{Info: local, Shndx: 1, Value: textAt, Size: 4},
		elf.Sym64{Info: local, Shndx: 1, Value: textAt + 4, Size: 8}, elf.Sym64{Info: global, Shndx: 1, Value: textAt + 4})
	code := words(0xd503201f, 0xd65f03c0, 0xd503201f)
	in := tooltest.File(t, makeELF(elf.ET_EXEC, elf.EM_AARCH64, code, nil, symbols, names))
	says := tooltest.Fails(t, 1, root(), "disassemble", "init", "--in", in)
	if !strings.Contains(says, "0000000000401000 or 0000000000401004") {
		t.Errorf("it says %q", says)
	}
	const want = "401004: d65f03c0 ret\n401008: d503201f nop\n"
	if got := tooltest.OK(t, root(), "disassemble", "0000000000401004", "--in", in); got != want {
		t.Errorf("it prints\n%s\nwant\n%s", got, want)
	}
	in = tooltest.File(t, module())
	if got := tooltest.OK(t, root(), "disassemble", ".text+0x4", "--in", in); !strings.HasPrefix(got, "4: 90000000") {
		t.Errorf("of a module it prints\n%s", got)
	}
}

// makeREL makes an object file for arm, whose relocations have what is added to an address in the place itself.
func makeREL() []byte {
	text := words(
		0xe59f0010, // start: ldr r0, [pc, #16]
		0xebfffffe, // bl, 8 bytes back as the program counter is ahead
		0xeb000007, // bl
		0xe3001024, // movw r1, #0x24
		0xe12fff1e, // bx lr
		0x00000000, // which another relocation is for
		0x00000024)
	symbols := []elf.Sym32{{}, {Name: 1, Info: global, Shndx: 1, Size: 28}, {Name: 7, Info: global},
		{Info: local | uint8(elf.STT_SECTION), Shndx: 2}}
	var rel, out bytes.Buffer
	for _, r := range [][3]uint32{{4, 2, uint32(elf.R_ARM_CALL)}, {8, 3, uint32(elf.R_ARM_CALL)},
		{12, 3, uint32(elf.R_ARM_MOVW_ABS_NC)}, {16, 0, uint32(elf.R_ARM_V4BX)}, {20, 2, uint32(elf.R_ARM_GOT32)},
		{24, 3, uint32(elf.R_ARM_ABS32)}} {
		_ = binary.Write(&rel, little, elf.Rel32{Off: r[0], Info: r[1]<<8 | r[2]})
	}
	var table bytes.Buffer
	_ = binary.Write(&table, little, symbols)
	parts := [][]byte{text, make([]byte, 64), table.Bytes(), []byte("\x00start\x00printk\x00\x00"), rel.Bytes(),
		[]byte("\x00.text\x00.rodata\x00\x00")}
	heads := []elf.Section32{{}, {Name: 1, Type: uint32(elf.SHT_PROGBITS), Flags: uint32(elf.SHF_ALLOC | elf.SHF_EXECINSTR)},
		{Name: 7, Type: uint32(elf.SHT_PROGBITS), Flags: uint32(elf.SHF_ALLOC)},
		{Type: uint32(elf.SHT_SYMTAB), Link: 4, Entsize: 16},
		{Type: uint32(elf.SHT_STRTAB)}, {Type: uint32(elf.SHT_REL), Link: 3, Info: 1, Entsize: 8}, {Type: uint32(elf.SHT_STRTAB)}}
	at := uint32(52)
	for i, p := range parts {
		heads[i+1].Off, heads[i+1].Size = at, uint32(len(p))
		at += uint32(len(p))
	}
	h := elf.Header32{Type: uint16(elf.ET_REL), Machine: uint16(elf.EM_ARM), Version: 1, Shoff: at, Ehsize: 52, Shentsize: 40,
		Shnum: uint16(len(heads)), Shstrndx: 6}
	copy(h.Ident[:], "\x7fELF\x01\x01\x01")
	_ = binary.Write(&out, little, h)
	out.Write(slices.Concat(parts...))
	_ = binary.Write(&out, little, heads)
	return out.Bytes()
}

func TestAddends(t *testing.T) {
	const want = `0: e59f0010 ldr r0, [pc, #16] ; .rodata+0x24
4: ebfffffe bl 0x4 ; printk
8: eb000007 bl 0x2c ; .rodata+0x24
c: e3001024 movw r1, #36 ; .rodata+0x24
10: e12fff1e bx lr
14: 00000000 andeq r0, r0, r0 ; printk, and what is in the word
18: 00000024 .word ; .rodata+0x24
`
	if got := tooltest.OK(t, root(), "disassemble", "start", "--in", tooltest.File(t, makeREL())); got != want {
		t.Errorf("it prints\n%s\nwant\n%s", got, want)
	}
}

// form is how a kernel has its kallsyms table.
type form struct {
	before  bool // the offsets are before the names, as up to 6.3
	old     bool // whole addresses are before the names
	whole   bool // whole addresses are behind the tokens, as arm has them from 7.0 on
	long    bool // the number and the markers have 8 bytes, as up to 4.19
	own     bool // each offset is from its own place
	zero    bool // the base is 0
	split   bool // some are no offsets
	narrow  bool // for 32 bits
	low     bool // the kernel has the memory from 1 GiB on
	big     bool // the other order of bytes
	between int  // bytes between the markers and the tokens
}

const many = 600 // names, for which there are three markers

// flat makes the image of a kernel with code at its beginning and then the table.
func flat(f form) []byte {
	var o binary.AppendByteOrder = binary.LittleEndian
	if f.big {
		o = binary.BigEndian
	}
	wide, base := 8, uint64(0xffff800080000000)
	if f.narrow {
		wide, base = 4, 0xc0008000
	}
	if f.low {
		base = 0x40008000
	}
	if f.zero {
		base = 0
	}
	b := bytes.Repeat([]byte{0x90}, 0x100)
	if f.whole { // what fills the code may look like addresses that are all the same
		b = bytes.Repeat([]byte{0xff}, 9*many)
	}
	copy(b, words(0xd503201f, 0x94000001, 0xd65f03c0))
	copy(b[56:], "ARM\x64")
	word := func(v uint64) {
		if f.narrow {
			b = o.AppendUint32(b, uint32(v))
		} else {
			b = o.AppendUint64(b, v)
		}
	}
	pad := func(to int) {
		for len(b)%to != 0 {
			b = append(b, 0)
		}
	}
	at := func(i int) uint64 { return uint64(i) * 8 }
	addresses := func() {
		pad(wide)
		for i := range many {
			switch {
			case f.old || f.whole:
				word(base + at(i))
			case f.own:
				b = o.AppendUint32(b, uint32(int(at(i))-len(b)))
			case f.split && i < 5:
				b = o.AppendUint32(b, uint32(i))
			case f.split:
				b = o.AppendUint32(b, ^uint32(at(i)-at(5)))
			default:
				b = o.AppendUint32(b, uint32(at(i)))
			}
		}
		if pad(wide); !f.old && !f.own && !f.whole {
			if f.split { // the base is the first address that is one of the kernel
				base += at(5)
			}
			word(base)
		}
	}
	if f.before || f.old {
		addresses()
	}
	if f.long {
		b = o.AppendUint64(b, many)
	} else {
		b = o.AppendUint32(b, many)
	}
	pad(wide)
	start, markers := len(b), []int{}
	for i := range many {
		if i%256 == 0 {
			markers = append(markers, len(b)-start)
		}
		name := fmt.Sprintf("tname%d", i)
		if i < 2 {
			name = []string{"T_text", "Tsecond"}[i]
		}
		if i == 300 {
			name = "t" + strings.Repeat("long", 50)
		}
		name = strings.ReplaceAll(name, "name", "\x01\x02") // the token 1 is "na", and 2 is "me"
		if len(name) >= 0x80 {
			b = append(b, byte(len(name)&0x7f|0x80), byte(len(name)>>7))
		} else {
			b = append(b, byte(len(name)))
		}
		b = append(b, name...)
	}
	pad(8)
	for _, m := range markers {
		if f.long {
			b = o.AppendUint64(b, uint64(m))
		} else {
			b = o.AppendUint32(b, uint32(m))
		}
	}
	pad(8)
	b = append(b, bytes.Repeat([]byte{7}, f.between)...)
	pad(8)
	index, from := []int{}, len(b)
	for i := range 256 {
		index = append(index, len(b)-from)
		token := string(rune(i))
		switch {
		case i == 1:
			token = "na"
		case i == 2:
			token = "me"
		case i < ' ' || i > '~':
			token = ""
		}
		b = append(append(b, token...), 0)
	}
	pad(8)
	for _, i := range index {
		b = o.AppendUint16(b, uint16(i))
	}
	if !f.before && !f.old {
		addresses()
	}
	return append(b, "rest of the kernel"...)
}

func TestKallsyms(t *testing.T) {
	for _, f := range []form{{}, {before: true}, {old: true}, {own: true}, {zero: true}, {split: true},
		{long: true, before: true}, {long: true, old: true}, {long: true, before: true, split: true},
		{long: true, before: true, big: true}, {long: true, old: true, big: true}, {whole: true}, {narrow: true, whole: true},
		{narrow: true, whole: true, big: true}, {narrow: true, own: true}, {narrow: true, low: true, whole: true},
		{before: true, split: true}, {narrow: true}, {narrow: true, before: true}, {narrow: true, old: true}, {big: true},
		{between: 3 * many}} {
		all, table, err := kallsyms(flat(f))
		if err != nil || len(all) != many {
			t.Errorf("%+v: it has %d names, %v", f, len(all), err)
			continue
		}
		// What is before a kernel changes nothing but where that is.
		for _, before := range []int{1, 2, 3, 4, 4098} {
			moved, _, err := kallsyms(append(make([]byte, before), flat(f)...))
			for i := range moved {
				if f.own {
					moved[i].Address -= uint64(before)
				}
			}
			if err != nil || !slices.Equal(moved, all) {
				t.Errorf("%+v: behind %d bytes it has %d other names, %v", f, before, len(moved), err)
			}
		}
		base := uint64(0xffff800080000000)
		if f.narrow {
			base = 0xc0008000
		}
		if f.low {
			base = 0x40008000
		}
		if f.zero || f.own {
			base = 0
		}
		if (table.from == fromStart) != f.zero || (table.from == fromPlace) != f.own {
			t.Errorf("%+v: it counts from %+v", f, table)
		}
		if f.split {
			if all[4].Address != 4 {
				t.Errorf("%+v: an address that is no offset is 0x%x", f, all[4].Address)
			}
		} else if all[1] != (symbol{Address: base + 8, Type: "T", Name: "second"}) {
			t.Errorf("%+v: the second is %+v", f, all[1])
		}
		if all[300].Name != strings.Repeat("long", 50) ||
			all[599] != (symbol{Address: base + 599*8, Type: "t", Name: "name599"}) {
			t.Errorf("%+v: there are %+v and %+v", f, all[300], all[599])
		}
	}
	whole := flat(form{})
	for _, at := range []int{0x100, 0x110, len(whole) - 2600} { // the number, the names, and an offset
		b := bytes.Clone(whole)
		b[at+3] ^= 0x90
		if all, _, err := kallsyms(b); err == nil && len(all) == many && at < 0x110 {
			t.Errorf("with damage at 0x%x it still has %d names", at, len(all))
		}
	}
	if _, _, err := kallsyms(whole[:len(whole)-2000]); err == nil {
		t.Error("half a table is read")
	}
	digits := bytes.Repeat([]byte("0\x001\x002\x003\x004\x005\x006\x007\x008\x009\x00"), maxPlaces)
	if _, _, err := kallsyms(append(digits, whole...)); err == nil {
		t.Error("it looks at more places than it should")
	}
	if all, _, err := kallsyms(append(digits[20:], whole...)); err != nil || len(all) != many {
		t.Errorf("behind other digits it finds %d names, %v", len(all), err)
	}
}

func noPanic(t *testing.T, err error) {
	t.Helper()
	if errors.Is(err, tool.ErrPanic) {
		t.Fatal("it panics")
	}
}

func FuzzImage(f *testing.F) {
	f.Add(linked(), "main")
	f.Add(module(), "start")
	f.Add(flat(form{}), "_text")
	f.Add(flat(form{own: true}), "_text")
	f.Add(makeREL(), "start")
	f.Fuzz(func(t *testing.T, b []byte, name string) {
		_, _, _ = kallsyms(b) // where nothing catches a panic
		i, err := load(b)
		if err != nil {
			noPanic(t, err)
			return
		}
		if len(i.symbols) == 0 {
			t.Fatal("it has no symbols, and no error")
		}
		noPanic(t, i.disassemble(io.Discard, name, arm))
	})
}

func TestInterrupted(t *testing.T) {
	in := tooltest.File(t, module())
	tooltest.Interrupted(t, root, filepath.Dir(in), "symbols", "--in", in)
	tooltest.Interrupted(t, root, filepath.Dir(in), "disassemble", "start", "--in", in)
}
