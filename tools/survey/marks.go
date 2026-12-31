// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"compress/gzip"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"strings"
	"sync"

	lz "github.com/ulikunitz/xz/lzma"

	"github.com/sineferro/libhootl/encoding/cpio"
	"github.com/sineferro/libhootl/firmware/fdt"
	"github.com/sineferro/libhootl/tools/internal/coff"
	"github.com/sineferro/libhootl/tools/internal/scan"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

// finding is something that the program knows.
type finding struct {
	At    int64  `json:"at"`
	Size  int64  `json:"size,omitempty"` // 0 if its head does not say it
	Past  bool   `json:"past,omitempty"` // it goes past the end of the image
	Kind  string `json:"kind"`
	About string `json:"about,omitempty"`
}

// mark is how something begins. Few bytes are often there by chance, so check looks at more of it.
type mark struct {
	kind, is string
	back     int64                                                            // how far the bytes are behind the beginning
	check    func(a *scan.Area, at int64) (size int64, about string, ok bool) // size may be cut
}

const cut = -1 // the size of what goes past the end of the image, and does not say how far

const (
	maxTree    = 64 << 20 // the bytes of a device tree that is parsed
	maxVersion = 512      // the bytes of the version of a kernel
	maxEntries = 1 << 20  // the entries of an archive that are counted
	maxUnpack  = 1 << 20  // the bytes that are read to see whether something can be unpacked
)

var le, be = binary.LittleEndian, binary.BigEndian

var marks = []mark{
	{"device tree", "\xd0\x0d\xfe\xed", 0, tree},
	{"U-Boot image", "\x27\x05\x19\x56", 0, legacy},
	{"squashfs", "hsqs", 0, squashfs},
	{"ext", "\x53\xef", 1024 + 0x38, ext},
	{"GPT", "EFI PART", 0, gpt},
	{"cpio", "070701", 0, archive},
	{"cpio", "070702", 0, archive},
	{"gzip", "\x1f\x8b\x08", 0, zipped},
	{"lz4", "\x04\x22\x4d\x18", 0, lz4},
	{"lz4", "\x02\x21\x4c\x18", 0, legacyLZ4},
	{"bzip2", "1AY&SY", 4, bzip2},
	{"cramfs", "Compressed ROMFS", 16, cramfs},
	{"xz", "\xfd7zXZ\x00", 0, xz},
	{"zstd", "\x28\xb5\x2f\xfd", 0, zstandard},
	{"lzma", "\x5d\x00\x00", 0, lzma},
	{"ELF", "\x7fELF", 0, elfFile},
	{"PE", "MZ", 0, peFile},
	{"UEFI volume", "_FVH", 0x28, volume},
	{"flash descriptor", "\x5a\xa5\xf0\x0f", 0x10, descriptor},
	{"Linux version", "Linux version ", 0, linux},
}

func tree(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 40)
	if h == nil {
		return 0, "", false
	}
	size, structure := int64(be.Uint32(h[4:])), int64(be.Uint32(h[8:]))
	// Its first word is the beginning of a node, or one that is left out. This saves reading much for nothing.
	if first := a.Bytes(at+structure, 4); structure+4 > size || first == nil || be.Uint32(first) != 1 && be.Uint32(first) != 4 {
		return 0, "", false
	}
	if size > a.Size-at {
		return size, "", true
	}
	if size > maxTree {
		return size, "too large to be looked at", true
	}
	t, err := fdt.Parse(a.Bytes(at, size))
	if err != nil {
		return size, "damaged", true
	}
	root, _ := t.Node("/")
	nodes, images := 0, 0
	for path := range t.Nodes() {
		if nodes++; strings.HasPrefix(path, "/images/") && strings.Count(path, "/") == 2 {
			images++
		}
	}
	about := []string{several(nodes, "node")}
	if images > 0 {
		about[0] = "FIT with " + several(images, "image")
	}
	for _, name := range []string{"description", "model", "compatible"} {
		if v, ok := root.Property(name); ok && len(v) > 1 {
			about = append(about, words(v))
			break
		}
	}
	return size, strings.Join(about, ", "), true
}

func several(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%d %s", n, what)
}

// words returns the text at the beginning of b, up to a zero.
func words(b []byte) string {
	b, _, _ = bytes.Cut(b, []byte{0})
	return string(b[:min(len(b), 128)])
}

func legacy(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 64)
	if h == nil {
		return 0, "", false
	}
	sum := be.Uint32(h[4:])
	clear(h[4:8])
	if crc32.ChecksumIEEE(h) != sum {
		return 0, "", false
	}
	return 64 + int64(be.Uint32(h[12:])), words(h[32:]), true
}

