// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"hash/crc32"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/firmware/fdt"
	"github.com/sineferro/libhootl/tools/internal/tool"
	"github.com/sineferro/libhootl/tools/internal/tooltest"
)

const treeSize = 2046 // no multiple of 4, as the data behind it begins at one

// builder makes an image tree by package fdt, which has tests of its own.
type builder struct {
	t    testing.TB
	b    []byte
	tree *fdt.Tree
}

func (b *builder) add(path string, properties ...string) *builder {
	b.t.Helper()
	if err := b.tree.Add(path); err != nil {
		b.t.Fatal(path, err)
	}
	for i := 0; i < len(properties); i += 2 {
		if err := b.tree.Set(path, properties[i], []byte(properties[i+1])); err != nil {
			b.t.Fatal(path, err)
		}
	}
	return b
}

func word(v int) string { return string(binary.BigEndian.AppendUint32(nil, uint32(v))) }

const (
	oldKernel = "the old kernel"
	oldDisk   = "a disk"
	gap       = "\x00\x00\x00\x00\x00\x00" // behind the disk
)

func sha(s string) string { h := sha256.Sum256([]byte(s)); return string(h[:]) }

func crc(s string) string { return word(int(crc32.ChecksumIEEE([]byte(s)))) }

// start makes a tree with a kernel in it.
func start(t testing.TB) *builder {
	t.Helper()
	b, err := fdt.New(treeSize)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := fdt.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	one := &builder{t, b, tree}
	return one.add("/images").
		add("/images/kernel", "type", "kernel\x00", "compression", "gzip\x00", "data", oldKernel).
		add("/images/kernel/hash-1", "algo", "sha256\x00", "value", sha(oldKernel)).
		add("/configurations", "default", "b\x00").
		add("/configurations/a", "kernel", "kernel\x00", "description", "some\x00").
		add("/configurations/b", "loadables", "disk\x00other\x00", "fdt", "none\x00")
}

// behind adds two members behind the tree, at 0 and 12, and returns an image with the tree at 8 and another region behind all.
func behind(b *builder, position bool) []byte {
	base := (treeSize + 3) &^ 3
	place := func(at int) []string {
		if position {
			return []string{"data-position", word(base + at)}
		}
		return []string{"data-offset", word(at)}
	}
	b.add("/images/disk", append(place(0), "data-size", word(len(oldDisk)))...).
		add("/images/disk/hash@1", "algo", "crc32\x00", "value", crc(oldDisk)).
		add("/images/other", append(place(12), "data-size", word(5))...)
	return []byte("12345678" + string(b.b) + strings.Repeat("\x00", base-treeSize) + oldDisk + gap +
		"other\x00\x00\x00" + "the next region")
}

func TestList(t *testing.T) {
	b := start(t).add("/images/kernel/signature-1", "algo", "sha256,rsa2048\x00").
		add("/configurations/b/signature", "algo", "x\x00").
		add("/images/kernel/hash-2", "algo", "sha1\x00", "value", "wrong").
		add("/images/kernel/hash-3", "algo", "new\x00")
	in := tooltest.File(t, behind(b, false))
	want := `member kernel: 14 bytes, type kernel, compression gzip
    hash sha256: right
    hash sha1: wrong
    hash new: unknown
    signature /images/kernel/signature-1, not checked
member disk: 6 bytes at 0x808
    hash crc32: right
member other: 5 bytes at 0x814
configuration a
    kernel: kernel
configuration b, the default
    loadables: disk
    loadables: other
    fdt: none, which is not there
    signature /configurations/b/signature, not checked
`
	if got := tooltest.OK(t, root(), "list", "--in", in, "--at", "8"); got != want {
		t.Errorf("it printed %s", got)
	}
	got := tooltest.OK(t, root(), "list", "--json", "--in", in, "--at", "8")
	for _, want := range []string{"{\n  \"size\": 2046,\n  \"members\": [\n", `    {
      "name": "disk",
      "type": "",
      "compression": "",
      "description": "",
      "size": 6,
      "at": 2056,
      "encrypted": false,
      "hashes": [
        {
          "algorithm": "crc32",
          "state": "right"
        }
      ],
      "signatures": []
    },
`, `    {
      "name": "a",
      "default": false,
      "uses": [
        {
          "as": "kernel",
          "member": "kernel",
          "there": true
        }
      ],
      "signatures": []
    },
`} {
		if !strings.Contains(got, want) {
			t.Errorf("it printed %s, without %s", got, want)
		}
	}
}

