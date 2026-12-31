// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"cmp"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/sineferro/libhootl/tools/internal/tool"
)

const (
	maxImage = 1 << 30
	maxItems = 1 << 22 // symbols
)

// symbol is a function, or data, or anything else with a name.
type symbol struct {
	Address uint64 `json:"address"` // from the beginning of the section on, if there is one
	Section string `json:"section,omitempty"`
	Size    uint64 `json:"size,omitempty"` // 0 if it is not known
	Type    string `json:"type"`           // the letter that nm has for it
	Name    string `json:"name"`

	in elf.SectionIndex
}

// place is the address of a symbol as it is printed, and as a user names it.
func (s *symbol) place() string {
	if s.Section != "" {
		return fmt.Sprintf("%s+0x%x", tool.Text(s.Section), s.Address)
	}
	return fmt.Sprintf("%016x", s.Address)
}

// image is a file of the form ELF, or the flat image of a kernel.
type image struct {
	b       []byte
	file    *elf.File // nil if it is flat
	symbols []symbol
	flat    bool // its addresses are offsets in the image
}

// load reads an image and its symbols, those of ELF or else those of kallsyms.
func load(b []byte) (i *image, err error) {
	defer tool.Caught(&err)
	i = &image{b: b}
	if bytes.HasPrefix(b, []byte(elf.ELFMAG)) {
		if i.file, err = elf.NewFile(bytes.NewReader(b)); err != nil {
			return nil, errors.New("its ELF head is damaged")
		}
		if err := i.fromELF(); err != nil || len(i.symbols) > 0 {
			return i, err
		}
	}
	all, table, err := kallsyms(b)
	if err != nil {
		if i.file != nil {
			return nil, errors.New("it has no symbols, and no kallsyms table that this program understands")
		}
		return nil, err
	}
	i.symbols, i.flat = all, table.from != fromZero
	if i.file == nil || !i.flat {
		return i, nil
	}
	i.flat = false
	var add uint64
	switch p := i.segment(table); {
	case p == nil:
		return nil, errors.New("the addresses in its kallsyms table are distances, and its heads do not tell from where")
	case table.from == fromStart:
		add = p.Vaddr
	default: // the table is as far from what it names in the memory as in the file
		add = p.Vaddr - p.Off
	}
	for n := range i.symbols {
		i.symbols[n].Address += add
	}
	return i, nil
}

// segment returns the one that the addresses of kallsyms count from: that with the table, or the first with code, which a
// kernel begins with.
func (i *image) segment(table origin) *elf.Prog {
	for _, p := range i.file.Progs {
		switch {
		case p.Type != elf.PT_LOAD:
		case table.from == fromPlace:
			if at := uint64(table.at); at >= p.Off && at-p.Off < p.Filesz { //nolint:gosec // a place in the file
				return p
			}
		case p.Flags&elf.PF_X != 0: // they are in the order of their addresses
			return p
		}
	}
	return nil
}

func (i *image) relocatable() bool { return i.file != nil && i.file.Type == elf.ET_REL }

func (i *image) section(n elf.SectionIndex) *elf.Section {
	if i.file == nil || n <= 0 || int(n) >= len(i.file.Sections) {
		return nil
	}
	return i.file.Sections[n]
}

func (i *image) fromELF() error {
	all, err := i.file.Symbols()
	if errors.Is(err, elf.ErrNoSymbols) || err == nil && len(all) == 0 {
		all, err = i.file.DynamicSymbols()
	}
	if errors.Is(err, elf.ErrNoSymbols) {
		return nil
	}
	if err != nil {
		return errors.New("its table of symbols is damaged")
	}
	if len(all) > maxItems {
		return fmt.Errorf("it has more than %d symbols", maxItems)
	}
	for _, s := range all {
		if kind := elf.ST_TYPE(s.Info); s.Name == "" || kind == elf.STT_FILE || kind == elf.STT_SECTION {
			continue
		}
		one := symbol{Address: s.Value, Size: s.Size, Name: s.Name, Type: i.letter(s), in: s.Section}
		if in := i.section(s.Section); in != nil && i.relocatable() {
			one.Section = in.Name
		}
		i.symbols = append(i.symbols, one)
	}
	slices.SortStableFunc(i.symbols, func(a, b symbol) int {
		return cmp.Or(cmp.Compare(a.in, b.in), cmp.Compare(a.Address, b.Address))
	})
	if !i.relocatable() {
		slices.SortStableFunc(i.symbols, func(a, b symbol) int { return cmp.Compare(a.Address, b.Address) })
	}
	return nil
}

