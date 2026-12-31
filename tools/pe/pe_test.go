// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/tools/internal/scan"
	"github.com/sineferro/libhootl/tools/internal/tooltest"
)

const (
	rsds = "RSDS\x33\x22\x11\x00\x55\x44\x77\x66\x88\x99\xaa\xbb\xcc\xdd\xee\xff\x03\x00\x00\x00C:\\out\\Some.Module.pdb\x00"
	nb10 = "NB10\x00\x00\x00\x00\x44\x33\x22\x11\x02\x00\x00\x00/build/DxeCore.dll\x00"
)

type options struct {
	narrow  bool // the form for 32 bits
	loaded  bool
	machine uint16
	record  string
	tables  uint32
	symbols uint32 // where the table of them is
}

// makePE makes a file with a section of code at 0x200, which is loaded at 0x1000, and one of data at 0x400 for 0x2000. That has
// the debug directory, and behind it the record.
func makePE(o options) []byte {
	b := bytes.NewBuffer(append([]byte("MZ"), make([]byte, 62)...))
	b.Bytes()[60] = 0x50
	b.WriteString(strings.Repeat("-", 16) + "PE\x00\x00")
	var option any = pe.OptionalHeader64{Magic: 0x20b, AddressOfEntryPoint: 0x1010, ImageBase: 0x180000000, SizeOfImage: 0x3000,
		SizeOfHeaders: 0x200, Subsystem: 11, NumberOfRvaAndSizes: o.tables,
		DataDirectory: [16]pe.DataDirectory{4: {VirtualAddress: 0x600, Size: 0x30}, 6: {VirtualAddress: 0x2010, Size: 28}}}
	if o.narrow {
		option = pe.OptionalHeader32{Magic: 0x10b, AddressOfEntryPoint: 0x1010, ImageBase: 0x10000, SizeOfImage: 0x3000,
			SizeOfHeaders: 0x200, Subsystem: 10, NumberOfRvaAndSizes: o.tables,
			DataDirectory: [16]pe.DataDirectory{6: {VirtualAddress: 0x2010, Size: 28}}}
	}
	for _, v := range []any{
		pe.FileHeader{Machine: o.machine, NumberOfSections: 2, TimeDateStamp: 0x12345678, PointerToSymbolTable: o.symbols,
			NumberOfSymbols: 9, SizeOfOptionalHeader: uint16(binary.Size(option))},
		option,
		pe.SectionHeader32{Name: [8]uint8{'.', 't', 'e', 'x', 't'}, VirtualSize: 0x20, VirtualAddress: 0x1000,
			SizeOfRawData: 0x200, PointerToRawData: 0x200, Characteristics: 0x60000020},
		pe.SectionHeader32{Name: [8]uint8{'.', 'd', 'a', 't', 'a'}, VirtualSize: 0x900, VirtualAddress: 0x2000,
			SizeOfRawData: 0x200, PointerToRawData: 0x400, Characteristics: 0xc0000040},
	} {
		if err := binary.Write(b, le, v); err != nil {
			panic(err)
		}
	}
	size, text, data := 0x630, 0x200, 0x400
	if o.loaded {
		size, text, data = 0x3000, 0x1000, 0x2000
	}
	all := append(b.Bytes(), make([]byte, size-b.Len())...)
	copy(all[text:], "code")
	for i, v := range []uint32{0, 0x12345678, 0, 2, uint32(len(o.record)), 0x2030, 0x430} {
		le.PutUint32(all[data+0x10+4*i:], v)
	}
	copy(all[data+0x30:], o.record)
	return all
}

func plain(record string) options { return options{machine: 0x8664, record: record, tables: 16} }