func TestExtract(t *testing.T) {
	for _, position := range []bool{false, true} {
		in := tooltest.File(t, behind(start(t), position))
		for name, want := range map[string]string{"kernel": oldKernel, "disk": oldDisk, "other": "other"} {
			tooltest.OK(t, root(), "extract", name, "--in", in, "--at", "8", "--out", in+name)
			if got := string(tooltest.Read(t, in+name)); got != want {
				t.Errorf("%s is %q, want %q", name, got, want)
			}
		}
	}
}

// says reads the image tree of an image anew.
func says(t *testing.T, path string) (tree *fdt.Tree, image string) {
	t.Helper()
	b := tooltest.Read(t, path)
	tree, err := fdt.Parse(b[8:])
	if err != nil {
		t.Fatal(err)
	}
	return tree, string(b)
}

func property(t *testing.T, tree *fdt.Tree, path, name string) string {
	t.Helper()
	n, ok := tree.Node(path)
	if !ok {
		t.Fatal("there is no", path)
	}
	v, _ := n.Property(name)
	return string(v)
}

func TestReplaceInTheTree(t *testing.T) {
	const larger = "a kernel that is longer than the old one"
	for _, c := range []struct {
		data, want string
		flags      []string
	}{
		{"short", "short", nil},
		{"short", "short" + strings.Repeat("\x00", len(oldKernel)-5), []string{"--pad"}},
		{"", "", nil},
		{"sixteen bytes ok", "sixteen bytes ok", nil}, // the padding of the old one is room
		{larger, larger, []string{"--move"}},
		{larger, larger, []string{"--move", "--pad"}},
	} {
		in := tooltest.File(t, behind(start(t), false))
		_, before := says(t, in)
		args := []string{"replace", "kernel", tooltest.File(t, []byte(c.data)), "--in", in, "--at", "8", "--in-place"}
		tooltest.OK(t, root(), append(args, c.flags...)...)
		tree, after := says(t, in)
		if got := property(t, tree, "/images/kernel", "data"); got != c.want {
			t.Errorf("the kernel is %q, want %q", got, c.want)
		}
		if got := property(t, tree, "/images/kernel/hash-1", "value"); got != sha(c.want) {
			t.Errorf("the hash of %q is %x", c.want, got)
		}
		if tree.Size() != treeSize || len(after) != len(before) || after[8+treeSize:] != before[8+treeSize:] {
			t.Error("the size of the tree changed, or something behind it")
		}
	}
}

func TestReplaceBehindTheTree(t *testing.T) {
	const base = 8 + treeSize + 2
	const region = "2076" // the tree and 28 bytes
	for _, position := range []bool{false, true} {
		for _, c := range []struct {
			name, member, data string
			flags              []string
			want               string // what is behind the tree
			size, moved        int
		}{
			{"shorter", "disk", "new", nil, "new\x00\x00\x00" + gap + "other\x00\x00\x00the next region", 3, 12},
			{"shorter, padded", "disk", "new", []string{"--pad"},
				"new\x00\x00\x00" + gap + "other\x00\x00\x00the next region", 6, 12},
			{"up to the next", "disk", "123456789012", nil, "123456789012other\x00\x00\x00the next region", 12, 12},
			{"over the next", "disk", "1234567890123", []string{"--move", "--size", region},
				"1234567890123\x00\x00\x00otherhe next region", 13, 16},
			{"the last", "other", "12345678", nil, oldDisk + gap + "12345678the next region", 8, 12},
			{"the last, up to the end of the region", "other", "123456789012", []string{"--size", "2072"},
				oldDisk + gap + "123456789012next region", 12, 12},
		} {
			t.Run(c.name, func(t *testing.T) {
				in := tooltest.File(t, behind(start(t), position))
				args := []string{"replace", c.member, tooltest.File(t, []byte(c.data)), "--in", in, "--at", "8", "--in-place"}
				tooltest.OK(t, root(), append(args, c.flags...)...)
				tree, after := says(t, in)
				if after[base:] != c.want {
					t.Errorf("behind the tree is %q, want %q", after[base:], c.want)
				}
				if got := property(t, tree, "/images/"+c.member, "data-size"); got != word(c.size) {
					t.Errorf("the size is %x", got)
				}
				by, from := "data-offset", 0
				if position {
					by, from = "data-position", treeSize+2
				}
				if got := property(t, tree, "/images/other", by); got != word(from+c.moved) {
					t.Errorf("the other member is said to be at %x", got)
				}
				if got := tooltest.OK(t, root(), "list", "--in", in, "--at", "8"); strings.Contains(got, "wrong") {
					t.Errorf("a hash is wrong: %s", got)
				}
			})
		}
	}
}

