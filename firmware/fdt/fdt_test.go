// SPDX-License-Identifier: BSD-3-Clause

package fdt

import (
	"bytes"
	"encoding/binary"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
)

// builder writes a tree by hand, independent of Set and Add.
type builder struct {
	structure, names []byte
}

func (b *builder) words(v ...uint32) *builder {
	for _, w := range v {
		b.structure = binary.BigEndian.AppendUint32(b.structure, w)
	}
	return b
}

func (b *builder) text(s string) *builder {
	b.structure = append(b.structure, s...)
	b.structure = append(b.structure, make([]byte, -len(b.structure)&3)...)
	return b
}

func (b *builder) node(name string, in ...func()) *builder {
	b.words(1).text(name + "\x00")
	for _, one := range in {
		one()
	}
	return b.words(2)
}

func (b *builder) property(name, value string) func() {
	return func() {
		at := bytes.Index(b.names, []byte(name+"\x00"))
		if at < 0 {
			at = len(b.names)
			b.names = append(b.names, name+"\x00"...)
		}
		b.words(3, uint32(len(value)), uint32(at)).text(value)
	}
}

// layout is the order of the blocks, the version, and the bytes that are free between and behind them.
type layout struct {
	namesFirst bool
	version    uint32
	gap, room  int
}

var layouts = map[string]layout{
	"names last":            {false, 17, 0, 0},
	"names first":           {true, 17, 0, 0},
	"names last, gaps":      {false, 17, 8, 0},
	"names first, gaps":     {true, 17, 8, 0},
	"version 16":            {false, 16, 0, 0},
	"version 16, all apart": {true, 16, 4, 0},
}

const memory = "\x00\x00\x00\x00\x80\x00\x00\x00\x00\x00\x00\x00\x00\x10\x00\x00" // one entry of reserved memory

func (b *builder) tree(l layout) []byte {
	head := 40
	if l.version < 17 {
		head = 36
	}
	out := make([]byte, head)
	place := func(word int, part []byte, align int) {
		out = append(out, make([]byte, l.gap+(-(len(out)+l.gap)&(align-1)))...)
		binary.BigEndian.PutUint32(out[4*word:], uint32(len(out)))
		out = append(out, part...)
	}
	place(4, []byte(memory+strings.Repeat("\x00", 16)), 8)
	if l.namesFirst {
		place(3, b.names, 1)
	}
	place(2, b.structure, 4)
	if !l.namesFirst {
		place(3, b.names, 1)
	}
	out = append(out, make([]byte, l.room)...)
	for i, v := range []uint32{magic, uint32(len(out))} {
		binary.BigEndian.PutUint32(out[4*i:], v)
	}
	for i, v := range []uint32{l.version, 16, 7, uint32(len(b.names))} {
		binary.BigEndian.PutUint32(out[20+4*i:], v)
	}
	if l.version >= 17 {
		binary.BigEndian.PutUint32(out[36:], uint32(len(b.structure)))
	}
	return out
}

// board is the tree of most tests.
func board() *builder {
	b := &builder{}
	b.node("", b.property("model", "a board\x00"), b.property("#address-cells", "\x00\x00\x00\x01"), func() {
		b.words(4)
		b.node("chosen", b.property("bootargs", "quiet\x00"))
		b.node("bus@0", b.property("status", "okay\x00"), func() {
			b.node("uart@10", b.property("status", "disabled\x00"), b.property("wide", ""))
		})
	})
	return b.words(9)
}

// all returns what a tree says, as text.
func all(t testing.TB, b []byte) map[string]string {
	t.Helper()
	tree, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	says := map[string]string{}
	for path, n := range tree.Nodes() {
		says[path] = ""
		for name, v := range n.Properties() {
			says[path+":"+name] = string(v)
		}
	}
	return says
}

var boardSays = map[string]string{
	"/": "", "/:model": "a board\x00", "/:#address-cells": "\x00\x00\x00\x01",
	"/chosen": "", "/chosen:bootargs": "quiet\x00",
	"/bus@0": "", "/bus@0:status": "okay\x00",
	"/bus@0/uart@10": "", "/bus@0/uart@10:status": "disabled\x00", "/bus@0/uart@10:wide": "",
}

