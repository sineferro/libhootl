// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/ulikunitz/xz/lzma"

	"github.com/sineferro/libhootl/tools/internal/scan"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

const (
	maxVolume   = 256 << 20 // the bytes of a volume
	maxUnpacked = 512 << 20 // the bytes that come out of all that is packed in an image
	maxFiles    = 1 << 17   // files and sections
	maxDepth    = 16        // what is within one another
	maxVolumes  = 4096
)

// item is a volume, or a file in one.
type item struct {
	At      *int64   `json:"at,omitempty"` // in the image, unless it was unpacked
	Size    int64    `json:"size"`
	Kind    string   `json:"kind"` // volume, or what the file is
	GUID    *guid    `json:"guid,omitempty"`
	Name    string   `json:"name,omitempty"`
	Version string   `json:"version,omitempty"`
	Packed  string   `json:"packed,omitempty"` // how the volume was packed
	Free    int64    `json:"free,omitempty"`   // the bytes behind the last file of a volume
	Notes   []string `json:"notes,omitempty"`  // what is damaged, or was not read
	Inside  []*item  `json:"inside,omitempty"`

	sections []section
	b        []byte
}

type section struct {
	kind string
	body []byte
}

func (i *item) note(format string, args ...any) {
	i.Notes = append(i.Notes, fmt.Sprintf(format, args...))
}

var (
	files2 = mustGUID("8c8ce578-8a3d-4f1c-9935-896185c32dd3")
	files3 = mustGUID("5473c07a-3dcb-4dca-bd6f-1e9689e7349a")
	byLZMA = mustGUID("ee4e5898-3914-4259-9d6e-dc7bd79403cf")

	packers = map[guid]string{
		mustGUID("d42ae6bd-1352-4bfb-909a-ca72a6eae889"): "LZMA with a filter for x86",
		mustGUID("a31280ad-481e-41b6-95e8-127f4c984779"): "the compression of UEFI",
		mustGUID("3d532050-5cda-4fd0-879e-0f7f630d5afb"): "Brotli",
	}
	volumeKinds = map[guid]string{files2: "volume", files3: "volume",
		mustGUID("fff12b8d-7696-4c8b-a985-2747075b4f50"): "volume of variables"}
	fileKinds = map[byte]string{1: "raw", 2: "freeform", 3: "SEC core", 4: "PEI core", 5: "DXE core", 6: "PEI module",
		7: "driver", 8: "PEI module and driver", 9: "application", 10: "MM module", 11: "volume image",
		12: "MM module and driver", 13: "MM core",
		14: "standalone MM module", 15: "standalone MM core", 0xf0: "padding"}
	sectionKinds = map[byte]string{0x10: "pe32", 0x11: "pic", 0x12: "te", 0x13: "dxe-depex", 0x14: "version", 0x15: "name",
		0x16: "compatibility16", 0x17: "volume", 0x18: "freeform", 0x19: "raw", 0x1b: "pei-depex", 0x1c: "mm-depex"}
)

// reader goes through volumes, with a limit on what it takes in for all of them.
type reader struct {
	area  *scan.Area
	left  int64 // the bytes that may still be unpacked
	count int   // of files and sections
}

// volumes finds the volumes of an image and what is in them. A volume may begin anywhere.
func volumes(a *scan.Area) ([]*item, error) {
	r := &reader{area: a, left: maxUnpacked}
	var all []*item
	next, more := int64(0), false // what is in a volume is found there
	err := a.Look([]scan.Pattern{{Is: []byte("_FVH"), Hit: func(at int64) {
		if at -= 40; at < next {
			return
		}
		head := a.Bytes(at, min(volumeHead, a.Size-at))
		size, _, ok := volumeSize(head)
		if !ok {
			return
		}
		if more = len(all) == maxVolumes; more {
			return
		}
		b := a.Bytes(at, min(size, a.Size-at, maxVolume))
		if v := r.volume(b, &at, 0); v != nil {
			all = append(all, v)
			next = at + int64(len(b))
		}
	}}}, nil)
	if more {
		all[len(all)-1].note("there are more volumes behind it, which were not read")
	}
	return all, err
}

const volumeHead = 1024 // the bytes of a head that are looked at

// volumeSize returns the size that the head of a volume states, and whether its checksum is right. If it is not, the map of the
// blocks has to agree with the size, or it is no volume.
func volumeSize(b []byte) (size int64, sum, ok bool) {
	if len(b) < 72 || string(b[40:44]) != "_FVH" {
		return 0, false, false
	}
	stated, head := le.Uint64(b[32:]), int(le.Uint16(b[48:]))
	if head < 72 || head%2 != 0 || head > len(b) || stated < uint64(head) || stated > 1<<40 {
		return 0, false, false
	}
	size = int64(stated)
	all := uint16(0)
	for i := 0; i < head; i += 2 {
		all += le.Uint16(b[i:])
	}
	blocks := uint64(0)
	for i := 56; i+8 <= head; i += 8 {
		blocks += uint64(le.Uint32(b[i:])) * uint64(le.Uint32(b[i+4:]))
	}
	return size, all == 0, all == 0 || blocks == stated
}