// What is at a multiple of a larger power of two still is after it has moved.
func TestMoveKeepsTheAlignment(t *testing.T) {
	b := start(t).
		add("/images/one", "data-position", word(2048), "data-size", word(512)).
		add("/images/two", "data-position", word(2560), "data-size", word(1))
	image := make([]byte, 3584)
	copy(image, b.b)
	image[2560] = 'x'
	in, piece := tooltest.File(t, image), tooltest.File(t, make([]byte, 513))
	tooltest.OK(t, root(), "replace", "one", piece, "--in", in, "--in-place", "--move", "--size", "3584")
	after := tooltest.Read(t, in)
	tree, err := fdt.Parse(after)
	if err != nil {
		t.Fatal(err)
	}
	if got := property(t, tree, "/images/two", "data-position"); got != word(3072) || after[3072] != 'x' {
		t.Errorf("it moved to %x", got)
	}
}

func TestReplaceSaysWhatNoLongerHolds(t *testing.T) {
	b := start(t).add("/images/kernel/signature-1").add("/configurations/a/signature-1").add("/configurations/b/signature-1")
	in := tooltest.File(t, behind(b, false))
	_, before := says(t, in)
	for member, want := range map[string]string{
		"kernel": "the signature /images/kernel/signature-1 no longer holds\n" +
			"the signature /configurations/a/signature-1 no longer holds\n",
		"other": "the signature /configurations/b/signature-1 no longer holds\n",
	} {
		piece := tooltest.File(t, []byte("x"))
		if got := tooltest.Says(t, root(), "replace", member, piece, "--in", in, "--at", "8", "--out", in+member); got != want {
			t.Errorf("it said %q, want %q", got, want)
		}
	}
	if _, after := says(t, in); after != before {
		t.Error("the image changed")
	}
}

func TestRefusals(t *testing.T) {
	plain := func(t *testing.T) []byte { return behind(start(t), false) }
	with := func(path string, properties ...string) func(t *testing.T) []byte {
		return func(t *testing.T) []byte { return behind(start(t).add(path, properties...), false) }
	}
	list := []string{"list"}
	put := func(member string, size int, flags ...string) []string {
		return append([]string{"replace", member, tooltest.File(t, make([]byte, size)), "--in-place"}, flags...)
	}
	for _, c := range []struct {
		name  string
		image func(t *testing.T) []byte
		args  []string
		code  exitcode.Code
	}{
		{"no such member", plain, put("none", 1), 1},
		{"larger in the tree", plain, put("kernel", 17), 1},
		{"no room in the tree", plain, put("kernel", treeSize, "--move"), 1},
		{"no room before the next", plain, put("disk", 13), 1},
		{"no word on how far to move", plain, put("disk", 13, "--move"), 1},
		{"no room to move", plain, put("disk", 13, "--move", "--size", "2068"), 1},
		{"no room behind the last", plain, put("other", 9), 1},
		{"no room in the region", plain, put("other", 9, "--size", "2068"), 1},
		{"no room in the image", plain, put("other", 100, "--size", "0x10000"), 1},
		{"an unknown hash", with("/images/kernel/hash-2", "algo", "new\x00"), put("kernel", 1), 1},
		{"an encrypted member", with("/images/kernel/cipher"), put("kernel", 1), 1},
		{"a member without data", with("/images/none"), list, 1},
		{"data of no size", with("/images/none", "data-offset", word(0)), list, 1},
		{"data past the end", with("/images/none", "data-offset", word(0), "data-size", word(1<<20)), list, 1},
		{"no data past the end", with("/images/none", "data-offset", word(1<<20), "data-size", word(0)), list, 1},
		{"data at 4 GiB", with("/images/none", "data-position", "\xff\xff\xff\xff", "data-size", word(1)), list, 1},
		{"the data of two", with("/images/twin", "data-offset", word(4), "data-size", word(4)), put("disk", 1), 1},
		{"data at a place in the tree", with("/images/in", "data-position", word(50), "data-size", word(4)), put("in", 1), 1},
		{"no such file", plain, []string{"replace", "kernel", "/none/none", "--in-place"}, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := c.image(t)
			in := tooltest.File(t, b)
			tooltest.Fails(t, c.code, root(), append(c.args, "--in", in, "--at", "8")...)
			if !bytes.Equal(tooltest.Read(t, in), b) {
				t.Error("the image changed")
			}
		})
	}
	none, err := fdt.New(100)
	if err != nil {
		t.Fatal(err)
	}
	tooltest.Fails(t, 1, root(), "list", "--in", tooltest.File(t, none))
}

