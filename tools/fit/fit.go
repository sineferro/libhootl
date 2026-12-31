// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"cmp"
	"crypto/md5"  //nolint:gosec // the format has it
	"crypto/sha1" //nolint:gosec // the format has it
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"slices"
	"strings"

	"github.com/sineferro/libhootl/firmware/fdt"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

const (
	images         = "/images/"
	configurations = "/configurations/"
)

var algorithms = map[string]func() hash.Hash{
	"crc32": func() hash.Hash { return crc32.NewIEEE() }, "md5": md5.New, "sha1": sha1.New, "sha256": sha256.New,
	"sha384": sha512.New384, "sha512": sha512.New,
}

// fit is an image tree within an image.
type fit struct {
	image   *tool.Image
	at      int64 // where the tree begins in the image
	tree    *fdt.Tree
	b       []byte // of the tree
	members []member
	configs []config
}

// member is one of the images that the tree has.
type member struct {
	name, kind, compression, description string
	data                                 []byte
	start                                int64  // of data that is behind the tree, in the image; else -1
	by                                   string // the property that says where that is
	where                                int64  // what that property has
	encrypted                            bool
	hashes                               []digest
	signatures                           []string // the paths of their nodes
}

type digest struct {
	path, algorithm string
	value           []byte
}

func (d digest) of(data []byte) ([]byte, error) {
	begin, known := algorithms[d.algorithm]
	if !known {
		return nil, fmt.Errorf("the hash %s is made with %s, which this program does not know", d.path, tool.Text(d.algorithm))
	}
	h := begin()
	h.Write(data)
	return h.Sum(nil), nil
}

// config is a choice of members that are started together.
type config struct {
	name       string
	isDefault  bool
	names      []string // every text in it, some of which are names of members
	uses       []use
	signatures []string
}

// use is a member that a configuration names, and what for.
type use struct {
	As     string `json:"as"`
	Member string `json:"member"`
	There  bool   `json:"there"`
}

// uses are the properties of a configuration that name members.
var uses = []string{"kernel", "fdt", "ramdisk", "firmware", "loadables", "fpga", "setup", "script", "standalone"}

func text(n fdt.Node, name string) string {
	v, _ := n.Property(name)
	first, _, _ := bytes.Cut(v, []byte{0})
	return string(first)
}

// number is a property of one number. It is not ok if there is none, or if it is of another size.
func number(n fdt.Node, name string) (v int64, ok bool) {
	b, _ := n.Property(name)
	if len(b) != 4 {
		return 0, false
	}
	return int64(binary.BigEndian.Uint32(b)), true
}

// open reads the image tree at that place.
func open(image *tool.Image, at int64) (*fit, error) {
	tree, b, err := image.Tree(at)
	if err != nil {
		return nil, err
	}
	f := &fit{image: image, at: at, tree: tree, b: b}
	first := ""
	if n, ok := tree.Node("/configurations"); ok {
		first = text(n, "default")
	}
	for path, n := range tree.Nodes() {
		if name, in := strings.CutPrefix(path, images); in {
			name, below, deeper := strings.Cut(name, "/")
			if !deeper {
				m, err := f.member(name, n)
				if err != nil {
					return nil, fmt.Errorf("%s: %s: %w", image.Name(), tool.Text(path), err)
				}
				f.members = append(f.members, m)
				continue
			}
			f.members[len(f.members)-1].below(path, below, n)
		} else if name, in := strings.CutPrefix(path, configurations); in {
			name, below, deeper := strings.Cut(name, "/")
			if !deeper {
				c := config{name: name, isDefault: name == first}
				for as, v := range n.Properties() {
					all := strings.Split(strings.TrimSuffix(string(v), "\x00"), "\x00")
					c.names = append(c.names, all...)
					if slices.Contains(uses, as) {
						for _, one := range all {
							c.uses = append(c.uses, use{As: as, Member: one})
						}
					}
				}
				f.configs = append(f.configs, c)
			} else if strings.HasPrefix(below, "signature") && !strings.Contains(below, "/") {
				c := &f.configs[len(f.configs)-1]
				c.signatures = append(c.signatures, path)
			}
		}
	}
	if len(f.members) == 0 {
		return nil, fmt.Errorf("%s: the device tree at %d has no /images, so it is no image tree", image.Name(), at)
	}
	for _, c := range f.configs { // which may stand before the members
		for i, u := range c.uses {
			c.uses[i].There = slices.ContainsFunc(f.members, func(m member) bool { return m.name == u.Member })
		}
	}
	return f, nil
}