// place adds to a place in the image, if it is one.
func place(at *int64, n int) *int64 {
	if at == nil {
		return nil
	}
	return new(*at + int64(n))
}

// volume reads the volume at the beginning of b, or returns nil if there is none.
func (r *reader) volume(b []byte, at *int64, depth int) *item {
	size, sum, ok := volumeSize(b[:min(len(b), volumeHead)])
	if !ok {
		return nil
	}
	v := &item{At: at, Size: size, GUID: new(guid(b[16:32]))}
	if v.Kind = volumeKinds[*v.GUID]; v.Kind == "" {
		v.Kind = "volume of an unknown kind"
	}
	if !sum {
		v.note("the checksum of its head is wrong")
	}
	if size > int64(len(b)) {
		v.note("only 0x%x bytes of it were read", len(b))
	} else {
		b = b[:size]
	}
	v.b = b
	begin := int(le.Uint16(b[48:]))
	// What has a name says so in a second head.
	if second := int(le.Uint16(b[52:])); second != 0 {
		if second+20 > len(b) || le.Uint32(b[second+16:]) < 20 || int64(le.Uint32(b[second+16:])) > int64(len(b)-second) {
			v.note("its second head is damaged")
		} else {
			v.GUID = new(guid(b[second:][:16]))
			begin = max(begin, second+int(le.Uint32(b[second+16:])))
		}
	}
	if kind := guid(b[16:32]); kind == files2 || kind == files3 {
		empty := byte(0)
		if le.Uint32(b[44:])&0x800 != 0 {
			empty = 0xff
		}
		r.files(v, begin, empty, depth)
	}
	return v
}

// files reads the files of a volume. Behind damage it goes on at the next head of a file that is whole.
func (r *reader) files(v *item, at int, empty byte, depth int) {
	damaged := -1
	for at = align(at, 8); at+24 <= len(v.b); at = align(at, 8) {
		head := v.b[at:min(len(v.b), at+32)]
		if damaged < 0 && filled(head[:24], empty) {
			if v.Free = int64(len(v.b) - at); !filled(v.b[at:], empty) {
				v.Free = 0
				v.note("behind the last file, at 0x%x in it, there is something else", at)
			}
			return
		}
		size, begin, ok := fileSize(head, len(v.b)-at)
		if !ok {
			if damaged < 0 {
				damaged = at
			}
			at += 8
			continue
		}
		if damaged >= 0 {
			v.note("it is damaged from 0x%x to 0x%x in it", damaged, at)
			damaged = -1
		}
		if r.count++; r.count > maxFiles {
			v.note("it has too many files, and the rest was not read")
			return
		}
		v.Inside = append(v.Inside, r.file(v.b[at:at+size], begin, empty, place(v.At, at), depth))
		at += size
	}
	if damaged >= 0 {
		v.note("it is damaged from 0x%x in it up to its end", damaged)
	}
}

// fileSize returns the size of a file by its head, and where what is in it begins. most is what the volume has left.
func fileSize(head []byte, most int) (size, begin int, ok bool) {
	stated, begin := uint64(head[20])|uint64(head[21])<<8|uint64(head[22])<<16, 24
	if head[19]&1 != 0 { // a large one has its size behind the usual head
		if begin = 32; len(head) < begin {
			return 0, 0, false
		}
		stated = le.Uint64(head[24:])
	}
	sum := byte(0)
	for i, c := range head[:begin] {
		if i != 17 && i != 23 { // the checksum of the data, and the state
			sum += c
		}
	}
	if sum != 0 || stated > 1<<40 {
		return 0, 0, false
	}
	size = int(stated)
	return size, begin, size >= begin && size <= most
}

func (r *reader) file(b []byte, begin int, empty byte, at *int64, depth int) *item {
	f := &item{At: at, Size: int64(len(b)), GUID: new(guid(b[:16])), Kind: fileKinds[b[18]], b: b}
	if f.Kind == "" {
		f.Kind = fmt.Sprintf("kind 0x%02x", b[18])
	}
	if (b[23]^empty)&0x10 != 0 {
		f.note("it is deleted")
	}
	if b[19]&0x40 != 0 {
		sum := b[17]
		for _, c := range b[begin:] {
			sum += c
		}
		if sum != 0 {
			f.note("the checksum of its data is wrong")
		}
	}
	if kind := b[18]; kind >= 2 && kind <= 15 {
		r.sections(f, b[begin:], place(at, begin), depth)
	}
	return f
}