func TestReads(t *testing.T) {
	for name, l := range layouts {
		t.Run(name, func(t *testing.T) {
			b := board().tree(l)
			if got := all(t, append(b, "what is behind it"...)); !maps.Equal(got, boardSays) {
				t.Errorf("it says %q", got)
			}
			tree, err := Parse(append(b, "what is behind it"...))
			if err != nil || tree.Size() != len(b) {
				t.Fatalf("the size is not %d: %v", len(b), err)
			}
			if n, ok := tree.Node("/bus@0"); !ok {
				t.Error("there is no /bus@0")
			} else if v, ok := n.Property("status"); !ok || string(v) != "okay\x00" {
				t.Errorf("its status is %q, %v", v, ok)
			} else if _, ok := n.Property("wide"); ok {
				t.Error("it has a property of the node within it")
			}
			if _, ok := tree.Node("/bus"); ok {
				t.Error("there is a /bus")
			}
		})
	}
}

// Whatever the layout, a change is there afterwards, and nothing else is another.
func TestSet(t *testing.T) {
	for name, l := range layouts {
		for _, c := range []struct{ what, path, name, value string }{
			{"as long", "/chosen", "bootargs", "debug\x00"},
			{"longer", "/chosen", "bootargs", "console=ttyS0,115200\x00"},
			{"shorter", "/", "model", "x\x00"},
			{"empty", "/", "model", ""},
			{"of no length before", "/bus@0/uart@10", "wide", "yes\x00"},
			{"new, with a name that is there", "/chosen", "status", "okay\x00"},
			{"new, with a name that ends another", "/chosen", "cells", "\x01"},
			{"new, with a new name", "/bus@0", "speed", "\x00\x01\xc2\x00"},
			{"new in the root", "/", "serial", "1\x00"},
		} {
			t.Run(name+"/"+c.what, func(t *testing.T) {
				l.room = 64
				b := board().tree(l)
				size := len(b)
				b = append(b, "behind"...)
				tree, err := Parse(b)
				if err != nil {
					t.Fatal(err)
				}
				if err := tree.Set(c.path, c.name, []byte(c.value)); err != nil {
					t.Fatal(err)
				}
				want := maps.Clone(boardSays)
				want[c.path+":"+c.name] = c.value
				if got := all(t, b); !maps.Equal(got, want) {
					t.Errorf("it says %q", got)
				}
				if again, err := Parse(b); err != nil || again.Size() != size {
					t.Errorf("the size is another: %v", err)
				}
				at := binary.BigEndian.Uint32(b[16:])
				if string(b[at:][:32]) != memory+strings.Repeat("\x00", 16) || binary.BigEndian.Uint32(b[28:]) != 7 {
					t.Error("the reserved memory or the processor of the boot changed")
				}
				if string(b[size:]) != "behind" {
					t.Error("it wrote behind the tree")
				}
				if first := binary.BigEndian.Uint32(b[12:]) < binary.BigEndian.Uint32(b[8:]); first != l.namesFirst {
					t.Error("the order of the blocks changed")
				}
			})
		}
	}
}

// A value of the same length changes its own bytes, and no others.
func TestSetInPlace(t *testing.T) {
	for name, l := range layouts {
		b := board().tree(l)
		want := bytes.Replace(bytes.Clone(b), []byte("quiet"), []byte("debug"), 1)
		tree, err := Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		if err := tree.Set("/chosen", "bootargs", []byte("debug\x00")); err != nil || !bytes.Equal(b, want) {
			t.Errorf("%s: other bytes changed: %v", name, err)
		}
	}
}