func (f *fit) member(name string, n fdt.Node) (member, error) {
	m := member{name: name, kind: text(n, "type"), compression: text(n, "compression"), description: text(n, "description"),
		start: -1}
	size, sized := number(n, "data-size")
	if position, ok := number(n, "data-position"); ok {
		m.start, m.by, m.where = f.at+position, "data-position", position
	} else if offset, ok := number(n, "data-offset"); ok {
		m.start, m.by, m.where = f.at+(int64(len(f.b))+3)&^3+offset, "data-offset", offset
	}
	if m.start < 0 {
		var there bool
		if m.data, there = n.Property("data"); !there {
			return m, errors.New("it has no data")
		}
		return m, nil
	}
	if !sized {
		return m, errors.New("its data is behind the tree, and nothing says of what size")
	}
	if size == 0 { // which for Bytes is all up to the end
		_, err := f.image.Part(m.start, 0)
		return m, err
	}
	var err error
	m.data, err = f.image.Bytes(m.start, size, tool.MaxTree)
	return m, err
}

// below takes what is said in a node of a member.
func (m *member) below(path, name string, n fdt.Node) {
	switch {
	case strings.Contains(name, "/"):
	case strings.HasPrefix(name, "hash"):
		v, _ := n.Property("value")
		m.hashes = append(m.hashes, digest{path, text(n, "algo"), v})
	case strings.HasPrefix(name, "signature"):
		m.signatures = append(m.signatures, path)
	case strings.HasPrefix(name, "cipher"):
		m.encrypted = true
	}
}

func (f *fit) find(name string) (*member, error) {
	i := slices.IndexFunc(f.members, func(m member) bool { return m.name == name })
	if i < 0 {
		return nil, fmt.Errorf("%s: there is no member %s", f.image.Name(), name)
	}
	return &f.members[i], nil
}

// signed returns the signatures that are over a member: its own, and those of the configurations that it is in.
func (f *fit) signed(m *member) []string {
	over := slices.Clone(m.signatures)
	for _, c := range f.configs {
		if slices.Contains(c.names, m.name) {
			over = append(over, c.signatures...)
		}
	}
	return over
}

// choice is how a member of another size is put in the place of the old one.
type choice struct {
	pad  bool // smaller data gets zero bytes, so that the size of the member stays
	move bool // larger data moves what is behind it
	// region is the size of the part of the image that is for the image tree and all behind it, or 0 if nobody said.
	region int64
}

