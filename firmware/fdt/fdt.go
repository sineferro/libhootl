// SPDX-License-Identifier: BSD-3-Clause

// Package fdt reads a flattened device tree, and changes it within its bytes. A device tree describes hardware to a kernel, and
// is also the form in which boot loaders keep an image of several parts. The format is that of the Devicetree Specification,
// versions 16 and 17.
//
// A change keeps the size of the tree, the order of its blocks and all that it is not about. So a tree can be changed where it
// is in a larger image. What is deleted is room for more. What does not fit is refused, and then nothing has changed.
//
// Input may be broken: Parse goes through the whole tree once, and what it accepts cannot make another function fail.
package fdt

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"io"
	"iter"
	"maps"
	"slices"
	"strings"
)

var (
	// ErrTree says that the bytes are no device tree, or a damaged one.
	ErrTree = errors.New("fdt: not a whole device tree")
	// ErrRoom says that a change does not fit in the size of the tree.
	ErrRoom = errors.New("fdt: the tree has no room for it")
	// ErrNode says that there is no node of that path.
	ErrNode = errors.New("fdt: there is no such node")
	// ErrProperty says that the node has no property of that name.
	ErrProperty = errors.New("fdt: the node has no such property")
	// ErrName says that a node or a property cannot have that name, that the parent has a node of that name, or that the node
	// would be too deep.
	ErrName = errors.New("fdt: the name is not allowed, or taken")
)

const (
	magic     = 0xd00dfeed
	header16  = 36 // the bytes of a header of version 16, which does not have the size of the structure
	header17  = 40
	reserved  = 16 // the bytes of an entry of the map of reserved memory
	beginNode = 1
	endNode   = 2
	property  = 3
	nop       = 4
	end       = 9

	maxDepth = 64  // nodes within one another
	maxName  = 255 // the bytes of a name
	maxCells = 4   // the numbers of 32 bits in an address, or in a size
)

// The words of a header.
const (
	wTotal     = 1
	wStructure = 2
	wStrings   = 3
	wReserved  = 4
	wVersion   = 5
	wOldest    = 6
	wLenNames  = 8
	wLenStruct = 9
)

// Tree is a device tree within the bytes that Parse was given.
type Tree struct {
	b      []byte // from the header to the total size
	blocks [3]block
}

// block is one of the parts of a tree, whose offset the header has.
type block struct {
	word, at, size, align int
}

// The places in Tree.blocks.
const (
	reservedMap = iota
	structure
	names
)

func (t *Tree) word(i int) int { return int(binary.BigEndian.Uint32(t.b[4*i:])) }

func (t *Tree) block(i int) []byte { return t.b[t.blocks[i].at:][:t.blocks[i].size] }

// Size returns the bytes that the tree takes, which are its room too.
func (t *Tree) Size() int { return len(t.b) }

// sizeOf returns the total size that a header states, or 0 if it is no header of a tree.
func sizeOf(head []byte) int64 {
	if len(head) < header17 || binary.BigEndian.Uint32(head) != magic {
		return 0
	}
	word := func(i int) uint32 { return binary.BigEndian.Uint32(head[4*i:]) }
	total := word(wTotal)
	if total < header17 || word(wVersion) < 16 || word(wOldest) > 17 || word(wStructure)%4 != 0 ||
		max(word(wStructure), word(wReserved)) >= total || word(wStrings) > total { // a tree may have no names
		return 0
	}
	return int64(total)
}

