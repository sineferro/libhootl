// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/sineferro/libhootl/tools/internal/coff"
	"github.com/sineferro/libhootl/tools/internal/scan"
)

const (
	maxSections = 1024
	maxEntries  = 64   // in the debug directory
	maxPath     = 1024 // the bytes of the name of a file with symbols
)

var le = binary.LittleEndian

// file is what the head of a PE file says.
type file struct {
	At         int64        `json:"at"`
	Size       int64        `json:"size"` // as a file
	Machine    string       `json:"machine"`
	Subsystem  string       `json:"subsystem"`
	Name       string       `json:"name,omitempty"` // of the file with its symbols, without the directory and the ending
	Loaded     bool         `json:"loaded"`         // whether it is in memory, where its sections are at other places
	Stamp      uint32       `json:"stamp"`          // the time of its making, or a hash
	Entry      uint32       `json:"entry"`          // from the base on, as every address here
	Base       uint64       `json:"base"`
	SizeLoaded uint32       `json:"sizeLoaded"`
	Sections   []section    `json:"sections"`
	Debug      []debugEntry `json:"debug"`
	Notes      []string     `json:"notes,omitempty"`

	heads   uint32 // the bytes before the sections
	symbols int64  // where the table of them is in the file, or 0
	strings int64  // where the long names begin, which are behind that table
}

type section struct {
	Name       string `json:"name"`
	Offset     uint32 `json:"offset"`
	Size       uint32 `json:"size"`
	Address    uint32 `json:"address"`
	SizeLoaded uint32 `json:"sizeLoaded"`
	Rights     string `json:"rights"`
}

// debugEntry is an entry of the debug directory.
type debugEntry struct {
	Kind    string `json:"kind"`
	Offset  uint32 `json:"offset"`
	Address uint32 `json:"address"`
	Size    uint32 `json:"size"`
	Path    string `json:"path,omitempty"` // of the file with the symbols
	ID      string `json:"id,omitempty"`   // what that file has too
	Age     uint32 `json:"age,omitempty"`
}

const codeView = 2 // the kind of an entry that names a file with symbols

var errFile = errors.New("there is no PE file at this place")

// parse reads the heads of the file at that place. debug/pe has the types for it. Its reader is not taken, as it also reads the
// symbols and relocations, and refuses the file if these are not there, as in a dump of memory, and some processors of UEFI.
func parse(a *scan.Area, at int64) (*file, error) {
	dos := a.Bytes(at, 64)
	if dos == nil || dos[0] != 'M' || dos[1] != 'Z' {
		return nil, errFile
	}
	head := int64(le.Uint32(dos[60:]))
	b := a.Bytes(at+head, 24)
	if head < 4 || b == nil || string(b[:4]) != "PE\x00\x00" {
		return nil, errFile
	}
	var h pe.FileHeader
	_, _ = binary.Decode(b[4:], le, &h)
	option := a.Bytes(at+head+24, int64(h.SizeOfOptionalHeader))
	if len(option) < 2 {
		return nil, errFile
	}
	f := &file{At: at, Machine: coff.Machine(h.Machine), Stamp: h.TimeDateStamp, Sections: []section{}, Debug: []debugEntry{}}
	var tables [16]pe.DataDirectory
	var many uint32
	full := slices.Concat(option, make([]byte, 256)) // it may have fewer tables than the type
	switch le.Uint16(option) {
	case 0x10b:
		var o pe.OptionalHeader32
		_, _ = binary.Decode(full, le, &o)
		f.Subsystem, f.Entry = coff.Subsystem(o.Subsystem), o.AddressOfEntryPoint
		f.Base, f.SizeLoaded = uint64(o.ImageBase), o.SizeOfImage
		f.heads, tables, many = o.SizeOfHeaders, o.DataDirectory, o.NumberOfRvaAndSizes
	case 0x20b:
		var o pe.OptionalHeader64
		_, _ = binary.Decode(full, le, &o)
		f.Subsystem, f.Entry = coff.Subsystem(o.Subsystem), o.AddressOfEntryPoint
		f.Base, f.SizeLoaded = o.ImageBase, o.SizeOfImage
		f.heads, tables, many = o.SizeOfHeaders, o.DataDirectory, o.NumberOfRvaAndSizes
	default:
		return nil, errFile
	}
	f.Size = int64(f.heads)
	if err := f.sections(a, at+head+24+int64(h.SizeOfOptionalHeader), int(h.NumberOfSections)); err != nil {
		f.Notes = append(f.Notes, err.Error())
	}
	if many > pe.IMAGE_DIRECTORY_ENTRY_SECURITY { // the only table that is behind the sections, and has an offset
		t := tables[pe.IMAGE_DIRECTORY_ENTRY_SECURITY]
		if t.Size > 0 {
			f.Size = max(f.Size, int64(t.VirtualAddress)+int64(t.Size))
		}
	}
	if t := tables[pe.IMAGE_DIRECTORY_ENTRY_DEBUG]; many > pe.IMAGE_DIRECTORY_ENTRY_DEBUG && t.Size > 0 {
		f.debug(a, t)
	}
	if h.PointerToSymbolTable != 0 {
		f.symbols = int64(h.PointerToSymbolTable)
		f.strings = f.symbols + 18*int64(h.NumberOfSymbols)
	}
	f.behind(a)
	return f, nil
}