func TestShow(t *testing.T) {
	const sections = `section .text    r-x offset 0x200 size 0x200, address 0x1000 size 0x20
section .data    rw- offset 0x400 size 0x200, address 0x2000 size 0x900
`
	loaded, narrow, few := plain(rsds), plain(nb10), plain(rsds)
	loaded.loaded = true
	narrow.narrow, narrow.machine = true, 0x1c2
	few.tables = 4
	for _, c := range []struct {
		name string
		o    options
		want string
	}{
		{"of 64 bits", plain(rsds), `UEFI driver for x86_64, 0x630 bytes, and 0x3000 when it is loaded
base 0x180000000, entry 0x1010, stamp 0x12345678
` + sections + `debug CodeView: offset 0x430, address 0x2030, size 0x2f
  C:\out\Some.Module.pdb, id 00112233-4455-6677-8899-aabbccddeeff, age 3
`},
		{"of 32 bits", narrow, `UEFI application for arm, 0x600 bytes, and 0x3000 when it is loaded
base 0x10000, entry 0x1010, stamp 0x12345678
` + sections + `debug CodeView: offset 0x430, address 0x2030, size 0x23
  /build/DxeCore.dll, id 11223344, age 2
`},
		{"in memory", loaded, `UEFI driver for x86_64, 0x630 bytes, and 0x3000 when it is loaded
base 0x180000000, entry 0x1010, stamp 0x12345678
it is loaded: what is in it is at the addresses, and not at the offsets
` + sections + `debug CodeView: offset 0x430, address 0x2030, size 0x2f
  C:\out\Some.Module.pdb, id 00112233-4455-6677-8899-aabbccddeeff, age 3
`},
		{"without a name", plain("????"), `UEFI driver for x86_64, 0x630 bytes, and 0x3000 when it is loaded
base 0x180000000, entry 0x1010, stamp 0x12345678
` + sections + "debug CodeView: offset 0x430, address 0x2030, size 0x4\n"},
		{"with few tables", few, `UEFI driver for x86_64, 0x600 bytes, and 0x3000 when it is loaded
base 0x180000000, entry 0x1010, stamp 0x12345678
` + sections},
	} {
		in := tooltest.File(t, append([]byte("before"), makePE(c.o)...))
		if got := tooltest.OK(t, root(), "show", "--in", in, "--at", "6"); got != c.want {
			t.Errorf("one %s: it prints\n%s\nwant\n%s", c.name, got, c.want)
		}
		tooltest.Fails(t, 1, root(), "show", "--in", in)
	}
}

func TestList(t *testing.T) {
	loaded := plain(nb10)
	loaded.loaded = true
	image := slices.Concat([]byte("MZ is not enough"), makePE(plain(rsds)), []byte("odd"), makePE(loaded), makePE(plain("")))
	in := tooltest.File(t, image)
	want := `0x10        0x630     UEFI driver, x86_64: Some.Module
0x643       0x630     UEFI driver, x86_64: DxeCore
0x3643      0x630     UEFI driver, x86_64: -
`
	if got := tooltest.OK(t, root(), "list", "--in", in); got != want {
		t.Errorf("it prints\n%s\nwant\n%s", got, want)
	}
	var all []file
	if err := json.Unmarshal([]byte(tooltest.OK(t, root(), "list", "--json", "--in", in, "--at", "0x11")), &all); err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].At != 0x643 || !all[0].Loaded || all[1].Loaded || all[0].Debug[0].Path != "/build/DxeCore.dll" ||
		all[0].Sections[1].Address != 0x2000 {
		t.Errorf("as JSON a part has %+v", all)
	}
	tooltest.Fails(t, 1, root(), "list", "--in", tooltest.File(t, image[:200]))
}