// Parse reads the tree at the beginning of b, which may go on behind it. It does not copy b, and Set and Add change it.
func Parse(b []byte) (*Tree, error) {
	total := sizeOf(b[:min(len(b), header17)])
	if total == 0 || total > int64(len(b)) {
		return nil, ErrTree
	}
	t := &Tree{b: b[:total:total]}
	t.blocks = [3]block{{wReserved, t.word(wReserved), 0, 8}, {wStructure, t.word(wStructure), 0, 4},
		{wStrings, t.word(wStrings), t.word(wLenNames), 1}}
	for r := t.b[t.blocks[reservedMap].at:]; ; r = r[reserved:] {
		if len(r) < reserved {
			return nil, ErrTree
		}
		t.blocks[reservedMap].size += reserved
		if binary.BigEndian.Uint64(r) == 0 && binary.BigEndian.Uint64(r[8:]) == 0 {
			break
		}
	}
	s := &t.blocks[structure]
	s.size = len(t.b) - s.at
	if t.word(wVersion) >= 17 {
		s.size = t.word(wLenStruct)
	}
	header := header16
	if t.word(wVersion) >= 17 {
		header = header17
	}
	for _, one := range t.blocks {
		if one.at < header || one.size > len(t.b)-one.at {
			return nil, ErrTree
		}
	}
	if s.size = t.check(); s.size == 0 {
		return nil, ErrTree
	}
	// Blocks that overlap would change one another.
	order := t.order()
	for i := range order[1:] {
		if before := t.blocks[order[i]]; before.at+before.size > t.blocks[order[i+1]].at {
			return nil, ErrTree
		}
	}
	return t, nil
}

// order returns the places of the blocks as they follow one another.
func (t *Tree) order() []int {
	order := []int{reservedMap, structure, names}
	slices.SortFunc(order, func(a, b int) int { return t.blocks[a].at - t.blocks[b].at })
	return order
}

// token is one entry of the structure.
type token struct {
	kind  uint32
	at    int // where it begins in the structure
	next  int // where the one behind it begins
	name  string
	value []byte
}

// token reads the entry at that place in the structure. It is not ok if the entry is damaged.
func (t *Tree) token(at int) (k token, ok bool) {
	s := t.block(structure)
	if len(s)-at < 4 {
		return k, false
	}
	k = token{kind: binary.BigEndian.Uint32(s[at:]), at: at, next: at + 4}
	switch k.kind {
	case beginNode:
		n := bytes.IndexByte(s[k.next:min(len(s), k.next+maxName+1)], 0)
		if n < 0 {
			return k, false
		}
		k.name = string(s[k.next:][:n])
		k.next = aligned(k.next+n+1, 4)
	case property:
		if len(s)-k.next < 8 {
			return k, false
		}
		size, name := int64(binary.BigEndian.Uint32(s[k.next:])), int64(binary.BigEndian.Uint32(s[k.next+4:]))
		k.next += 8
		all := t.block(names)
		if size > int64(len(s)-k.next) || name >= int64(len(all)) {
			return k, false
		}
		n := bytes.IndexByte(all[name:min(int64(len(all)), name+maxName+1)], 0)
		if n < 0 {
			return k, false
		}
		k.name = string(all[name:][:n])
		k.value = s[k.next:][:size:size]
		k.next = aligned(k.next+int(size), 4)
	case endNode, nop, end:
	default:
		return k, false
	}
	return k, k.next <= len(s)
}

func aligned(n, to int) int { return (n + to - 1) &^ (to - 1) }

// check goes through the structure, and returns its size up to its end, or 0 if it is damaged.
func (t *Tree) check() int {
	depth, roots, own := 0, 0, false // whether a property may follow, as those of a node are before the nodes in it
	for at := 0; ; {
		k, ok := t.token(at)
		if !ok {
			return 0
		}
		switch k.kind {
		case beginNode:
			if own = true; depth == 0 {
				roots++
			}
			// The names of nodes make up the paths.
			if depth++; depth > maxDepth || roots > 1 || (depth == 1) != (k.name == "") || strings.Contains(k.name, "/") {
				return 0
			}
		case endNode:
			own = false
			if depth--; depth < 0 {
				return 0
			}
		case property:
			if !own {
				return 0
			}
		case end:
			if depth != 0 || roots == 0 {
				return 0
			}
			return k.next
		}
		at = k.next
	}
}

// Node is a node of a tree. It is good until the tree is changed.
type Node struct {
	t  *Tree
	at int // where what is in the node begins in the structure
}