func squashfs(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 96)
	if h == nil {
		return 0, "", false
	}
	block, log, by, size := le.Uint32(h[12:]), le.Uint16(h[22:]), int(le.Uint16(h[20:])), le.Uint64(h[40:])
	if le.Uint16(h[28:]) != 4 || log < 12 || log > 20 || block != 1<<log || size < 96 || size > 1<<62 {
		return 0, "", false
	}
	names := []string{1: "gzip", "lzma", "lzo", "xz", "lz4", "zstd"}
	if by < 1 || by >= len(names) {
		return 0, "", false
	}
	return int64(size), names[by] + ", " + several(int(le.Uint32(h[4:])), "inode"), true
}

func ext(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at+1024, 1024)
	if h == nil {
		return 0, "", false
	}
	inodes, count, log, first, group := le.Uint32(h), uint64(le.Uint32(h[4:])), le.Uint32(h[0x18:]), le.Uint32(h[0x14:]),
		le.Uint32(h[0x20:])
	compatible, needed := le.Uint32(h[0x5c:]), le.Uint32(h[0x60:])
	// The copies of the superblock name the group that they are in.
	if log > 6 || inodes == 0 || count == 0 || le.Uint32(h[0x4c:]) > 1 || group == 0 || group > 8<<(10+log) || first > 1 ||
		le.Uint16(h[0x5a:]) != 0 {
		return 0, "", false
	}
	about := "ext2"
	if needed&0x40 != 0 { // extents
		about = "ext4"
	} else if compatible&4 != 0 { // a journal
		about = "ext3"
	}
	if needed&0x80 != 0 { // 64 bits
		count |= uint64(le.Uint32(h[0x150:])) << 32
	}
	if count > 1<<44 {
		return 0, "", false
	}
	if name := words(h[0x78:0x88]); name != "" {
		about += ", " + name
	}
	return int64(count << (10 + log)), about, true //nolint:gosec // less than 1<<60
}

func gpt(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 92)
	if h == nil {
		return 0, "", false
	}
	sum := le.Uint32(h[16:])
	clear(h[16:20])
	if le.Uint32(h[12:]) != 92 || crc32.ChecksumIEEE(h) != sum {
		return 0, "", false
	}
	about := "the copy at the end of a disk"
	if le.Uint64(h[24:]) == 1 {
		about = "the one at the beginning of a disk"
	}
	return 92, about, true
}

func archive(a *scan.Area, at int64) (int64, string, bool) {
	r := &counted{r: io.NewSectionReader(a, at, a.Size-at)}
	entries := cpio.NewReader(r)
	for n := 0; ; n++ {
		_, err := entries.Next()
		switch {
		case errors.Is(err, io.EOF):
			return r.n, several(n, "file"), true
		case err != nil && n == 0:
			return 0, "", false
		case err != nil:
			return r.n, "damaged after " + several(n, "file"), true
		case n == maxEntries:
			return r.n, "more than " + several(n, "file"), true
		}
	}
}

// counted counts what is read of it.
type counted struct {
	r io.Reader
	n int64
}

func (c *counted) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n += int64(n)
	return n, err
}

// unzip has readers that were used before, as an image can have very many places that look like a gzip.
var unzip = sync.Pool{New: func() any { return new(gzip.Reader) }}

func zipped(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 10)
	if h == nil || h[3]&0xe0 != 0 || h[8] != 0 && h[8] != 2 && h[8] != 4 {
		return 0, "", false
	}
	z := unzip.Get().(*gzip.Reader)
	defer unzip.Put(z)
	if err := z.Reset(io.NewSectionReader(a, at, min(a.Size-at, maxUnpack))); err != nil {
		return 0, "", false
	}
	z.Multistream(false) // what is behind it is not looked at
	name := words([]byte(z.Name))
	// What is no gzip hardly ever unpacks this far.
	_, err := io.CopyN(io.Discard, z, 1024)
	switch {
	case err == nil, errors.Is(err, io.EOF):
		return 0, name, true
	case errors.Is(err, io.ErrUnexpectedEOF) && a.Size-at <= maxUnpack:
		return cut, name, true
	case errors.Is(err, gzip.ErrChecksum):
		return 0, with(name, "damaged"), true
	default:
		return 0, "", false
	}
}

// with joins what is known of a finding.
func with(about, more string) string {
	if about == "" {
		return more
	}
	return about + ", " + more
}