// sections reads the sections of a file, and those within one that is packed.
func (r *reader) sections(f *item, b []byte, start *int64, depth int) {
	if depth > maxDepth {
		f.note("it has too much within one another, and the rest was not read")
		return
	}
	for at := 0; at+4 <= len(b); at = align(at, 4) {
		size, begin := int(b[at])|int(b[at+1])<<8|int(b[at+2])<<16, 4
		if size == 0xffffff && at+8 <= len(b) {
			size, begin = int(le.Uint32(b[at+4:])), 8
		}
		if size < begin || size > len(b)-at {
			f.note("its section at 0x%x is damaged", at)
			return
		}
		if r.count++; r.count > maxFiles {
			f.note("it has too many sections, and the rest was not read")
			return
		}
		r.section(f, b[at+3], b[at:at+size], begin, place(start, at), depth)
		at += size
	}
}

func (r *reader) section(f *item, kind byte, b []byte, begin int, at *int64, depth int) {
	body := b[begin:]
	switch kind {
	case 0x01:
		switch {
		case len(body) < 5:
			f.note("a packed section of it is damaged")
		case body[4] != 0:
			f.note("a section of it is packed with the compression of UEFI, which is not read")
		default:
			r.sections(f, body[5:], place(at, begin+5), depth+1)
		}
	case 0x02:
		r.defined(f, b, begin, at, depth)
	case 0x03:
		r.sections(f, body, place(at, begin), depth+1)
	case 0x14:
		if len(body) > 2 {
			f.Version, _, _ = text16(body[2:])
		}
	case 0x15:
		f.Name, _, _ = text16(body)
	case 0x17:
		if v := r.volume(body, place(at, begin), depth+1); v != nil {
			f.Inside = append(f.Inside, v)
		} else {
			f.note("a volume in it is damaged")
		}
	}
	if name := sectionKinds[kind]; name != "" {
		f.sections = append(f.sections, section{name, body})
	}
}

// defined reads a section that a GUID says the form of.
func (r *reader) defined(f *item, b []byte, begin int, at *int64, depth int) {
	if len(b) < begin+20 || int(le.Uint16(b[begin+16:])) < begin+20 || int(le.Uint16(b[begin+16:])) > len(b) {
		f.note("a packed section of it is damaged")
		return
	}
	by, data := guid(b[begin:][:16]), int(le.Uint16(b[begin+16:]))
	switch packed := le.Uint16(b[begin+18:])&1 != 0; {
	case by == byLZMA:
		plain, err := r.unpack(b[data:])
		if err != nil {
			f.note("a section of it cannot be unpacked: %v", err)
			return
		}
		n := len(f.Inside)
		r.sections(f, plain, nil, depth+1)
		for _, one := range f.Inside[n:] {
			one.Packed = "LZMA"
		}
	case packed && packers[by] != "":
		f.note("a section of it is packed with %s, which is not read", packers[by])
	case packed:
		f.note("a section of it is of the kind %s, which is not read", by)
	default: // it has only a checksum or a signature before it
		r.sections(f, b[data:], place(at, data), depth+1)
	}
}

func (r *reader) unpack(b []byte) (plain []byte, err error) {
	defer tool.Caught(&err)
	if len(b) < 13 {
		return nil, errors.New("it is too short")
	}
	head := bytes.Clone(b[:13])
	size := le.Uint64(head[5:])
	if size != 1<<64-1 {
		if size > maxUnpacked || int64(size) > r.left {
			return nil, errors.New("too much would come out of it")
		}
		// The reader takes memory for what the head says, and no more than all of the data is of use.
		le.PutUint32(head[1:], min(le.Uint32(head[1:]), max(uint32(size), lzma.MinDictCap)))
	} else if le.Uint32(head[1:]) > maxVolume {
		return nil, errors.New("it needs too much memory")
	}
	z, err := lzma.NewReader(io.MultiReader(bytes.NewReader(head), bytes.NewReader(b[13:])))
	if err != nil {
		return nil, err
	}
	plain, err = io.ReadAll(io.LimitReader(ending{z, r.area}, r.left+1))
	if int64(len(plain)) > r.left {
		return nil, errors.New("too much comes out of it")
	}
	r.left -= int64(len(plain))
	return plain, err
}

// ending ends what is unpacked when a signal comes.
type ending struct {
	io.Reader
	area *scan.Area
}

func (e ending) Read(b []byte) (int, error) {
	if err := e.area.Err(); err != nil {
		return 0, err
	}
	return e.Reader.Read(b[:min(len(b), scan.Chunk)])
}

func align(n, to int) int { return (n + to - 1) &^ (to - 1) }

// filled tells whether all of b is that byte.
func filled(b []byte, c byte) bool {
	return len(b) == 0 || b[0] == c && bytes.Equal(b[1:], b[:len(b)-1])
}