// Nodes returns all nodes with their paths, each before those within it. The path of the root is "/".
func (t *Tree) Nodes() iter.Seq2[string, Node] {
	return func(yield func(string, Node) bool) {
		var path []byte
		var parents []int // the length of path for each open node
		for at := 0; ; {
			k, _ := t.token(at)
			switch k.kind {
			case beginNode:
				parents = append(parents, len(path))
				if len(parents) > 1 {
					path = append(append(path, '/'), k.name...)
				}
				if !yield("/"+strings.TrimPrefix(string(path), "/"), Node{t, k.next}) {
					return
				}
			case endNode:
				path = path[:parents[len(parents)-1]]
				parents = parents[:len(parents)-1]
			case end:
				return
			}
			at = k.next
		}
	}
}

// Compatible returns the nodes that say that they are compatible with something, as "ns16550a".
func (t *Tree) Compatible(with string) iter.Seq2[string, Node] {
	return t.where(func(n Node, _, _ int) bool {
		v, _ := n.Property("compatible")
		return with != "" && slices.Contains(strings.Split(string(v), "\x00"), with)
	})
}

// At returns the nodes that have registers beginning at an address, as their property reg says. The address is that of the bus
// that the node is on, which can be another than a processor's.
func (t *Tree) At(address uint64) iter.Seq2[string, Node] {
	return t.where(func(n Node, addresses, sizes int) bool {
		v, _ := n.Property("reg")
		for one := 4 * (addresses + sizes); one > 0 && len(v) >= one; v = v[one:] {
			is, high := uint64(0), false
			for i := range addresses {
				high = high || is>>32 != 0
				is = is<<32 | uint64(binary.BigEndian.Uint32(v[4*i:]))
			}
			if is == address && !high && addresses > 0 {
				return true
			}
		}
		return false
	})
}

// where returns the nodes that is is true of. It is given how many numbers an address and a size have, which the parent says.
func (t *Tree) where(is func(n Node, addresses, sizes int) bool) iter.Seq2[string, Node] {
	return func(yield func(string, Node) bool) {
		type cells struct{ addresses, sizes int }
		usual := cells{2, 1}
		within := [maxDepth + 2]cells{usual} // by the depth of a node, what its parent says
		for path, n := range t.Nodes() {
			depth := strings.Count(path, "/")
			if path == "/" {
				depth = 0
			}
			says := usual
			for name, to := range map[string]*int{"#address-cells": &says.addresses, "#size-cells": &says.sizes} {
				if v, _ := n.Property(name); len(v) == 4 && binary.BigEndian.Uint32(v) <= maxCells {
					*to = int(binary.BigEndian.Uint32(v))
				}
			}
			within[depth+1] = says
			if is(n, within[depth].addresses, within[depth].sizes) && !yield(path, n) {
				return
			}
		}
	}
}

// Node returns the node of a path, such as "/" or "/cpus/cpu@0".
func (t *Tree) Node(path string) (Node, bool) {
	for at, n := range t.Nodes() {
		if at == path {
			return n, true
		}
	}
	return Node{}, false
}

// Properties returns the names and values of a node. A value is a part of the bytes of the tree.
func (n Node) Properties() iter.Seq2[string, []byte] {
	return func(yield func(string, []byte) bool) {
		for k := range n.tokens() {
			if !yield(k.name, k.value) {
				return
			}
		}
	}
}

// tokens returns the properties of a node, which are before the nodes within it.
func (n Node) tokens() iter.Seq[token] {
	return func(yield func(token) bool) {
		for at := n.at; ; {
			k, _ := n.t.token(at)
			if k.kind != property && k.kind != nop || k.kind == property && !yield(k) {
				return
			}
			at = k.next
		}
	}
}

// Property returns the value of a property.
func (n Node) Property(name string) ([]byte, bool) {
	for one, v := range n.Properties() {
		if one == name {
			return v, true
		}
	}
	return nil, false
}