func FuzzOpen(f *testing.F) {
	for _, position := range []bool{false, true} {
		f.Add(behind(start(f), position), []byte("new"), uint16(2100))
	}
	f.Fuzz(func(t *testing.T, b, data []byte, region uint16) {
		in := tooltest.File(t, b)
		image, err := tool.Open(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		defer image.Close()
		tree, err := open(image, 8)
		if err != nil {
			return
		}
		for i := range tree.members {
			// A fresh one each time, as a replacement changes it.
			one, err := open(image, 8)
			if err != nil {
				t.Fatal(err)
			}
			patches, err := one.replace(&one.members[i], data, choice{move: true, region: int64(region)})
			if err != nil {
				continue
			}
			after := bytes.Clone(b)
			for _, p := range patches {
				if p.At < 0 || p.At+int64(len(p.Data)) > int64(len(b)) {
					t.Fatalf("%d bytes at %d are not within the image", len(p.Data), p.At)
				}
				copy(after[p.At:], p.Data)
			}
			if !bytes.Equal(after[:8], b[:8]) {
				t.Fatal("what is before the tree changed")
			}
			changed, err := tool.Open(t.Context(), tooltest.File(t, after))
			if err != nil {
				t.Fatal(err)
			}
			defer changed.Close()
			again, err := open(changed, 8)
			if err != nil {
				t.Fatalf("after the change: %v", err)
			}
			if !bytes.Equal(again.members[i].data, data) {
				t.Fatalf("the data is %q, want %q", again.members[i].data, data)
			}
		}
	})
}

func TestInterrupted(t *testing.T) {
	in := tooltest.File(t, behind(start(t), false))
	small := tooltest.File(t, []byte("new"))
	tooltest.Interrupted(t, root, filepath.Dir(in), "list", "--at", "8", "--in", in)
	tooltest.Interrupted(t, root, filepath.Dir(in), "extract", "disk", "--at", "8", "--in", in, "--out", in+".disk")
	tooltest.Interrupted(t, root, filepath.Dir(in), "replace", "disk", small, "--at", "8", "--in", in, "--in-place")
}

func TestExtractOfDamagedData(t *testing.T) {
	b := behind(start(t), false)
	b[bytes.Index(b, []byte(oldDisk))] ^= 1
	in := tooltest.File(t, b)
	const wrong = "the hash crc32 of disk is wrong"
	got := tooltest.Fails(t, 1, root(), "extract", "disk", "--at", "8", "--in", in, "--out", in+".1")
	if !strings.Contains(got, wrong) {
		t.Errorf("it said %s", got)
	}
	tooltest.NotThere(t, in+".1")
	got = tooltest.Says(t, root(), "extract", "disk", "--damaged", "--at", "8", "--in", in, "--out", in+".1")
	if !strings.Contains(got, wrong) || len(tooltest.Read(t, in+".1")) != len(oldDisk) {
		t.Errorf("it said %s", got)
	}
	unknown := tooltest.File(t, start(t).add("/images/kernel/hash-2", "algo", "new\x00", "value", "x").b)
	got = tooltest.Says(t, root(), "extract", "kernel", "--in", unknown, "--out", unknown+".1")
	if !strings.Contains(got, "new") {
		t.Errorf("of a hash that it does not know it said %q", got)
	}
}