// letter returns what nm prints for a symbol, small if only the file itself sees it.
func (i *image) letter(s elf.Symbol) string {
	bind, kind := elf.ST_BIND(s.Info), elf.ST_TYPE(s.Info)
	l := "?"
	in := i.section(s.Section)
	switch {
	case kind == elf.STT_GNU_IFUNC && s.Section != elf.SHN_UNDEF:
		return "i"
	case s.Section == elf.SHN_UNDEF && bind == elf.STB_WEAK && kind == elf.STT_OBJECT:
		return "v"
	case s.Section == elf.SHN_UNDEF && bind == elf.STB_WEAK:
		return "w"
	case s.Section == elf.SHN_UNDEF:
		return "U"
	case bind == elf.STB_WEAK && kind == elf.STT_OBJECT:
		return "V"
	case bind == elf.STB_WEAK:
		return "W"
	case s.Section == elf.SHN_ABS:
		l = "A"
	case s.Section == elf.SHN_COMMON:
		l = "C"
	case in == nil:
	case in.Flags&elf.SHF_EXECINSTR != 0:
		l = "T"
	case in.Type == elf.SHT_NOBITS:
		l = "B"
	case in.Flags&elf.SHF_WRITE != 0:
		l = "D"
	case in.Flags&elf.SHF_ALLOC != 0:
		l = "R"
	default:
		l = "N"
	}
	if bind == elf.STB_LOCAL {
		l = strings.ToLower(l)
	}
	return l
}

// relocations returns what is put into the places of a section when the file is linked or loaded: the names of symbols, with what
// is added to their addresses.
func (i *image) relocations(of elf.SectionIndex, body []byte) (map[uint64]string, error) {
	o, wide := i.file.ByteOrder, i.file.Class == elf.ELFCLASS64
	all := map[uint64]string{}
	symbols, err := i.file.Symbols()
	if err != nil && !errors.Is(err, elf.ErrNoSymbols) {
		return nil, errors.New("its table of symbols is damaged")
	}
	for _, s := range i.file.Sections {
		if s.Type != elf.SHT_RELA && s.Type != elf.SHT_REL || elf.SectionIndex(s.Info) != of {
			continue
		}
		b, err := s.Data()
		if err != nil {
			return nil, errors.New("the relocations of its section are damaged")
		}
		size := 8
		if wide {
			size = 16
		}
		if s.Type == elf.SHT_RELA {
			size += size / 2
		}
		for ; len(b) >= size; b = b[size:] {
			var at uint64
			var number, kind uint32
			var add int64
			if wide {
				info := o.Uint64(b[8:])
				at, number, kind = o.Uint64(b), uint32(info>>32), uint32(info) //nolint:gosec // two halves
				if s.Type == elf.SHT_RELA {
					add = int64(o.Uint64(b[16:])) //nolint:gosec // it has a sign
				}
			} else {
				info := o.Uint32(b[4:])
				at, number, kind = uint64(o.Uint32(b)), info>>8, info&0xff
				if s.Type == elf.SHT_RELA {
					add = int64(int32(o.Uint32(b[8:]))) //nolint:gosec // it has a sign
				}
			}
			known := true
			if s.Type == elf.SHT_REL {
				if t := elf.R_ARM(kind); t == elf.R_ARM_V4BX || t == elf.R_ARM_NONE {
					continue // it only marks a place
				}
				add, known = addend(o, elf.R_ARM(kind), body, at)
			}
			if all[at] = i.target(symbols, number, add); !known {
				all[at] += ", and what is in the word"
			}
		}
	}
	return all, nil
}

// addend returns the number that a relocation for arm has in the place itself, if the program knows how it is written there.
func addend(o binary.ByteOrder, kind elf.R_ARM, b []byte, at uint64) (int64, bool) {
	if at > uint64(len(b)) || uint64(len(b))-at < 4 {
		return 0, false
	}
	word := o.Uint32(b[at:])
	switch kind {
	case elf.R_ARM_ABS32, elf.R_ARM_REL32:
		return int64(int32(word)), true //nolint:gosec // it has a sign
	case elf.R_ARM_PC24, elf.R_ARM_CALL, elf.R_ARM_JUMP24:
		return int64(int32(word<<8)>>6) + 8, true //nolint:gosec // the program counter is two instructions further
	case elf.R_ARM_MOVW_ABS_NC, elf.R_ARM_MOVT_ABS:
		return int64(int16(word>>4&0xf000 | word&0xfff)), true //nolint:gosec // it has a sign
	default:
		return 0, false
	}
}

func (i *image) target(symbols []elf.Symbol, number uint32, add int64) string {
	name := "*ABS*"
	switch {
	case number == 0:
	case int64(number) > int64(len(symbols)):
		name = fmt.Sprintf("symbol %d, which is not there", number)
	default:
		s := symbols[number-1] // the first of the table is none, and debug/elf leaves it out
		if name = s.Name; elf.ST_TYPE(s.Info) == elf.STT_SECTION && name == "" {
			if in := i.section(s.Section); in != nil {
				name = in.Name
			}
		}
	}
	return plus(name, add)
}

func plus(name string, add int64) string {
	switch {
	case add > 0:
		return fmt.Sprintf("%s+0x%x", name, add)
	case add < 0:
		return fmt.Sprintf("%s-0x%x", name, -add)
	default:
		return name
	}
}

// order returns the order of the bytes of what is not an instruction.
func (i *image) order() binary.ByteOrder {
	if i.file != nil {
		return i.file.ByteOrder
	}
	return binary.LittleEndian
}
