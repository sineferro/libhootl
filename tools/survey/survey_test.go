// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	xzfile "github.com/ulikunitz/xz"
	lz "github.com/ulikunitz/xz/lzma"

	"github.com/sineferro/libhootl/encoding/cpio"
	"github.com/sineferro/libhootl/firmware/fdt"
	"github.com/sineferro/libhootl/tools/internal/scan"
	"github.com/sineferro/libhootl/tools/internal/tooltest"
)

// put writes words of 16, 32 or 64 bits and texts at places of a new head of n bytes.
func put(o binary.ByteOrder, n int, at map[int]any) []byte {
	b := make([]byte, n)
	for i, v := range at {
		switch v := v.(type) {
		case uint16:
			o.PutUint16(b[i:], v)
		case uint32:
			o.PutUint32(b[i:], v)
		case uint64:
			o.PutUint64(b[i:], v)
		case string:
			copy(b[i:], v)
		}
	}
	return b
}

func flip(b []byte, at int, v byte) []byte {
	b = bytes.Clone(b)
	b[at] ^= v
	return b
}

func treeOf(t testing.TB, add ...string) []byte {
	t.Helper()
	b, err := fdt.New(512)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := fdt.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range add {
		if err := tree.Add(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := tree.Set("/", "description", []byte("a thing\x00")); err != nil {
		t.Fatal(err)
	}
	return b
}

func packed(t testing.TB, open func(io.Writer) (io.WriteCloser, error)) []byte {
	t.Helper()
	var b bytes.Buffer
	z, err := open(&b)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3000 {
		fmt.Fprintf(z, "line %d\n", i*i)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func archived(t testing.TB) []byte {
	t.Helper()
	var b bytes.Buffer
	w := cpio.NewWriter(&b, 0)
	for _, name := range []string{"a", "b"} {
		if err := w.Entry(cpio.Entry{Name: name, Mode: cpio.TypeFile | 0o644, Links: 1, Size: 5}); err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, "07070")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type known struct {
	name string
	b    []byte
	want finding
	bad  int // a byte of it without which it is not known any more
}

// samples has one of everything that the program knows, by the public description of each format.
func samples(t testing.TB) []known {
	uboot := put(be, 64, map[int]any{0: uint32(0x27051956), 12: uint32(1000), 32: "a kernel"})
	be.PutUint32(uboot[4:], crc32.ChecksumIEEE(uboot))
	disk := put(le, 92, map[int]any{0: "EFI PART", 8: uint32(0x10000), 12: uint32(92), 24: uint64(1)})
	le.PutUint32(disk[16:], crc32.ChecksumIEEE(disk))
	files := put(le, 72, map[int]any{16: "\x78\xe5\x8c\x8c\x3d\x8a\x1c\x4f\x99\x35\x89\x61\x85\xc3\x2d\xd3", 32: uint64(0x20000),
		40: "_FVH", 48: uint16(72)})
	sum := uint16(0)
	for i := 0; i < 72; i += 2 {
		sum -= le.Uint16(files[i:])
	}
	le.PutUint16(files[50:], sum)
	super := map[int]any{1024: uint32(16), 1028: uint32(64), 1024 + 0x18: uint32(2), 1024 + 0x20: uint32(32768),
		1024 + 0x38: uint16(0xef53), 1024 + 0x60: uint32(0x40), 1024 + 0x78: "root"}
	var small bytes.Buffer
	z := gzip.NewWriter(&small)
	io.WriteString(z, "ten bytes.")
	z.Close()
	second := []byte("Linux version 6.1.0 (a@b) #1 SMP\nLinux")
	// One segment, and behind the heads what is in no file, the names of the sections, and what no segment has.
	front := put(le, 0x300, map[int]any{0: "\x7fELF\x02\x01\x01", 16: uint16(2), 18: uint16(62), 20: uint32(1), 32: uint64(64),
		40: uint64(120), 54: uint16(56), 56: uint16(1), 58: uint16(64), 60: uint16(4), 62: uint16(2),
		64: uint32(1), 72: uint64(0), 96: uint64(0x200),
		184 + 4: uint32(8), 184 + 24: uint64(0x200), 184 + 32: uint64(1 << 20),
		248 + 4: uint32(3), 248 + 24: uint64(0x1f0), 248 + 32: uint64(1),
		312 + 4: uint32(1), 312 + 24: uint64(0x200), 312 + 32: uint64(0x100)})
	return []known{
		{"device tree", treeOf(t, "/cpus"), finding{Size: 512, Kind: "device tree", About: "2 nodes, a thing"}, 11},
		{"FIT", treeOf(t, "/images", "/images/kernel", "/images/fdt"),
			finding{Size: 512, Kind: "device tree", About: "FIT with 2 images, a thing"}, 10},
		{"U-Boot", uboot, finding{Size: 1064, Past: true, Kind: "U-Boot image", About: "a kernel"}, 40},
		{"squashfs", put(le, 96, map[int]any{0: "hsqs", 4: uint32(7), 12: uint32(1 << 17), 20: uint16(6), 22: uint16(17),
			28: uint16(4), 40: uint64(5000)}), finding{Size: 5000, Past: true, Kind: "squashfs", About: "zstd, 7 inodes"}, 22},
		{"ext4", put(le, 2048, super), finding{Size: 64 << 12, Past: true, Kind: "ext", About: "ext4, root"}, 1024 + 0x5a},
		{"GPT", disk, finding{Size: 92, Kind: "GPT", About: "the one at the beginning of a disk"}, 60},
		{"cpio", archived(t), finding{Size: int64(len(archived(t))), Kind: "cpio", About: "2 files"}, 10},
		{"gzip", packed(t, func(w io.Writer) (io.WriteCloser, error) {
			z := gzip.NewWriter(w)
			z.Name = "log"
			return z, nil
		}), finding{Kind: "gzip", About: "log"}, 3},
		{"small gzip", small.Bytes(), finding{Kind: "gzip"}, 3},
		{"lz4", append(put(le, 7, map[int]any{0: uint32(0x184d2204), 4: "\x54\x40\x9b"}),
			"\x03\x00\x00\x80abcsum1\x00\x00\x00\x00sum2"...), finding{Size: 26, Kind: "lz4"}, 5},
		{"legacy lz4", put(le, 12, map[int]any{0: uint32(0x184c2102), 4: uint32(4)}),
			finding{Kind: "lz4", About: "the legacy form"}, 7},
		{"bzip2", []byte("BZh91AY&SY1234"), finding{Kind: "bzip2"}, 3},
		{"cramfs", put(le, 76, map[int]any{0: uint32(0x28cd3d45), 4: uint32(76), 8: uint32(1), 16: "Compressed ROMFS",
			44: uint32(3), 48: "root"}), finding{Size: 76, Kind: "cramfs", About: "3 files, root"}, 0},
		{"cramfs, big-endian and old", put(be, 76, map[int]any{0: uint32(0x28cd3d45), 4: uint32(76), 16: "Compressed ROMFS"}),
			finding{Kind: "cramfs"}, 0},
		{"xz", packed(t, func(w io.Writer) (io.WriteCloser, error) { return xzfile.NewWriter(w) }), finding{Kind: "xz"}, 8},
		{"zstd", packed(t, func(w io.Writer) (io.WriteCloser, error) { return zstd.NewWriter(w) }), finding{Kind: "zstd"}, 4},
		{"lzma", packed(t, func(w io.Writer) (io.WriteCloser, error) { return lz.NewWriter(w) }), finding{Kind: "lzma"}, 13},
		{"ELF of 64 bits", put(le, 64, map[int]any{0: "\x7fELF\x02\x01\x01", 16: uint16(3), 18: uint16(183), 20: uint32(1)}),
			finding{Kind: "ELF", About: "shared object, 64 bits, aarch64"}, 6},
		{"ELF, big-endian", put(be, 95, map[int]any{0: "\x7fELF\x01\x02\x01", 16: uint16(2), 18: uint16(8), 20: uint32(1),
			32: uint32(52), 46: uint16(40), 48: uint16(1), 91: uint32(0)}), finding{Size: 92, Kind: "ELF",
			About: "program, 32 bits, mips"}, 20},
		{"ELF with its tables at the front", front, finding{Size: 0x300, Kind: "ELF", About: "program, 64 bits, x86_64"}, 4},
		{"PE", put(le, 200, map[int]any{0: "MZ", 60: uint32(64), 64: "PE", 68: uint16(0x8664), 88: uint16(0x20b),
			156: uint16(11)}), finding{Kind: "PE", About: "UEFI driver, x86_64"}, 65},
		{"volume", files, finding{Size: 0x20000, Past: true, Kind: "UEFI volume", About: "files"}, 60},
		{"descriptor", put(le, 4096, map[int]any{16: uint32(0x0ff0a55a), 20: uint32(0x00040003), 0x44: uint32(0x0fff0100),
			0x48: uint32(0x7fff)}), finding{Size: 4096, Kind: "flash descriptor", About: "2 regions"}, 0x40},
		{"kernel", second, finding{Size: 32, Kind: "Linux version", About: "6.1.0 (a@b) #1 SMP"}, 14},
	}
}

func look(t testing.TB, b []byte, block, chunk int) *surveyed {
	t.Helper()
	all, err := survey(&scan.Area{R: bytes.NewReader(b), Size: int64(len(b)), Chunk: chunk}, block)
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func TestKnown(t *testing.T) {
	for _, s := range samples(t) {
		t.Run(s.name, func(t *testing.T) {
			// Behind three bytes, its beginning is not at the beginning of what is read at once, and later across its end.
			for _, before := range []int{0, 3, 61, 64*5 + 62} {
				s.want.At = int64(before)
				image := append(bytes.Repeat([]byte{0xff}, before), s.b...)
				if got := look(t, append(image, "behind it"...), 16, 64).Found; !slices.Equal(got, []finding{s.want}) {
					t.Errorf("behind %d bytes it finds %+v, want %+v", before, got, s.want)
				}
			}
			if got := look(t, flip(s.b, s.bad, 0x79), 16, 64).Found; len(got) > 0 && got[0].At == 0 {
				t.Errorf("damaged it is still %+v", got)
			}
			for _, n := range []int{len(s.b) / 4, 8} {
				look(t, s.b[:n], 16, 64)
			}
		})
	}
}

// What is known by its head, and is damaged or cut off further on, is said to be.
func TestDamaged(t *testing.T) {
	all := map[string][]byte{}
	for _, s := range samples(t) {
		all[s.name] = s.b
	}
	tree, small, front, volume := all["device tree"], all["small gzip"], all["ELF with its tables at the front"], all["volume"]
	blocks := flip(volume, 50, 1)
	le.PutUint32(blocks[56:], 2)
	le.PutUint32(blocks[60:], 0x10000)
	const tables = "program, 64 bits, x86_64, whose tables are damaged or not there"
	for _, c := range []struct {
		name string
		b    []byte
		want finding
	}{
		{"an archive", all["cpio"][:len(all["cpio"])-130], finding{Size: 234, Kind: "cpio", About: "damaged after 2 files"}},
		{"a tree", flip(tree, 0x44, 1), finding{Size: 512, Kind: "device tree", About: "damaged"}},
		{"a tree that is cut", tree[:300], finding{Size: 512, Past: true, Kind: "device tree"}},
		{"a small gzip", flip(small, len(small)-5, 1), finding{Kind: "gzip", About: "damaged"}},
		{"a gzip that is cut", small[:len(small)-9], finding{Past: true, Kind: "gzip"}},
		{"an ELF file", front[:0x2ff], finding{Size: 0x300, Past: true, Kind: "ELF", About: "program, 64 bits, x86_64"}},
		{"an ELF file without its tables", front[:200], finding{Kind: "ELF", About: tables}},
		{"a table past any end", flip(front, 47, 0x7f), finding{Kind: "ELF", About: tables}},
		{"the head of a volume", blocks,
			finding{Size: 0x20000, Past: true, Kind: "UEFI volume", About: "files, the checksum of its head is wrong"}},
		{"lz4", all["lz4"][:20], finding{Past: true, Kind: "lz4"}},
	} {
		if got := look(t, c.b, 16, 64).Found; !slices.Equal(got, []finding{c.want}) {
			t.Errorf("%s: it finds %+v, want %+v", c.name, got, c.want)
		}
	}
}

func noise(n int) []byte {
	b, x := make([]byte, n), uint32(1)
	for i := range b {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		b[i] = byte(x >> 11)
	}
	return b
}

func TestStretches(t *testing.T) {
	const block = 1024
	words := []byte(strings.Repeat("some words\n", 1000))
	image := slices.Concat(words[:3*block-100], bytes.Repeat([]byte{0xff}, 2*block+100+7), noise(4*block-7), make([]byte, block),
		bytes.Repeat([]byte{0x5a}, block), bytes.Repeat([]byte{1, 2, 3, 0}, block/4), noise(3))
	type want struct {
		at, size int64
		kind     string
	}
	var got []want
	all := look(t, image, block, 4096).Stretches
	for _, s := range all {
		got = append(got, want{s.At, s.Size, s.Kind})
	}
	if w := []want{{0, 3*block - 100, text}, {3*block - 100, 2*block + 107, erased}, {5*block + 7, 4*block - 7, dense},
		{9 * block, block, zero}, {10 * block, block, filled}, {11 * block, block + 3, data}}; !slices.Equal(got, w) {
		t.Errorf("it finds %v, want %v", got, w)
	}
	if t.Failed() {
		return
	}
	if e := all[5].Entropy; e < 1.99 || e > 2.01 { // four bytes, each as often
		t.Errorf("the entropy of the last is %v", e)
	}
	if *all[4].Fill != 0x5a || all[0].Fill != nil {
		t.Errorf("the bytes that fill are %v, %v", all[4].Fill, all[0].Fill)
	}
	// A block of something else within much that is alike tells nothing, but an empty one does.
	image = slices.Concat(noise(6*block), words[:block], noise(6*block), make([]byte, block), noise(block))
	if all := look(t, image, block, 4096).Stretches; len(all) != 3 || all[0].Size != 13*block || all[1].Kind != zero {
		t.Errorf("it finds %+v", all)
	}
	image = slices.Concat(make([]byte, block+block/2), bytes.Repeat([]byte{0xff}, block+block/2))
	const half = block + block/2
	if all := look(t, image, block, 4096).Stretches; len(all) != 2 || all[0].Size != half || all[1].Size != half {
		t.Errorf("of two fills it finds %+v", all)
	}
	if all := look(t, image[block:2*block], block, 4096).Stretches; len(all) != 1 || all[0].Kind != data {
		t.Errorf("of a block with two fills it finds %+v", all)
	}
}

func TestList(t *testing.T) {
	image := bytes.Repeat([]byte{0xff}, 0x8000)
	sum := samples(t)[2].b
	for i := range 6 {
		copy(image[0x2000+i*64:], sum)
	}
	copy(image[0x5000:], "Linux version 6.1.0 \x01")
	copy(image[0x7fc0:], sum)
	in := tooltest.File(t, image)
	want := `0x0          0x2000      erased
0x2000       0x180       data: entropy 2.0
0x2000       0x428         U-Boot image: a kernel
0x2040       0x428         U-Boot image: a kernel
0x2080       0x428         U-Boot image: a kernel
0x20c0                     U-Boot image: 3 more, the last at 0x2140
0x2180       0x2e80      erased
0x5000       0x15        data: entropy 3.9
0x5000       0x14          Linux version: 6.1.0 
0x5015       0x2fab      erased
0x7fc0       0x40        data: entropy 2.8
0x7fc0       0x428         U-Boot image: a kernel, past the end of the image
`
	if got := tooltest.OK(t, root(), "list", "--in", in); got != want {
		t.Errorf("it prints\n%s\nwant\n%s", got, want)
	}
	if got := tooltest.OK(t, root(), "list", "--all", "--in", in); strings.Count(got, "a kernel") != 7 {
		t.Errorf("with --all it prints\n%s", got)
	}
	var all surveyed
	if err := json.Unmarshal([]byte(tooltest.OK(t, root(), "list", "--json", "--in", in, "--at", "0x4ff0", "--size", "64")),
		&all); err != nil {
		t.Fatal(err)
	}
	if len(all.Found) != 1 || all.Found[0].At != 0x5000 || all.Stretches[0].At != 0x4ff0 || all.At != 0x4ff0 || all.Size != 64 {
		t.Errorf("a part has %+v", all)
	}
	tooltest.Fails(t, 1, root(), "list", "--in", tooltest.File(t, nil))
	tooltest.Fails(t, 1, root(), "list", "--in", in, "--at", "0x8001")
	tooltest.Fails(t, 2, root(), "list", "--in", in+".none")
}

func TestFind(t *testing.T) {
	in := tooltest.File(t, []byte("abcabcab-aaa---abcab"))
	for _, c := range []struct{ args, want string }{
		{"--text abcab", "abcab: 3\n0x0\n0x3\n0xf\n"},
		{"--text aa --hex 2d2d", "aa: 2\n0x9\n0xa\n2d2d: 2\n0xc\n0xd\n"},
		{"--text aa --text nothing", "aa: 2\n0x9\n0xa\nnothing: 0\n"},
		{"--text abcab --most 1", "abcab: 3\n0x0\nand 2 more\n"},
		{"--text abcab --at 1 --size 18", "abcab: 1\n0x3\n"},
		{"--hex 616263616261", ""},
		{"--text ABCAB", ""},
	} {
		args := append([]string{"find", "--in", in}, strings.Fields(c.args)...)
		if c.want == "" {
			tooltest.Fails(t, 1, root(), args...)
		} else if got := tooltest.OK(t, root(), args...); got != c.want {
			t.Errorf("%s prints %q, want %q", c.args, got, c.want)
		}
	}
	want := `[{"bytes":"6161","count":2,"at":[9]}]`
	var got bytes.Buffer
	out := tooltest.OK(t, root(), "find", "--in", in, "--text", "aa", "--most", "1", "--json")
	if err := json.Compact(&got, []byte(out)); err != nil || got.String() != want {
		t.Errorf("as JSON it prints %s, want %s", got.String(), want)
	}
	for _, args := range []string{"", "--hex 6", "--hex xy", "--text a --most -1"} {
		tooltest.Fails(t, 2, root(), append([]string{"find", "--in", in}, strings.Fields(args)...)...)
	}
}

// A dump of memory can be larger than 32 bits can count. The file has a hole, and takes no room.
func TestLarge(t *testing.T) {
	in := tooltest.File(t, nil)
	f, err := os.OpenFile(in, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	const at = 5<<30 - 7
	if _, err := f.WriteAt([]byte("Linux version 6.1.0"), at); err != nil {
		t.Fatal(err)
	}
	f.Close()
	got := tooltest.OK(t, root(), "find", "--in", in, "--text", "6.1.0", "--at", "0x100000000")
	if want := fmt.Sprintf("6.1.0: 1\n0x%x\n", at+14); got != want {
		t.Errorf("it prints %q, want %q", got, want)
	}
	got = tooltest.OK(t, root(), "list", "--in", in, "--at", "0x100000000")
	if want := fmt.Sprintf("0x%x  0x13          Linux version: 6.1.0\n", at); !strings.Contains(got, want) {
		t.Errorf("it prints\n%s", got)
	}
}

func FuzzSurvey(f *testing.F) {
	for _, s := range samples(f) {
		f.Add(s.b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) == 0 {
			return
		}
		all := look(t, b, 32, 0)
		at := int64(0)
		for _, s := range all.Stretches {
			if s.At != at || s.Size <= 0 || s.Entropy < 0 || s.Entropy > 8.001 {
				t.Fatalf("the stretches are %+v", all.Stretches)
			}
			at = s.end()
		}
		if at != int64(len(b)) {
			t.Fatalf("the stretches end at %d of %d", at, len(b))
		}
		if pieces := look(t, b, 32, 32); !slices.Equal(pieces.Found, all.Found) || len(pieces.Stretches) != len(all.Stretches) {
			t.Fatalf("read in pieces it is %+v, and at once %+v", pieces, all)
		}
		for _, s := range all.Found {
			if s.At < 0 || s.At >= int64(len(b)) || s.Size < 0 {
				t.Fatalf("it finds %+v", s)
			}
		}
	})
}

func TestInterrupted(t *testing.T) {
	in := tooltest.File(t, slices.Concat(treeOf(t), archived(t)))
	tooltest.Interrupted(t, root, filepath.Dir(in), "list", "--in", in)
	tooltest.Interrupted(t, root, filepath.Dir(in), "find", "--text", "a", "--in", in)
}
