// SPDX-License-Identifier: BSD-3-Clause

package jsondoc

import (
	"container/heap"
	"slices"
	"strconv"
	"strings"
)

// Tree is a document in memory, for Compare.
type Tree struct{ root *node }

// node is one value. Its kind is the first byte of its token: { [ " 0 for an object, an array, a string and a number, t for true
// and false, n for null. text is a string decoded, or a number as it is written.
type node struct {
	kind    byte
	text    string
	members map[string]*node
	items   []*node
}

// Change is one difference between two documents. Pointer says where it is. Kind says what differs:
//
//   - "value": the string, number or boolean there. Was and Now have both, a string decoded and a number as it is written.
//   - "type": the JSON type.
//   - "length": the number of elements of an array.
//   - "presence": only one of the documents has the member.
type Change struct{ Pointer, Kind, Was, Now string }

// maxComparedPointer is the longest pointer in a Tree.
const maxComparedPointer = 2 << 10

// ReadTree reads a document for Compare. It returns ErrShape if the document is not valid, or needs more memory than the caller
// allows: most limits the number of values, and room the bytes of all pointers and texts together. A pointer may have 2 KiB. If a
// name comes twice, the last value counts, but the limits count both.
func ReadTree(doc []byte, most int, room int64) (*Tree, error) {
	r := treeReader{r: open(doc, DuplicateName), most: most, room: room}
	root, err := r.value(0)
	if err != nil || r.r.end() != nil {
		return nil, ErrShape
	}
	return &Tree{root: root}, nil
}

// Text returns the string that the member of the outermost object with this name holds, or "" if there is none.
func (t *Tree) Text(name string) string {
	if v := t.root.members[name]; v != nil && v.kind == '"' {
		return v.text
	}
	return ""
}

type treeReader struct {
	r    reader
	most int
	room int64
}

// value reads a value whose escaped pointer has n bytes.
func (r *treeReader) value(n int64) (*node, error) {
	tok, err := r.r.token()
	if err != nil {
		return nil, err
	}
	if r.most--; r.most < 0 || n > maxComparedPointer {
		return nil, ErrShape
	}
	v := &node{kind: byte(tok.Kind())}
	switch v.kind {
	case '{', '[':
		if v.kind == '{' {
			err = r.object(v, n)
		} else {
			err = r.array(v, n)
		}
	case 'f', 't':
		v.kind, v.text = 't', tok.String()
	default:
		v.text = tok.String()
	}
	if r.room -= n + int64(len(v.text)); err != nil || r.room < 0 {
		return nil, ErrShape
	}
	return v, nil
}

func (r *treeReader) object(v *node, n int64) error {
	v.members = map[string]*node{}
	for r.r.peek() != '}' {
		name, err := r.r.token()
		if err != nil {
			return err
		}
		key := name.String()
		inner, err := r.value(n + 1 + int64(len(key)+strings.Count(key, "~")+strings.Count(key, "/")))
		if err != nil {
			return err
		}
		v.members[key] = inner
	}
	_, err := r.r.token()
	return err
}

func (r *treeReader) array(v *node, n int64) error {
	for i := 0; r.r.peek() != ']'; i++ {
		inner, err := r.value(n + 1 + int64(len(strconv.Itoa(i))))
		if err != nil {
			return err
		}
		v.items = append(v.items, inner)
	}
	_, err := r.r.token()
	return err
}

// Compare returns the changes from a to b, ordered by their pointers as bytes. If there are more than most, it returns the first
// of them in that order, and true. It never holds more than one over most.
func Compare(a, b *Tree, most int) ([]Change, bool) {
	k := kept{most: most}
	diff(a.root, b.root, nil, k.add)
	slices.SortFunc(k.held, byPointer)
	return k.held, k.capped
}

func byPointer(x, y Change) int { return strings.Compare(x.Pointer, y.Pointer) }

// kept has the first changes, in the order of their pointers, of those found so far. It is a heap whose root is the last of them.
type kept struct {
	most   int
	held   []Change
	capped bool
}

func (k *kept) add(c Change) {
	heap.Push(k, c)
	if len(k.held) > k.most {
		heap.Pop(k)
		k.capped = true
	}
}

func (k *kept) Len() int           { return len(k.held) }
func (k *kept) Less(i, j int) bool { return byPointer(k.held[i], k.held[j]) > 0 }
func (k *kept) Swap(i, j int)      { k.held[i], k.held[j] = k.held[j], k.held[i] }
func (k *kept) Push(c any)         { k.held = append(k.held, c.(Change)) }

func (k *kept) Pop() any {
	last := k.held[len(k.held)-1]
	k.held = k.held[:len(k.held)-1]
	return last
}

// diff calls keep for each change from a to b, two values at path.
func diff(a, b *node, path []string, keep func(Change)) {
	add := func(kind string, path []string) { keep(Change{Pointer: Pointer(path...), Kind: kind}) }
	switch {
	case a.kind != b.kind:
		add("type", path)
	case a.kind == '{':
		for key, x := range a.members {
			if y, ok := b.members[key]; ok {
				diff(x, y, append(path, key), keep)
			} else {
				add("presence", append(path, key))
			}
		}
		for key := range b.members {
			if _, ok := a.members[key]; !ok {
				add("presence", append(path, key))
			}
		}
	case a.kind == '[':
		if len(a.items) != len(b.items) {
			add("length", path)
		}
		for i := range min(len(a.items), len(b.items)) {
			diff(a.items[i], b.items[i], append(path, strconv.Itoa(i)), keep)
		}
	case a.text != b.text:
		keep(Change{Pointer(path...), "value", a.text, b.text})
	}
}