func TestDamage(t *testing.T) {
	whole := makePE(plain(rsds))
	const head = 0x50 + 4 // of the file, behind which is that of its form
	change := func(at int, v uint16) []byte {
		b := bytes.Clone(whole)
		le.PutUint16(b[at:], v)
		return b
	}
	for name, b := range map[string][]byte{"no signature": change(0x50, 0), "another form": change(head+20, 0x20c),
		"no head": change(head+16, 0), "a head past the end": change(60, 0xffff),
		"cut in its head": whole[:0x90], "nothing": nil} {
		if _, err := parse(&scan.Area{R: bytes.NewReader(b), Size: int64(len(b))}, 0); err == nil {
			t.Errorf("with %s it is read", name)
		}
	}
	for _, c := range []struct {
		name string
		b    []byte
		want string
		in   int // sections
	}{
		{"many sections", change(head+2, 0xffff), "it says that it has 65535 sections, which were not read", 0},
		{"more sections than the file has", append(change(head+2, 1000)[:0x200:0x200], make([]byte, 100)...),
			"its sections go past the end of the image", 6},
		{"a lost debug directory", change(head+20+112+6*8+2, 0x7f00), "its debug directory is not where it says", 2},
	} {
		f, err := parse(&scan.Area{R: bytes.NewReader(c.b), Size: int64(len(c.b))}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(f.Notes) == 0 || f.Notes[0] != c.want || len(f.Sections) != c.in {
			t.Errorf("with %s it has %d sections and says %q", c.name, len(f.Sections), f.Notes)
		}
	}
	// The name may have anything in it, and a terminal gets none of that.
	in := tooltest.File(t, makePE(plain("RSDS"+strings.Repeat("\x00", 20)+"\x1b[2J.pdb\x00")))
	if got := tooltest.OK(t, root(), "list", "--in", in); !strings.HasSuffix(got, `: "\x1b[2J"`+"\n") {
		t.Errorf("it prints %q", got)
	}
}

func note(t *testing.T, b []byte) string {
	t.Helper()
	f, err := parse(&scan.Area{R: bytes.NewReader(b), Size: int64(len(b))}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(f.Notes, "; ")
}

func TestSymbols(t *testing.T) {
	o := plain(rsds)
	o.symbols = 0x630
	b := append(makePE(o), make([]byte, 9*18)...)
	b = append(b, "\x17\x00\x00\x00.a_long_name\x00/more\x00behind"...)
	b = bytes.Replace(b, []byte(".text"), []byte("/4\x00\x00\x00"), 1)
	b = bytes.Replace(b, []byte(".data"), []byte("/99\x00\x00"), 1)
	in := tooltest.File(t, append([]byte("before"), b...))
	got := tooltest.OK(t, root(), "show", "--in", in, "--at", "6")
	if !strings.HasPrefix(got, "UEFI driver for x86_64, 0x6e9 bytes,") || !strings.Contains(got, "\nsection .a_long_name r-x") ||
		!strings.Contains(got, "\nsection /99      rw-") || strings.Contains(got, "!") {
		t.Errorf("it prints\n%s", got)
	}
	const past = "it goes past the end of the image"
	whole := makePE(plain(rsds))
	o.loaded = true
	for name, c := range map[string]struct {
		b    []byte
		want string
	}{
		"whole":                {whole, ""},
		"cut in a signature":   {whole[:0x62f], past},
		"cut in a section":     {whole[:0x500], past},
		"cut in its symbols":   {b[:0x640], past},
		"cut in its names":     {b[:0x6e8], past},
		"loaded, with symbols": {makePE(o), "its size as a file is without its symbols, which are not loaded"},
	} {
		if got := note(t, c.b); got != c.want {
			t.Errorf("%s: it says %q, want %q", name, got, c.want)
		}
	}
	want := "0x0         0x630     UEFI driver, x86_64: Some.Module\n                      ! " + past + "\n"
	if got := tooltest.OK(t, root(), "list", "--in", tooltest.File(t, whole[:0x500])); got != want {
		t.Errorf("of one that is cut it prints\n%s\nwant\n%s", got, want)
	}
}

func FuzzFile(f *testing.F) {
	for _, record := range []string{rsds, nb10, ""} {
		o := plain(record)
		f.Add(makePE(o))
		o.loaded, o.narrow = true, true
		f.Add(makePE(o))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		all, err := files(&scan.Area{R: bytes.NewReader(b), Size: int64(len(b))})
		if (err == nil) != (len(all) > 0) {
			t.Fatalf("%d files, %v", len(all), err)
		}
		for _, one := range all {
			if one.At < 0 || one.At >= int64(len(b)) || one.Size < 0 || len(one.Debug) > maxEntries || len(one.Name) > maxPath {
				t.Fatalf("it is %+v", one)
			}
			if err := one.write(&strings.Builder{}); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestModule(t *testing.T) {
	for name, want := range map[string]string{`C:\a\B.pdb`: "B", "/x/y.debug": "y", "z": "z", `a/b\c.d.e`: "c.d"} {
		if got := module(name); got != want {
			t.Errorf("the module of %s is %q", name, got)
		}
	}
}

func TestInterrupted(t *testing.T) {
	in := tooltest.File(t, makePE(plain("")))
	tooltest.Interrupted(t, root, filepath.Dir(in), "list", "--in", in)
	tooltest.Interrupted(t, root, filepath.Dir(in), "show", "--in", in)
}