// behind reads what is behind the sections, and looks whether the image has all of the file. In memory only the sections are.
func (f *file) behind(a *scan.Area) {
	if f.Loaded {
		if f.symbols != 0 {
			f.Notes = append(f.Notes, "its size as a file is without its symbols, which are not loaded")
		}
		return
	}
	if f.symbols != 0 {
		size := uint32(4) // of the names, with this number
		if b := a.Bytes(f.At+f.strings, 4); b != nil {
			size = max(size, le.Uint32(b))
		}
		f.Size = max(f.Size, f.strings+int64(size))
		for i := range f.Sections {
			f.Sections[i].Name = f.long(a, f.Sections[i].Name, size)
		}
	}
	if f.Size > a.Size-f.At {
		f.Notes = append(f.Notes, "it goes past the end of the image")
	}
}

// long returns the name of a section that has more than 8 bytes. The section has only a number: where the name is.
func (f *file) long(a *scan.Area, name string, size uint32) string {
	number, is := strings.CutPrefix(name, "/")
	at, err := strconv.ParseUint(number, 10, 32)
	if !is || err != nil || uint32(at) >= size {
		return name
	}
	from := f.At + f.strings + int64(at) //nolint:gosec // it has 32 bits
	b, _, ended := bytes.Cut(a.Bytes(from, min(f.strings+int64(size)+f.At-from, maxPath, a.Size-from)), []byte{0})
	if !ended {
		return name
	}
	return string(b)
}

func (f *file) sections(a *scan.Area, at int64, n int) error {
	if n > maxSections {
		return fmt.Errorf("it says that it has %d sections, which were not read", n)
	}
	for i := range n {
		var h pe.SectionHeader32
		b := a.Bytes(at+int64(i)*40, 40)
		if b == nil {
			return errors.New("its sections go past the end of the image")
		}
		_, _ = binary.Decode(b, le, &h)
		rights := []byte("---")
		for j, bit := range []uint32{pe.IMAGE_SCN_MEM_READ, pe.IMAGE_SCN_MEM_WRITE, pe.IMAGE_SCN_MEM_EXECUTE} {
			if h.Characteristics&bit != 0 {
				rights[j] = "rwx"[j]
			}
		}
		name, _, _ := bytes.Cut(h.Name[:], []byte{0})
		f.Sections = append(f.Sections, section{string(name), h.PointerToRawData, h.SizeOfRawData, h.VirtualAddress,
			h.VirtualSize, string(rights)})
		if h.PointerToRawData != 0 {
			f.Size = max(f.Size, int64(h.PointerToRawData)+int64(h.SizeOfRawData))
		}
	}
	return nil
}

// offset returns where in the file an address is.
func (f *file) offset(address uint32) (uint32, bool) {
	for _, s := range f.Sections {
		if address >= s.Address && address-s.Address < s.Size {
			return s.Offset + (address - s.Address), true
		}
	}
	return address, address < f.heads
}

var debugKinds = map[uint32]string{1: "COFF", 2: "CodeView", 3: "FPO", 4: "misc", 5: "exception", 6: "fixup", 12: "features",
	13: "POGO", 14: "ILTCG", 16: "reproducible", 20: "characteristics"}

// debug reads the debug directory. In a dump of memory it is at its address, and in a file at the offset that belongs to it. Only
// what it leads to tells which one it is.
func (f *file) debug(a *scan.Area, table pe.DataDirectory) {
	read := func(loaded bool) (all []debugEntry, named bool) {
		at, ok := table.VirtualAddress, true
		if !loaded {
			at, ok = f.offset(at)
		}
		for i := range min(table.Size/28, maxEntries) {
			b := a.Bytes(f.At+int64(at)+int64(i)*28, 28)
			if !ok || b == nil {
				break
			}
			kind := le.Uint32(b[12:])
			e := debugEntry{Kind: debugKinds[kind], Size: le.Uint32(b[16:]), Address: le.Uint32(b[20:]),
				Offset: le.Uint32(b[24:])}
			if e.Kind == "" {
				e.Kind = fmt.Sprintf("kind %d", kind)
			}
			if kind == codeView {
				from := e.Offset
				if loaded {
					from = e.Address
				}
				named = e.symbols(a.Bytes(f.At+int64(from), min(int64(e.Size), 24+maxPath))) || named
			}
			all = append(all, e)
		}
		return all, named
	}
	all, named := read(false)
	if !named {
		if others, found := read(true); found {
			all, f.Loaded = others, true
		}
	}
	if len(all) == 0 {
		f.Notes = append(f.Notes, "its debug directory is not where it says")
		return
	}
	f.Debug = all
	for _, e := range all {
		if e.Path != "" && f.Name == "" {
			f.Name = module(e.Path)
		}
	}
}

// module returns the name of a file without its directory and its ending.
func module(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	return strings.TrimSuffix(name, path.Ext(name))
}

// symbols reads a record that says which file has the symbols.
func (e *debugEntry) symbols(b []byte) bool {
	var name []byte
	switch {
	case len(b) > 24 && string(b[:4]) == "RSDS":
		e.ID = fmt.Sprintf("%08x-%04x-%04x-%x-%x", le.Uint32(b[4:]), le.Uint16(b[8:]), le.Uint16(b[10:]), b[12:14], b[14:20])
		e.Age, name = le.Uint32(b[20:]), b[24:]
	case len(b) > 16 && string(b[:4]) == "NB10":
		e.ID, e.Age, name = fmt.Sprintf("%08x", le.Uint32(b[8:])), le.Uint32(b[12:]), b[16:]
	default:
		return false
	}
	name, _, _ = bytes.Cut(name, []byte{0})
	e.Path = string(name)
	return true
}