// Set gives a property a value, in the bytes that Parse was given. A property that the node does not have is added behind its
// others. The size of the tree stays. If there is no room it returns ErrRoom, and has changed nothing.
func (t *Tree) Set(path, name string, value []byte) error {
	n, ok := t.Node(path)
	if !ok {
		return ErrNode
	}
	if name == "" || len(name) > maxName || strings.Contains(name, "\x00") {
		return ErrName
	}
	at, cut := n.at, 0
	for k := range n.tokens() {
		if at = k.next; k.name == name {
			at, cut = k.at, k.next-k.at
			break
		}
	}
	if len(value) > t.Size() {
		return ErrRoom
	}
	all := t.block(names)
	where := bytes.Index(all, []byte(name+"\x00")) // also as the end of a longer name, as other writers do
	if where < 0 {
		where, all = len(all), append(slices.Clip(all), name+"\x00"...)
	}
	put := make([]byte, 0, 12+len(value)+3)
	for _, word := range []int{property, len(value), where} {
		put = binary.BigEndian.AppendUint32(put, uint32(word)) //nolint:gosec // none is over the size of the tree
	}
	put = append(put, value...)
	put = append(put, make([]byte, -len(put)&3)...)
	return t.change(at, cut, put, all)
}

// Delete deletes a property. What it took is room for others.
func (t *Tree) Delete(path, name string) error {
	n, ok := t.Node(path)
	if !ok {
		return ErrNode
	}
	for k := range n.tokens() {
		if k.name == name {
			return t.change(k.at, k.next-k.at, nil, t.block(names))
		}
	}
	return ErrProperty
}

// Add adds a node without properties, as the last one within its parent. The size of the tree stays, as with Set.
func (t *Tree) Add(path string) error {
	slash := strings.LastIndex(path, "/")
	if slash < 0 {
		return ErrNode
	}
	parent, name := path[:slash], path[slash+1:]
	if parent == "" {
		parent = "/"
	}
	n, ok := t.Node(parent)
	if !ok {
		return ErrNode
	}
	if _, taken := t.Node(path); taken || name == "" || len(name) > maxName || strings.Contains(name, "\x00") {
		return ErrName
	}
	if parent != "/" && strings.Count(parent, "/")+1 == maxDepth {
		return ErrName
	}
	at := n.at
	for depth := 0; ; {
		k, _ := t.token(at)
		if k.kind == endNode {
			if depth == 0 {
				break
			}
			depth--
		} else if k.kind == beginNode {
			depth++
		}
		at = k.next
	}
	put := binary.BigEndian.AppendUint32(nil, beginNode)
	put = append(put, name...)
	put = append(put, make([]byte, aligned(len(name)+1, 4)-len(name))...)
	return t.change(at, 0, binary.BigEndian.AppendUint32(put, endNode), t.block(names))
}

// change puts bytes in the place of cut others of the structure, and the names in the place of those there are.
func (t *Tree) change(at, cut int, put, all []byte) error {
	s := t.block(structure)
	parts := [3][]byte{bytes.Clone(t.block(reservedMap)), slices.Concat(s[:at], put, s[at+cut:]), bytes.Clone(all)}
	places, ok := t.place(parts, false)
	if !ok {
		places, ok = t.place(parts, true)
	}
	if !ok {
		parts[structure], parts[names] = repack(parts[structure], parts[names])
		if places, ok = t.place(parts, true); !ok {
			return ErrRoom
		}
	}
	for i := range t.blocks {
		clear(t.block(i))
	}
	for i, part := range parts {
		t.blocks[i].at, t.blocks[i].size = places[i], len(part)
		copy(t.b[places[i]:], part)
		t.put(t.blocks[i].word, places[i])
	}
	t.put(wLenNames, len(parts[names]))
	if t.word(wVersion) >= 17 {
		t.put(wLenStruct, len(parts[structure]))
	}
	return nil
}

func (t *Tree) put(word, v int) {
	binary.BigEndian.PutUint32(t.b[4*word:], uint32(v)) //nolint:gosec // no offset is over the size of the tree
}