// replace gives a member other data, and returns what has to be written for that.
func (f *fit) replace(m *member, data []byte, how choice) ([]tool.Patch, error) {
	no := func(format string, a ...any) error { return fmt.Errorf(f.image.Name()+": "+format, a...) }
	if m.encrypted {
		return nil, no("the member %s is encrypted", m.name)
	}
	old := int64(len(m.data))
	data = slices.Clone(data)
	if short := old - int64(len(data)); how.pad && short > 0 {
		data = append(data, make([]byte, short)...)
	}
	// What a boot loader finds in the tree, in the order in which it is written.
	type entry struct {
		path, name string
		value      []byte
	}
	var entries []entry
	var patches []tool.Patch
	path := images + m.name
	size := binary.BigEndian.AppendUint32(nil, uint32(len(data))) //nolint:gosec // see maxMember
	if m.start < 0 {
		if int64(len(data)) > (old+3)&^3 && !how.move {
			return nil, no("%s has %d bytes, and not %d. --move moves what is behind it in the tree", m.name, old, len(data))
		}
		entries = append(entries, entry{path, "data", data})
		if n, _ := f.tree.Node(path); has(n, "data-size") {
			entries = append(entries, entry{path, "data-size", size})
		}
	} else {
		room, behind, err := f.room(m, how.region)
		if err != nil {
			return nil, err
		}
		if more := int64(len(data)) - room; more > 0 {
			if len(behind) == 0 || !how.move {
				return nil, no("there is room for %d bytes in the place of %s, and not for %d. --move moves the members "+
					"behind it, and --size says how far the last one may go", room, m.name, len(data))
			}
			moved, shift, err := f.shift(behind, more, how.region)
			if err != nil {
				return nil, err
			}
			patches = append(patches, moved)
			old = moved.At - m.start
			for _, o := range behind {
				v := binary.BigEndian.AppendUint32(nil, uint32(o.where+shift)) //nolint:gosec // it is within the image
				entries = append(entries, entry{images + o.name, o.by, v})
			}
		}
		entries = append(entries, entry{path, "data-size", size})
		// Nothing of longer data, or of what has moved, stays behind.
		padded := append(slices.Clone(data), make([]byte, max(0, old-int64(len(data))))...)
		patches = append(patches, tool.Patch{At: m.start, Data: padded})
	}
	for _, h := range m.hashes {
		v, err := h.of(data)
		if err != nil {
			return nil, no("%w", err)
		}
		entries = append(entries, entry{h.path, "value", v})
	}
	for _, e := range entries {
		if err := f.tree.Set(e.path, e.name, e.value); err != nil {
			return nil, no("%w", err)
		}
	}
	return append(patches, tool.Patch{At: f.at, Data: f.b}), nil
}

func has(n fdt.Node, name string) bool {
	_, ok := n.Property(name)
	return ok
}

// room returns how many bytes there are for a member whose data is behind the tree, and the members behind it in their order.
// There is room up to the next member, and for the last one up to the end of the region. If nobody said where that is, it is what
// the last one has now.
func (f *fit) room(m *member, region int64) (int64, []*member, error) {
	if m.start < f.at+int64(len(f.b)) {
		return 0, nil, fmt.Errorf("%s: the data of %s is within the tree or before it", f.image.Name(), m.name)
	}
	size := int64(len(m.data))
	var behind []*member
	for i := range f.members {
		o := &f.members[i]
		if o == m || o.start < 0 || len(o.data) == 0 {
			continue
		}
		if o.start < m.start+max(1, size) && m.start < o.start+int64(len(o.data)) {
			return 0, nil, fmt.Errorf("%s: %s and %s have the same data, or a part of it", f.image.Name(), m.name, o.name)
		}
		if o.start > m.start {
			behind = append(behind, o)
		}
	}
	slices.SortFunc(behind, func(a, b *member) int { return cmp.Compare(a.start, b.start) })
	end := m.start + (size+3)&^3
	if len(behind) > 0 {
		end = behind[0].start
	} else if region > 0 {
		end = min(f.at+region, f.image.Size)
	}
	return max(0, end-m.start), behind, nil
}

// shift moves members towards the end of the region by more bytes at least, and says by how many. They stay at multiples of what
// they are at multiples of now, up to a page, as a boot loader may need that.
func (f *fit) shift(behind []*member, more, region int64) (tool.Patch, int64, error) {
	align, from, end := int64(4096), behind[0].start, int64(0)
	for _, o := range behind {
		for align > 4 && (o.start-f.at)%align != 0 {
			align /= 2
		}
		end = max(end, o.start+int64(len(o.data)))
	}
	by := (more + align - 1) / align * align
	if region == 0 {
		return tool.Patch{}, 0, fmt.Errorf("%s: --move needs a --size, for how far the last member may go", f.image.Name())
	}
	if last := min(f.at+region, f.image.Size); end+by > last {
		return tool.Patch{}, 0, fmt.Errorf("%s: the members behind it would end at %d, and the region ends at %d", f.image.Name(),
			end+by, last)
	}
	b, err := f.image.Bytes(from, end-from, tool.MaxTree)
	return tool.Patch{At: from + by, Data: b}, by, err
}