// lz4 goes along the blocks of a frame, each of which says how long it is.
func lz4(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 6)
	if h == nil || h[4]>>6 != 1 || h[4]&2 != 0 || h[5]&0x8f != 0 || h[5]>>4 < 4 {
		return 0, "", false
	}
	has := func(bit byte, size int64) int64 {
		if h[4]&bit == 0 {
			return 0
		}
		return size
	}
	size := 7 + has(8, 8) + has(1, 4) // with the size of the content, and the number of a dictionary
	for {
		b := a.Bytes(at+size, 4)
		if b == nil {
			return cut, "", true
		}
		block := int64(le.Uint32(b) & (1<<31 - 1)) // the highest bit says that it is not packed
		if size += 4; block == 0 {
			return size + has(4, 4), "", true
		}
		if block > 1<<(8+2*(h[5]>>4)) {
			return 0, "damaged", true
		}
		size += block + has(0x10, 4)
	}
}

func legacyLZ4(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 8)
	const most = 8<<20 + 8<<20/255 + 16 // what 8 MiB can become
	return 0, "the legacy form", h != nil && le.Uint32(h[4:]) > 0 && le.Uint32(h[4:]) <= most
}

func bzip2(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 4)
	return 0, "", h != nil && string(h[:3]) == "BZh" && h[3] >= '1' && h[3] <= '9'
}

func cramfs(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 64)
	if h == nil {
		return 0, "", false
	}
	const magic = 0x28cd3d45
	var o binary.ByteOrder = le
	if be.Uint32(h) == magic {
		o = be
	}
	if o.Uint32(h) != magic {
		return 0, "", false
	}
	name := words(h[48:])
	if o.Uint32(h[8:])&1 == 0 { // the first version, whose head has no size
		return 0, name, true
	}
	return int64(o.Uint32(h[4:])), strings.TrimSuffix(several(int(o.Uint32(h[44:])), "file")+", "+name, ", "), true
}

func xz(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 12)
	return 0, "", h != nil && crc32.ChecksumIEEE(h[6:8]) == le.Uint32(h[8:])
}

func zstandard(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 9)
	if h == nil || h[4]&8 != 0 { // a bit that is reserved
		return 0, "", false
	}
	single := h[4]&0x20 != 0 // there is no size of a window, and always one of the content
	head := int64(5) + []int64{0, 1, 2, 4}[h[4]&3] + []int64{0, 2, 4, 8}[h[4]>>6]
	if !single {
		if head++; h[5]>>3 > 21 { // a window of more than 2 GiB
			return 0, "", false
		}
	} else if h[4]>>6 == 0 {
		head++
	}
	first := a.Bytes(at+head, 3)
	if first == nil {
		return 0, "", false
	}
	block := uint32(first[0]) | uint32(first[1])<<8 | uint32(first[2])<<16
	return 0, "", block>>1&3 != 3 && block>>3 <= 128<<10
}

func lzma(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 14)
	if h == nil {
		return 0, "", false
	}
	window, size := le.Uint32(h[1:]), le.Uint64(h[5:])
	// Programs take a power of two, or one and a half of it.
	usual := window&(window-1) == 0 || window%3 == 0 && (window/3)&(window/3-1) == 0
	if !usual || window < 1<<16 || window > 1<<30 || size == 0 || size > 1<<38 && size != 1<<64-1 || h[13] != 0 {
		return 0, "", false
	}
	le.PutUint32(h[1:], 1<<16) // the reader takes that much memory, and what is unpacked here needs no more
	rest := io.NewSectionReader(a, at+13, min(a.Size-at-13, maxUnpack))
	return 0, "", unpacks(io.MultiReader(bytes.NewReader(h[:13]), rest)) == nil
}

func unpacks(r io.Reader) (err error) {
	defer tool.Caught(&err)
	z, err := lz.NewReader(r)
	if err != nil {
		return err
	}
	if _, err = io.CopyN(io.Discard, z, 1<<14); errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func elfFile(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 52)
	if h == nil || h[4] < 1 || h[4] > 2 || h[5] < 1 || h[5] > 2 || h[6] != 1 {
		return 0, "", false
	}
	var o binary.ByteOrder = le
	if h[5] == 2 {
		o = be
	}
	kind, machine := elf.Type(o.Uint16(h[16:])), elf.Machine(o.Uint16(h[18:]))
	if o.Uint32(h[20:]) != 1 || kind == 0 {
		return 0, "", false
	}
	names := map[elf.Type]string{elf.ET_REL: "object", elf.ET_EXEC: "program", elf.ET_DYN: "shared object", elf.ET_CORE: "core"}
	name := names[kind]
	if name == "" {
		name = kind.String()
	}
	about := fmt.Sprintf("%s, %d bits, %s", name, 32*int(h[4]), strings.ToLower(strings.TrimPrefix(machine.String(), "EM_")))
	size, ok := elfSize(a, at, o, h[4] == 2)
	if !ok {
		about += ", whose tables are damaged or not there"
	}
	return size, about, true
}