// place finds a place for each block, in the order that they have. A block stays where it is unless one before it grew into it.
// If tight, each goes as far to the front as it can.
func (t *Tree) place(parts [3][]byte, tight bool) (places [3]int, ok bool) {
	free := header16
	if t.word(wVersion) >= 17 {
		free = header17
	}
	for _, i := range t.order() {
		places[i] = aligned(free, t.blocks[i].align)
		if !tight {
			places[i] = max(places[i], t.blocks[i].at)
		}
		free = places[i] + len(parts[i])
	}
	return places, free <= len(t.b)
}

// repack returns a structure without the entries that say nothing, and its names without those that no property has any more. The
// longest are first, as a name can be the end of a longer one.
func repack(s, all []byte) (less, used []byte) {
	t := &Tree{b: slices.Concat(s, all)}
	t.blocks[structure], t.blocks[names] = block{size: len(s)}, block{at: len(s), size: len(all)}
	has := map[string]bool{}
	for k := range t.entries() {
		if k.kind == property {
			has[k.name] = true
		}
	}
	for _, name := range slices.SortedFunc(maps.Keys(has), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), strings.Compare(a, b))
	}) {
		if !bytes.Contains(used, []byte(name+"\x00")) {
			used = append(used, name+"\x00"...)
		}
	}
	for k := range t.entries() {
		at := len(less)
		if k.kind == nop {
			continue
		}
		less = append(less, s[k.at:k.next]...)
		if k.kind == property {
			where := bytes.Index(used, []byte(k.name+"\x00"))
			binary.BigEndian.PutUint32(less[at+8:], uint32(where)) //nolint:gosec // the names are not longer than before
		}
	}
	return less, used
}

// entries returns all entries of the structure, the end included.
func (t *Tree) entries() iter.Seq[token] {
	return func(yield func(token) bool) {
		for at := 0; ; {
			k, _ := t.token(at)
			if !yield(k) || k.kind == end {
				return
			}
			at = k.next
		}
	}
}

// New returns a tree of that size with only a root in it. It returns ErrRoom if the size is too small for that.
func New(size int) ([]byte, error) {
	const root = 16 // a node that begins and ends, with an empty name, and the end
	least := aligned(header17, 8) + reserved + root
	if size < least || int64(size) > 1<<31 {
		return nil, ErrRoom
	}
	b := make([]byte, size)
	for i, v := range []int{magic, size, least - root, least, aligned(header17, 8), 17, 16, 0, 0, root} {
		binary.BigEndian.PutUint32(b[4*i:], uint32(v)) //nolint:gosec // the size is checked
	}
	for i, v := range []uint32{beginNode, 0, endNode, end} {
		binary.BigEndian.PutUint32(b[least-root+4*i:], v)
	}
	return b, nil
}

// Place is where a tree is in an image.
type Place struct{ At, Size int64 }

// Find returns the places in an image where there is the header of a tree that fits in the image. Parse says whether the rest is
// a tree too. A tree within another one, as in an image of several parts, has a place of its own.
func Find(r io.ReaderAt, size int64) iter.Seq2[Place, error] {
	const chunk = 1 << 20
	return func(yield func(Place, error) bool) {
		b := make([]byte, chunk+header17-1)
		for at := int64(0); at < size; at += chunk {
			n, err := r.ReadAt(b[:min(int64(len(b)), size-at)], at)
			if err != nil && (!errors.Is(err, io.EOF) || int64(n) < min(int64(len(b)), size-at)) {
				yield(Place{}, err)
				return
			}
			for i := 0; i < min(n, chunk); i++ {
				next := bytes.IndexByte(b[i:n], magic>>24)
				if next < 0 || i+next >= chunk {
					break
				}
				i += next
				if total := sizeOf(b[i:min(n, i+header17)]); total > 0 && total <= size-at-int64(i) &&
					!yield(Place{at + int64(i), total}, nil) {
					return
				}
			}
		}
	}
}