func TestRoom(t *testing.T) {
	for name, l := range layouts {
		t.Run(name, func(t *testing.T) {
			// Free bytes between the blocks count too.
			full := board()
			least := 40 + 32 + len(full.structure) - 4 + len(full.names) // an entry that says nothing has 4
			l.room = 24
			b := full.tree(l)
			before := bytes.Clone(b)
			free := 0
			for ; ; free += 4 {
				tree, err := Parse(b)
				if err != nil {
					t.Fatal(err)
				}
				err = tree.Set("/chosen", "bootargs", bytes.Repeat([]byte{'x'}, 8+free)) // "quiet" takes 8
				if errors.Is(err, ErrRoom) {
					if free == 0 || !maps.Equal(all(t, b), all(t, before)) {
						t.Errorf("a refusal after %d bytes changed something", free)
					}
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				before = bytes.Clone(b)
			}
			if !bytes.Equal(b, before) {
				t.Error("the refusal changed bytes")
			}
			if most := len(b) - least; free < 24+4 || free-4 > most || free-4 < most-8 {
				t.Errorf("it took %d bytes more, and %d are free", free-4, most)
			}
			tree, err := Parse(b)
			if err != nil {
				t.Fatal(err)
			}
			if err := tree.Set("/", "a-new-name", nil); !errors.Is(err, ErrRoom) || !bytes.Equal(b, before) {
				t.Errorf("a new name: %v", err)
			}
			if err := tree.Set("/", "model", make([]byte, 1<<20)); !errors.Is(err, ErrRoom) || !bytes.Equal(b, before) {
				t.Errorf("a value larger than the tree: %v", err)
			}
		})
	}
}

func TestAdd(t *testing.T) {
	for name, l := range layouts {
		t.Run(name, func(t *testing.T) {
			l.room = 128
			b := board().tree(l)
			tree, err := Parse(b)
			if err != nil {
				t.Fatal(err)
			}
			want := maps.Clone(boardSays)
			for _, path := range []string{"/memory@0", "/bus@0/spi", "/bus@0/spi/flash@0"} {
				if err := tree.Add(path); err != nil {
					t.Fatal(path, err)
				}
				want[path] = ""
			}
			if err := tree.Set("/bus@0/spi/flash@0", "status", []byte("okay\x00")); err != nil {
				t.Fatal(err)
			}
			want["/bus@0/spi/flash@0:status"] = "okay\x00"
			if got := all(t, b); !maps.Equal(got, want) {
				t.Errorf("it says %q", got)
			}
			var order []string
			for path := range tree.Nodes() {
				order = append(order, path)
			}
			if !slices.Equal(order, []string{"/", "/chosen", "/bus@0", "/bus@0/uart@10", "/bus@0/spi", "/bus@0/spi/flash@0",
				"/memory@0"}) {
				t.Errorf("the nodes are %q", order)
			}
			before := bytes.Clone(b)
			if err := tree.Add("/" + strings.Repeat("x", 200)); !errors.Is(err, ErrRoom) || !bytes.Equal(b, before) {
				t.Errorf("one without room: %v", err)
			}
		})
	}
}

func TestRefusals(t *testing.T) {
	b := board().tree(layout{version: 17, room: 1 << 10})
	before := bytes.Clone(b)
	tree, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", 256)
	for _, c := range []struct {
		what string
		err  error
		want error
	}{
		{"a property of no node", tree.Set("/none", "a", nil), ErrNode},
		{"a property without a name", tree.Set("/", "", nil), ErrName},
		{"a zero byte in a property's name", tree.Set("/", "a\x00b", nil), ErrName},
		{"a long name of a property", tree.Set("/", long, nil), ErrName},
		{"a node in no node", tree.Add("/none/a"), ErrNode},
		{"a path without a slash", tree.Add("a"), ErrNode},
		{"a node that is there", tree.Add("/chosen"), ErrName},
		{"the root", tree.Add("/"), ErrName},
		{"a long name of a node", tree.Add("/" + long), ErrName},
	} {
		if !errors.Is(c.err, c.want) {
			t.Errorf("%s: %v, want %v", c.what, c.err, c.want)
		}
	}
	if !bytes.Equal(b, before) {
		t.Error("a refusal changed bytes")
	}
}

func TestDepth(t *testing.T) {
	b, err := New(1 << 12)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	path := ""
	for range maxDepth - 1 {
		path += "/a"
		if err := tree.Add(path); err != nil {
			t.Fatal(path, err)
		}
	}
	if err := tree.Add(path + "/a"); !errors.Is(err, ErrName) {
		t.Errorf("one more: %v", err)
	}
	if _, err := Parse(b); err != nil {
		t.Error("what was added cannot be read:", err)
	}
	deep := &builder{}
	for range maxDepth + 1 {
		deep.words(1)
		if len(deep.structure) == 4 {
			deep.words(0)
		} else {
			deep.text("a\x00")
		}
	}
	for range maxDepth + 1 {
		deep.words(2)
	}
	if _, err := Parse(deep.words(9).tree(layout{version: 17})); !errors.Is(err, ErrTree) {
		t.Errorf("a tree that is deeper: %v", err)
	}
}

func TestNew(t *testing.T) {
	const least = 72
	if _, err := New(least - 1); !errors.Is(err, ErrRoom) {
		t.Error(err)
	}
	b, err := New(least)
	if err != nil || len(b) != least {
		t.Fatal(len(b), err)
	}
	if got := all(t, b); !maps.Equal(got, map[string]string{"/": ""}) {
		t.Errorf("it says %q", got)
	}
}

// damaged are trees that Parse has to refuse.
func damaged() map[string][]byte {
	at := func(word int, v uint32) []byte {
		b := board().tree(layout{version: 17})
		binary.BigEndian.PutUint32(b[4*word:], v)
		return b
	}
	of := func(b *builder) []byte { return b.tree(layout{version: 17}) }
	whole := board().tree(layout{version: 17})
	after := &builder{}
	after.node("", func() { after.node("a") }, after.property("late", ""))
	return map[string][]byte{
		"nothing":                       nil,
		"another magic":                 at(0, 1),
		"cut":                           whole[:len(whole)-1],
		"a header alone":                whole[:40],
		"a total larger than the bytes": at(wTotal, uint32(len(whole)+1)),
		"a total of 0":                  at(wTotal, 0),
		"a structure outside":           at(wStructure, uint32(len(whole))),
		"a structure at an odd place":   at(wStructure, 41),
		"a structure in the header":     at(wStructure, 0),
		"a structure cut":               at(wLenStruct, 40),
		"a structure of 4 GiB":          at(wLenStruct, 1<<32-4),
		"names outside":                 at(wStrings, 1<<31),
		"names of 1 GiB":                at(wLenNames, 1<<30),
		"no names":                      at(wLenNames, 0),
		"names over the structure":      at(wStrings, binary.BigEndian.Uint32(whole[8:])),
		"a map without an end":          at(wReserved, uint32(len(whole)-8)),
		"an older version":              at(wVersion, 3),
		"a version of the future":       at(wOldest, 18),
		"an entry that is none":         of((&builder{}).words(1, 0, 5, 2, 9)),
		"no end":                        of((&builder{}).words(1, 0, 2)),
		"a node that is open":           of((&builder{}).words(1, 0, 9)),
		"two ends":                      of((&builder{}).words(1, 0, 2, 2, 9)),
		"no root":                       of((&builder{}).words(9)),
		"two roots":                     of((&builder{}).node("").node("").words(9)),
		"a root with a name":            of((&builder{}).node("a").words(9)),
		"a node without one":            of((&builder{}).words(1, 0, 1, 0, 2, 2, 9)),
		"a name with a slash":           of((&builder{}).words(1, 0).node("a/b").words(2, 9)),
		"a long name":                   of((&builder{}).words(1, 0).node(strings.Repeat("x", 256)).words(2, 9)),
		"a property of no node":         of((&builder{}).words(3, 0, 0, 1, 0, 2, 9)),
		"a property behind a node":      of(after.words(9)),
		"a value of 4 GiB":              of((&builder{names: []byte("a\x00")}).words(1, 0, 3, 1<<32-1, 0, 2, 9)),
		"a name of no property":         of((&builder{names: []byte("a\x00")}).words(1, 0, 3, 0, 1<<31, 2, 9)),
		"a name without an end":         of((&builder{names: []byte("a")}).words(1, 0, 3, 0, 0, 2, 9)),
	}
}

func TestDamaged(t *testing.T) {
	for name, b := range damaged() {
		if _, err := Parse(b); !errors.Is(err, ErrTree) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFind(t *testing.T) {
	inner := board().tree(layout{version: 17})
	b := &builder{}
	b.node("", b.property("data", string(inner)))
	outer := b.words(9).tree(layout{version: 17})
	const at = 1<<20 - 2 // the header is in two pieces of what is read at once
	image := make([]byte, at)
	copy(image[100:], []byte{0xd0, 0x0d, 0xfe, 0xed}) // a magic alone
	image = append(image, outer...)
	image = append(image, inner[:len(inner)-1]...) // one that is cut
	want := []Place{{at, int64(len(outer))}, {at + int64(bytes.Index(outer, inner)), int64(len(inner))}}
	var got []Place
	for p, err := range Find(bytes.NewReader(image), int64(len(image))) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, p)
	}
	if !slices.Equal(got, want) {
		t.Errorf("Find = %v, want %v", got, want)
	}
	t.Run("an image shorter than it was said to be", func(t *testing.T) {
		var last error
		for _, err := range Find(bytes.NewReader(image), int64(len(image))+1) {
			last = err
		}
		if last == nil {
			t.Error("it is no error")
		}
	})
}

// Whatever Parse accepts can be read, and changed so that all else stays.
func FuzzTree(f *testing.F) {
	for _, l := range layouts {
		l.room = 40
		f.Add(board().tree(l), "bootargs", []byte("x"))
	}
	for _, b := range damaged() {
		f.Add(b, "a", []byte(nil))
	}
	f.Fuzz(func(t *testing.T, b []byte, name string, value []byte) {
		size := sizeOf(b)
		b = bytes.Clone(b) // which belongs to the fuzzer, and Set writes to it
		tree, err := Parse(b)
		if err != nil {
			return
		}
		for range tree.At(0) {
			break
		}
		const node = "\x00"                         // which no name has
		type one struct{ path, name, value string } // a node has the name node
		read := func(tree *Tree) (says []one) {
			for path, n := range tree.Nodes() {
				says = append(says, one{path, node, ""})
				for name, v := range n.Properties() {
					says = append(says, one{path, name, string(v)})
				}
			}
			return says
		}
		before, was := read(tree), bytes.Clone(b)
		last := before[len(before)-1].path
		// The first of several nodes of one path is meant.
		first := slices.IndexFunc(before, func(o one) bool { return o.path == last })
		if err := tree.Set(last, name, value); err != nil {
			if !bytes.Equal(b, was) {
				t.Fatalf("%v, and bytes changed", err)
			}
			return
		}
		again, err := Parse(b)
		if err != nil || int64(again.Size()) != size {
			t.Fatalf("what Set wrote is no tree of that size: %v", err)
		}
		want := slices.Clone(before)
		at := first + 1
		for at < len(want) && want[at].path == last && want[at].name != node && want[at].name != name {
			at++
		}
		if at < len(want) && want[at].path == last && want[at].name == name {
			want[at].value = string(value)
		} else {
			want = slices.Insert(want, at, one{last, name, string(value)})
		}
		if got := read(again); !slices.Equal(got, want) {
			t.Fatalf("it says %q, want %q", got, want)
		}
		if err := again.Delete(last, name); err != nil {
			t.Fatal(err)
		}
		want = slices.Delete(want, at, at+1)
		if again, err = Parse(b); err != nil || !slices.Equal(read(again), want) {
			t.Fatalf("after the deletion it says %q, %v, want %q", read(again), err, want)
		}
	})
}

func TestDelete(t *testing.T) {
	for name, l := range layouts {
		t.Run(name, func(t *testing.T) {
			b := board().tree(l)
			tree, err := Parse(b)
			if err != nil {
				t.Fatal(err)
			}
			if err := tree.Delete("/bus@0", "status"); err != nil {
				t.Fatal(err)
			}
			want := maps.Clone(boardSays)
			delete(want, "/bus@0:status")
			if got := all(t, b); !maps.Equal(got, want) || tree.Size() != len(b) {
				t.Errorf("it says %q", got)
			}
			before := bytes.Clone(b)
			if err := tree.Delete("/bus@0", "status"); !errors.Is(err, ErrProperty) {
				t.Errorf("a property that is not there: %v", err)
			}
			if err := tree.Delete("/none", "status"); !errors.Is(err, ErrNode) {
				t.Errorf("a node that is not there: %v", err)
			}
			if !bytes.Equal(b, before) {
				t.Error("a refusal changed bytes")
			}
		})
	}
}

// Only if there is no other room, what says nothing goes: names that nothing has, and entries that are none.
func TestRoomIsReclaimed(t *testing.T) {
	const long = "a-name-that-is-not-needed"
	b := &builder{}
	b.node("", b.property(long, "\x00\x00\x00\x01"), b.property("x-status", ""), b.property("status", "okay"), func() {
		b.words(4, 4, 4, 4)
	})
	for name, l := range layouts {
		one := builder{bytes.Clone(b.structure), bytes.Clone(b.names)}
		out := one.words(9).tree(l)
		size := len(out)
		tree, err := Parse(out)
		if err != nil {
			t.Fatal(name, err)
		}
		if err := tree.Delete("/", long); err != nil {
			t.Fatal(name, err)
		}
		// 16 bytes of the property, 16 of the empty entries and the 26 of the name, of which 12 are for the new property and
		// 2 for its name.
		const free = 16 + 16 + 26 - 12 - 2 - 2 // the last to a multiple of 4
		value := strings.Repeat("v", free)
		if err := tree.Set("/", "n", []byte(value)); err != nil {
			t.Fatal(name, err)
		}
		want := map[string]string{"/": "", "/:x-status": "", "/:status": "okay", "/:n": value}
		if got := all(t, out); !maps.Equal(got, want) || tree.Size() != size {
			t.Errorf("%s: it says %q", name, got)
		}
		if n := len(tree.block(names)); n != len("x-status\x00n\x00") {
			t.Errorf("%s: the names take %d bytes", name, n)
		}
	}
}

func TestLookUp(t *testing.T) {
	const one, two = "\x00\x00\x00\x01", "\x00\x00\x00\x02"
	at := func(cells ...uint32) string {
		var b []byte
		for _, c := range cells {
			b = binary.BigEndian.AppendUint32(b, c)
		}
		return string(b)
	}
	b := &builder{}
	b.node("", b.property("compatible", "board\x00"), func() {
		b.node("usual@1", b.property("reg", at(1, 0x10, 5)), b.property("compatible", "a,uart\x00uart\x00"))
		b.node("bus", b.property("#address-cells", one), b.property("#size-cells", one), func() {
			b.node("two@10", b.property("reg", at(0x10, 4, 0x20, 4)), b.property("compatible", "uart\x00"))
			b.node("deeper", b.property("#address-cells", one), b.property("#size-cells", "\x00\x00\x00\x00"), func() {
				b.node("three@20", b.property("reg", at(0x20)))
			})
			b.node("cut", b.property("reg", at(0x30)))
			b.node("after@4", b.property("reg", at(4, 0x20)))
		})
		b.node("wide", b.property("#address-cells", "\x00\x00\x00\x03"), b.property("#size-cells", two), func() {
			b.node("high", b.property("reg", at(1, 0, 0x20, 0, 0)))
			b.node("low", b.property("reg", at(0, 0, 0x20, 0, 0)))
		})
	})
	tree, err := Parse(b.words(9).tree(layout{version: 17}))
	if err != nil {
		t.Fatal(err)
	}
	for address, want := range map[uint64][]string{
		1<<32 | 0x10: {"/usual@1"},
		0x10:         {"/bus/two@10"},
		0x20:         {"/bus/two@10", "/bus/deeper/three@20", "/wide/low"},
		0x30:         nil,
		4:            {"/bus/after@4"},
	} {
		var got []string
		for path := range tree.At(address) {
			got = append(got, path)
		}
		if !slices.Equal(got, want) {
			t.Errorf("at 0x%x are %q, want %q", address, got, want)
		}
	}
	for with, want := range map[string][]string{"uart": {"/usual@1", "/bus/two@10"}, "a,uart": {"/usual@1"}, "art": nil, "": nil,
		"board": {"/"}} {
		var got []string
		for path := range tree.Compatible(with) {
			got = append(got, path)
		}
		if !slices.Equal(got, want) {
			t.Errorf("compatible with %q are %q, want %q", with, got, want)
		}
	}
}

// Such a name would be a path of more nodes than can be within each other.
func TestSlashInANameIsRefused(t *testing.T) {
	b := &builder{}
	b.node("", func() { b.node(strings.Repeat("/", 200)) })
	if _, err := Parse(b.words(9).tree(layout{version: 17})); !errors.Is(err, ErrTree) {
		t.Errorf("a name with a / in it: %v", err)
	}
}