// elfSize returns where the last part of a file ends. Its tables may be before or behind the others.
func elfSize(a *scan.Area, at int64, o binary.ByteOrder, wide bool) (int64, bool) {
	f, err := elf.NewFile(io.NewSectionReader(a, at, a.Size-at))
	h := a.Bytes(at, 64)
	if err != nil || h == nil && wide {
		return 0, false
	}
	size, ok := uint64(0), true
	part := func(from, n uint64) {
		size = max(size, from+n)
		ok = ok && from < 1<<62 && n < 1<<62
	}
	if wide {
		part(o.Uint64(h[32:]), 56*uint64(len(f.Progs)))
		part(o.Uint64(h[40:]), 64*uint64(len(f.Sections)))
	} else {
		h = a.Bytes(at, 52)
		part(uint64(o.Uint32(h[28:])), 32*uint64(len(f.Progs)))
		part(uint64(o.Uint32(h[32:])), 40*uint64(len(f.Sections)))
	}
	for _, p := range f.Progs {
		part(p.Off, p.Filesz)
	}
	for _, s := range f.Sections {
		if s.Type != elf.SHT_NOBITS && s.Type != elf.SHT_NULL {
			part(s.Offset, s.FileSize)
		}
	}
	if !ok {
		return 0, false
	}
	return int64(size), true //nolint:gosec // looked at above
}

func peFile(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 64)
	if h == nil {
		return 0, "", false
	}
	head := int64(le.Uint32(h[60:]))
	if head < 4 || head > 1<<16 {
		return 0, "", false
	}
	h = a.Bytes(at+head, 24+88)
	if h == nil || string(h[:4]) != "PE\x00\x00" || le.Uint16(h[24:]) != 0x10b && le.Uint16(h[24:]) != 0x20b {
		return 0, "", false
	}
	return 0, coff.Subsystem(le.Uint16(h[24+68:])) + ", " + coff.Machine(le.Uint16(h[4:])), true
}

// fileSystems has what is in a volume, by its GUID as it is in the header.
var fileSystems = map[string]string{
	"\x78\xe5\x8c\x8c\x3d\x8a\x1c\x4f\x99\x35\x89\x61\x85\xc3\x2d\xd3": "files",
	"\x7a\xc0\x73\x54\xcb\x3d\xca\x4d\xbd\x6f\x1e\x96\x89\xe7\x34\x9a": "files",
	"\x8d\x2b\xf1\xff\x96\x76\x8b\x4c\xa9\x85\x27\x47\x07\x5b\x4f\x50": "variables",
}

func volume(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 56)
	if h == nil {
		return 0, "", false
	}
	size, head := le.Uint64(h[32:]), int64(le.Uint16(h[48:]))
	all := a.Bytes(at, head)
	if head < 56 || head%2 != 0 || size < uint64(head) || size > 1<<40 || all == nil {
		return 0, "", false
	}
	sum := uint16(0)
	for i := 0; i < len(all); i += 2 {
		sum += le.Uint16(all[i:])
	}
	about := fileSystems[string(h[16:32])]
	if sum == 0 {
		return int64(size), about, true
	}
	blocks := uint64(0) // the map of them has to agree with the size, or it is no volume
	for i := 56; i+8 <= len(all); i += 8 {
		blocks += uint64(le.Uint32(all[i:])) * uint64(le.Uint32(all[i+4:]))
	}
	return int64(size), with(about, "the checksum of its head is wrong"), blocks == size
}

func descriptor(a *scan.Area, at int64) (int64, string, bool) {
	h := a.Bytes(at, 4096)
	if h == nil {
		return 0, "", false
	}
	regions := int(h[0x16]) * 16
	if regions < 0x20 || regions+64 > len(h) || le.Uint32(h[regions:])&0x7fff != 0 { // the first is the descriptor itself
		return 0, "", false
	}
	n := 0
	for i := 0; i < 64; i += 4 {
		// One that is not there ends before it begins.
		if r := le.Uint32(h[regions+i:]); r != 0xffffffff && (r&0x7fff <= r>>16&0x7fff) && (i == 0 || r != 0) {
			n++
		}
	}
	return 4096, several(n, "region"), true
}

func linux(a *scan.Area, at int64) (int64, string, bool) {
	b := a.Bytes(at, min(maxVersion, a.Size-at))
	const before = len("Linux version ")
	n := bytes.IndexFunc(b, func(r rune) bool { return r < ' ' || r > '~' })
	if n < 0 {
		n = len(b)
	}
	return int64(n), string(b[min(n, before):n]), n > before && b[before] >= '0' && b[before] <= '9'
}
