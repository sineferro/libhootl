// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/ulikunitz/xz/lzma"

	"github.com/sineferro/libhootl/tools/internal/scan"
	"github.com/sineferro/libhootl/tools/internal/tooltest"
)

const (
	idA = "11111111-2222-3333-4455-66778899aabb"
	idB = "aaaaaaaa-2222-3333-4455-66778899aabb"
)

func pad(b []byte, to int, with byte) []byte {
	for len(b)%to != 0 {
		b = append(b, with)
	}
	return b
}

// makeVolume makes a volume of that size, as the PI specification says, with 0xff where it is empty.
func makeVolume(size int, files ...[]byte) []byte {
	b := make([]byte, 72)
	copy(b[16:], files2[:])
	le.PutUint64(b[32:], uint64(size))
	copy(b[40:], "_FVH")
	le.PutUint32(b[44:], 0x800)
	le.PutUint16(b[48:], 72)
	b[55] = 2
	le.PutUint32(b[56:], uint32(size/64))
	le.PutUint32(b[60:], 64)
	sum := uint16(0)
	for i := 0; i < 72; i += 2 {
		sum -= le.Uint16(b[i:])
	}
	le.PutUint16(b[50:], sum)
	for _, f := range files {
		b = append(pad(b, 8, 0xff), f...)
	}
	return append(b, bytes.Repeat([]byte{0xff}, size-len(b))...)
}

func makeFile(id string, kind byte, data []byte) []byte {
	g := mustGUID(id)
	n := 24 + len(data)
	b := slices.Concat(g[:], []byte{0, 0xaa, kind, 0, byte(n), byte(n >> 8), byte(n >> 16), 0})
	sum := byte(0)
	for i, c := range b {
		if i != 17 { // the checksum of the data
			sum += c
		}
	}
	b[16], b[23] = -sum, 0xf8
	return append(b, data...)
}

func makeSection(kind byte, body []byte) []byte {
	n := len(body) + 4
	return append([]byte{byte(n), byte(n >> 8), byte(n >> 16), kind}, body...)
}

func text(s string) []byte {
	b, _ := binary.Append(nil, le, append(utf16.Encode([]rune(s)), 0))
	return b
}

func packed(t testing.TB, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	z, err := lzma.WriterConfig{SizeInHeader: true, Size: int64(len(b))}.NewWriter(&out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := z.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return makeSection(2, append(append(byLZMA[:len(byLZMA):len(byLZMA)], 24, 0, 1, 0), out.Bytes()...))
}

// driver has a name, a version and a program that is none.
func driver(id, name string) []byte {
	return makeFile(id, 7, slices.Concat(pad(makeSection(0x10, []byte("MZ-"+name)), 4, 0),
		pad(makeSection(0x15, text(name)), 4, 0),
		makeSection(0x14, append([]byte{1, 0}, text("1.2")...))))
}

func bios(t testing.TB) []byte {
	inner := makeVolume(1024, driver(idB, "Inner"))
	return slices.Concat(bytes.Repeat([]byte{0xff}, 99),
		makeVolume(2048, driver(idA, "First"), makeFile(idA, 1, []byte("raw")), makeFile(idB, 11, makeSection(0x17, inner))),
		makeVolume(1024, makeFile(idA, 11, packed(t, makeSection(0x17, inner)))), []byte("the end"))
}

func TestList(t *testing.T) {
	in := tooltest.File(t, bios(t))
	want := `0x63        0x800      volume, 8c8ce578-8a3d-4f1c-9935-896185c32dd3, 0x330 free
0xab        0x42         driver, 11111111-2222-3333-4455-66778899aabb, First, version 1.2
0xf3        0x1b         raw, 11111111-2222-3333-4455-66778899aabb
0x113       0x41c        volume image, aaaaaaaa-2222-3333-4455-66778899aabb
0x12f       0x400          volume, 8c8ce578-8a3d-4f1c-9935-896185c32dd3, 0x370 free
0x177       0x42             driver, aaaaaaaa-2222-3333-4455-66778899aabb, Inner, version 1.2
0x863       0x400      volume, 8c8ce578-8a3d-4f1c-9935-896185c32dd3, 0x300 free
`
	got := tooltest.OK(t, root(), "list", "--in", in)
	if !strings.HasPrefix(got, want) {
		t.Errorf("it prints\n%s\nwant\n%s", got, want)
	}
	want = `-           0x400          volume, 8c8ce578-8a3d-4f1c-9935-896185c32dd3, unpacked with LZMA, 0x370 free
-           0x42             driver, aaaaaaaa-2222-3333-4455-66778899aabb, Inner, version 1.2
`
	if !strings.HasSuffix(got, want) || strings.Contains(got, "!") {
		t.Errorf("it prints\n%s\nwant at its end\n%s", got, want)
	}
	got = tooltest.OK(t, root(), "list", "--json", "--in", in, "--at", "0x80")
	if !strings.HasPrefix(got, "[\n  {\n    \"at\": 303,") { // 0x12f, as the volume around it has begun before
		t.Errorf("from 0x80 on it prints\n%.200s", got)
	}
	tooltest.Fails(t, 1, root(), "list", "--in", in, "--at", "0x864")
}

// notes returns all that is said of damage, and how many files are listed.
func notes(t testing.TB, b []byte) (all string, files int) {
	t.Helper()
	found, err := volumes(&scan.Area{R: bytes.NewReader(b), Size: int64(len(b))})
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range flat(found) {
		all += strings.Join(append(i.Notes, ""), "\n")
		if !strings.HasPrefix(i.Kind, "volume") || i.Kind == "volume image" {
			files++
		}
	}
	return all, files
}

func TestDamage(t *testing.T) {
	files := [][]byte{driver(idA, "A"), driver(idB, "B"), driver(idA, "C")}
	whole := makeVolume(1024, files...)
	at := 72 + align(len(files[0]), 8) // of the second file
	change := func(at int, v ...byte) []byte { return slices.Concat(whole[:at], v, whole[at+len(v):]) }
	summed := makeFile(idA, 1, []byte{1, 2, 3})
	summed[19], summed[16], summed[17] = 0x40, summed[16]-0x40, 0xfa
	wrong := bytes.Clone(summed)
	wrong[17]--
	unknown := func(id string, attributes byte) []byte {
		g := mustGUID(id)
		return makeFile(idA, 7, makeSection(2, append(g[:], 24, 0, attributes, 0, 4, 0, 0, 0x19)))
	}
	lz := packed(t, []byte("some text that is packed"))
	lz[4+20+20] ^= 0xff
	huge := packed(t, []byte("some text that is packed"))
	le.PutUint64(huge[4+20+5:], 1<<40)
	for _, c := range []struct {
		name  string
		b     []byte
		notes string
		files int
	}{
		{"whole", whole, "", 3},
		{"a GUID in the head of a file", change(at, 0), "it is damaged from 0x80 to 0xb8 in it\n", 2},
		{"the size of a file", change(at+20, 0xff, 0xff), "it is damaged from 0x80 to 0xb8 in it\n", 2},
		{"the last file", change(at+64, 0), "it is damaged from 0xb8 in it up to its end\n", 2},
		{"a deleted file", change(at+23, 0xe8), "it is deleted\n", 3},
		{"a section", change(at+24, 2), "its section at 0x0 is damaged\n", 3},
		{"the checksum of the volume", change(50, 0), "the checksum of its head is wrong\n", 3},
		{"cut", whole[:at+20], "only 0x94 bytes of it were read\n", 1},
		{"something behind the last file", change(1000, 0), "behind the last file, at 0xf0 in it, there is something else\n", 3},
		{"data with a checksum", makeVolume(256, summed), "", 1},
		{"data with a wrong checksum", makeVolume(256, wrong), "the checksum of its data is wrong\n", 1},
		{"packed in a known way", makeVolume(256, unknown("a31280ad-481e-41b6-95e8-127f4c984779", 1)),
			"a section of it is packed with the compression of UEFI, which is not read\n", 1},
		{"packed in an unknown way", makeVolume(256, unknown(idB, 1)),
			"a section of it is of the kind " + idB + ", which is not read\n", 1},
		{"with a checksum only", makeVolume(256, unknown(idB, 0)), "", 1},
		{"packed by the standard", makeVolume(256, makeFile(idA, 7, makeSection(1, []byte{9, 0, 0, 0, 1}))),
			"a section of it is packed with the compression of UEFI, which is not read\n", 1},
		{"LZMA with damage", makeVolume(256, makeFile(idA, 11, lz)), "a section of it cannot be unpacked: ", 1},
		{"LZMA of a huge size", makeVolume(256, makeFile(idA, 11, huge)),
			"a section of it cannot be unpacked: too much would come out of it\n", 1},
	} {
		if got, n := notes(t, c.b); !strings.HasPrefix(got, c.notes) || (c.notes == "") != (got == "") || n != c.files {
			t.Errorf("%s: %d files, and it says %q, want %d and %q", c.name, n, got, c.files, c.notes)
		}
	}
	for name, b := range map[string][]byte{"another signature": change(40, 'x'), "no size that fits": change(32, 1),
		"a short head": change(48, 8)} {
		if got, err := volumes(&scan.Area{R: bytes.NewReader(b), Size: int64(len(b))}); err != nil || len(got) > 0 {
			t.Errorf("%s: it is still a volume, %v", name, err)
		}
	}
}

// What is packed within what is packed ends somewhere.
func TestDepth(t *testing.T) {
	b := makeSection(0x19, nil)
	for range 100 {
		b = makeSection(3, b)
	}
	if got, _ := notes(t, makeVolume(1024, makeFile(idA, 7, b))); !strings.HasPrefix(got, "it has too much within one another") {
		t.Errorf("it says %q", got)
	}
}

func TestExtract(t *testing.T) {
	in := tooltest.File(t, bios(t))
	for i, c := range []struct {
		args string
		want []byte
	}{
		{"First --section pe32", []byte("MZ-First")},
		{"Inner --nth 2 --section pe32", []byte("MZ-Inner")},
		{idA + " --nth 1", driver(idA, "First")},
		{strings.ToUpper(idA) + " --nth 2", makeFile(idA, 1, []byte("raw"))},
		{"Inner", nil},
		{"Inner --nth 3", nil},
		{"Other", nil},
		{"First --section te", nil},
		{files2.String(), nil}, // a volume
	} {
		out := in + "." + string(rune('a'+i))
		args := append(append([]string{"extract"}, strings.Fields(c.args)...), "--in", in, "--out", out)
		if c.want == nil {
			tooltest.Fails(t, 1, root(), args...)
			tooltest.NotThere(t, out)
			continue
		}
		tooltest.OK(t, root(), args...)
		if got := tooltest.Read(t, out); !bytes.Equal(got, c.want) {
			t.Errorf("%s gives %q, want %q", c.args, got, c.want)
		}
	}
	tooltest.Fails(t, 2, root(), "extract", "First", "--in", in)
	tooltest.Fails(t, 2, root(), "extract", "First", "--in", in, "--out", in)
	tooltest.Fails(t, 2, root(), "extract", "First", "--in", in, "--out", in+".x", "--nth", "-1")
}

// makeDescriptor makes a descriptor with a BIOS and an ME region.
func makeDescriptor(clock uint32, rights ...uint32) []byte {
	b := bytes.Repeat([]byte{0xff}, descriptorSize)
	for at, v := range map[int]uint32{16: 0x0ff0a55a, 20: 0x04040003, 24: 0x00000208, 0x30: clock << 17,
		0x40: 0, 0x44: 0x000f0008, 0x48: 0x00070001, 0x4c: 0x00007fff, 0x50: 0x00007fff} {
		le.PutUint32(b[at:], v)
	}
	for i, v := range rights {
		le.PutUint32(b[0x80+4*i:], v)
	}
	return b
}

func TestRegions(t *testing.T) {
	const where = `0x0          0x1000      descriptor
0x8000       0x8000      BIOS
0x1000       0x7000      ME
`
	newer := makeDescriptor(6, 0x00200300, 0x00400d00)
	for _, c := range []struct {
		name string
		b    []byte
		want string
	}{
		{"newer", newer, where + "BIOS reads descriptor, BIOS\nBIOS writes BIOS\nME reads descriptor, ME\nME writes ME\n"},
		{"older", makeDescriptor(0, 0x020b0000, 0x040d0000),
			where + "BIOS reads descriptor, BIOS\nBIOS writes BIOS\nME reads descriptor, ME\nME writes ME\n"},
	} {
		in := tooltest.File(t, slices.Concat([]byte("before"), c.b, make([]byte, 0xf000)))
		if got := tooltest.OK(t, root(), "regions", "--in", in, "--at", "6"); got != c.want {
			t.Errorf("%s: it prints\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
	short := tooltest.File(t, slices.Concat(newer, make([]byte, 0xefff)))
	if got := tooltest.OK(t, root(), "regions", "--in", short); strings.Count(got, "BIOS, past the end of the image\n") != 1 ||
		strings.Count(got, "past") != 1 {
		t.Errorf("of an image that was cut it prints\n%s", got)
	}
	var d descriptor
	if err := json.Unmarshal([]byte(tooltest.OK(t, root(), "regions", "--json", "--in", short)), &d); err != nil ||
		d.Regions[1] != (flashRegion{1, "BIOS", 0x8000, 0x8000, true}) || !slices.Equal(d.Masters[1].Read, []int{0, 2, 3}) {
		t.Errorf("as JSON it has %+v, %v", d, err)
	}
	more := bytes.Clone(newer)
	le.PutUint32(more[0x40+4*6:], 0x00080008)
	le.PutUint32(more[0x40+4*13:], 0x00090009)
	got := tooltest.OK(t, root(), "regions", "--in", tooltest.File(t, slices.Concat(more, make([]byte, 0xf000))))
	if !strings.Contains(got, "\n0x8000       0x1000      secondary BIOS\n0x9000       0x1000      region 13\n") {
		t.Errorf("with other regions it prints\n%s", got)
	}
	damaged := bytes.Clone(newer)
	damaged[22] = 0xff
	for _, b := range [][]byte{damaged, newer[:4095], make([]byte, 5000)} {
		tooltest.Fails(t, 1, root(), "regions", "--in", tooltest.File(t, b))
	}
}

// makeStore makes a store as the open implementation of UEFI does, with variables of a state and a name.
func makeStore(signed bool, vars ...func(signed bool) []byte) []byte {
	b := bytes.Clone(plainStore[:])
	if signed {
		b = bytes.Clone(signedStore[:])
	}
	b = append(b, 0, 2, 0, 0, 0x5a, 0xfe, 0, 0, 0, 0, 0, 0)
	for _, v := range vars {
		b = append(pad(b, 4, 0xff), v(signed)...)
	}
	return append(b, bytes.Repeat([]byte{0xff}, 512-len(b))...)
}

func oneVar(state byte, name, value string) func(bool) []byte {
	return func(signed bool) []byte {
		id, n := mustGUID(idA), text(name)
		b := []byte{0xaa, 0x55, state, 0, 7, 0, 0, 0}
		if signed {
			b = append(b, make([]byte, 28)...) // a count, a time and the index of a key
		}
		b = append(b, byte(len(n)), 0, 0, 0, byte(len(value)), 0, 0, 0)
		return slices.Concat(b, id[:], n, []byte(value))
	}
}

func entryNVAR(flags byte, next int, body ...[]byte) []byte {
	all := slices.Concat(body...)
	n := len(all) + 10
	return append([]byte{'N', 'V', 'A', 'R', byte(n), byte(n >> 8), byte(next), byte(next >> 8), byte(next >> 16), flags}, all...)
}

func makeNVAR() []byte {
	a, b := mustGUID(idA), mustGUID(idB)
	const last = 0xffffff
	first := entryNVAR(0x82, 0, []byte{1}, []byte("Boot\x00old")) // its newer value is behind the next one
	second := entryNVAR(0x84, last, b[:], text("Wide"), []byte("w"))
	first[6] = byte(len(first) + len(second))
	return slices.Concat(first, second, entryNVAR(0x88, last, []byte("new")),
		entryNVAR(0x02, last, []byte{0}, []byte("Gone\x00x")),
		entryNVAR(0x92, last, []byte{0}, []byte("More\x00m"), []byte{9, 9, 9, 5, 0}),
		bytes.Repeat([]byte{0xff}, 64), a[:], b[:])
}

func TestVariables(t *testing.T) {
	vars := []func(bool) []byte{oneVar(0x3f, "Lang", "eng"), oneVar(0x3c, "Old", "1"), oneVar(0x3e, "Next", "")}
	nvar := makeVolume(512, makeFile(nvarFile.String(), 1, makeNVAR()))
	image := slices.Concat([]byte("junk!"), makeStore(false, vars...), makeStore(true, vars...), nvar)
	in := tooltest.File(t, image)
	const standard = idA + " 0x07      3 Lang\n" + idA + " 0x07      0 Next\n"
	want := "store at 0x5, 0x200 bytes, UEFI\n" + standard + "store at 0x205, 0x200 bytes, UEFI, authenticated\n" + standard +
		"store at 0x465, 0xcc bytes, NVAR\n" +
		idA + " 0x82      3 Boot\n" + idB + " 0x84      1 Wide\n" + idB + " 0x92      1 More\n"
	if got := tooltest.OK(t, root(), "variables", "--in", in); got != want {
		t.Errorf("it prints\n%s\nwant\n%s", got, want)
	}
	got := tooltest.OK(t, root(), "variables", "--in", in, "--all", "--at", "0x205")
	if strings.Count(got, "Old (deleted)\n") != 1 || strings.Count(got, "Gone (deleted)\n") != 1 ||
		!strings.Contains(got, " 0x205,") {
		t.Errorf("with those that were deleted it prints\n%s", got)
	}
	var all []struct {
		Variables []struct{ Name, GUID, Value string }
	}
	if err := json.Unmarshal([]byte(tooltest.OK(t, root(), "variables", "--in", in, "--json")), &all); err != nil {
		t.Fatal(err)
	}
	if v := all[0].Variables[0]; v.Name != "Lang" || v.GUID != idA || v.Value != "656e67" {
		t.Errorf("as JSON it has %+v", v)
	}
	if v := all[2].Variables[0]; v.Name != "Boot" || v.Value != "6e6577" { // the newer value
		t.Errorf("as JSON it has %+v", v)
	}
	tooltest.Fails(t, 1, root(), "variables", "--in", tooltest.File(t, make([]byte, 100)))
}

func TestDamagedVariables(t *testing.T) {
	whole := makeStore(false, oneVar(0x3f, "A", "1"), oneVar(0x3f, "B", "2"))
	second := 28 + 40 // a head of 32, a name of 4 and a value of 1, up to a multiple of 4
	large := bytes.Clone(whole)
	large[second+13] = 0xff
	name := bytes.Clone(whole)
	name[28+32+2] = 1
	begun := bytes.Clone(whole)
	copy(begun[28:], "\xaa\x55\x7f\xff\xff\xff\xff\xff\xff\xff\xff\xff")
	copy(begun[28+32:], whole[second:second+37])
	copy(begun[28+32+37:], whole[second+37:])
	three := makeStore(false, oneVar(0x3f, "A", "1"), oneVar(0x3f, "B", "2"), oneVar(0x3f, "C", "3"))
	mark, last, size, both := bytes.Clone(three), bytes.Clone(three), bytes.Clone(three), bytes.Clone(three)
	mark[second], last[second+40], size[second+12] = 0, 0, 5
	both[second], both[second+40+32+2] = 0, 1
	unmarked, ending := makeNVAR(), makeNVAR()
	unmarked[int(unmarked[4])] = 0
	ending[bytes.Index(ending, []byte("More"))-11] = 0
	links := makeNVAR()
	links[6]++
	chain := makeNVAR()
	chain[4] = 0xff
	in := func(b []byte) []byte { return makeVolume(512, makeFile(nvarFile.String(), 1, b)) }
	lost := func(from, to int) string {
		return fmt.Sprintf("there is no variable from 0x%x to 0x%x in it: that is damaged, or the one before it has a wrong size",
			from, to)
	}
	for _, c := range []struct {
		name  string
		b     []byte
		note  string
		count int
	}{
		{"whole", whole, "", 2},
		{"a value past the end", large, lost(second, second+37), 1},
		{"a name without an end", name, "a variable of it has a damaged name", 2},
		{"a head that was only begun", begun, "", 1},
		{"cut", whole[:200], "it goes past the end of the image", 2},
		{"a lost mark", mark, lost(second, second+40), 2},
		{"a lost mark of the last", last, lost(second+40, second+40+37), 2},
		{"a wrong size that fits", size, lost(second+44, second+40+37), 2},
		{"damage up to one with a damaged name", both, lost(second, second+40+37), 1},
		{"a link to nothing", in(links), "the newer value of Boot is not there, and this is an older one", 4},
		{"an entry past the end", in(chain), lost(0, 19), 3},
		{"an entry without a mark", in(unmarked), lost(19, 56), 3},
		{"a last entry without a mark", in(ending), lost(86, 172), 3},
	} {
		all, err := stores(&scan.Area{R: bytes.NewReader(c.b), Size: int64(len(c.b))})
		if err != nil || len(all) != 1 {
			t.Fatalf("%s: %d stores, %v", c.name, len(all), err)
		}
		if s := all[0]; strings.Join(s.Notes, "; ") != c.note || len(s.Variables) != c.count {
			t.Errorf("%s: it has %d and says %q, want %d and %q", c.name, len(s.Variables), s.Notes, c.count, c.note)
		}
	}
}

// A change that was cut short leaves the old variable and the new one.
func TestReplacedVariables(t *testing.T) {
	for name, c := range map[string]struct {
		second func(bool) []byte
		want   string
	}{
		"by one that is written": {oneVar(0x3f, "A", "new"), "Atrue Afalse"},
		"by one that is not":     {oneVar(0x7f, "A", "new"), "Afalse Atrue"},
		"by nothing":             {oneVar(0x3f, "B", "new"), "Afalse Bfalse"},
	} {
		for _, order := range []int{1, -1} {
			vars := []func(bool) []byte{oneVar(0x3e, "A", "old"), c.second}
			if order < 0 {
				slices.Reverse(vars)
			}
			b := makeStore(false, vars...)
			all, err := stores(&scan.Area{R: bytes.NewReader(b), Size: int64(len(b))})
			if err != nil || len(all) != 1 {
				t.Fatal(len(all), err)
			}
			var got []string
			for _, v := range all[0].Variables {
				got = append(got, fmt.Sprint(v.Name, v.Deleted))
			}
			if order < 0 {
				slices.Reverse(got)
			}
			if strings.Join(got, " ") != c.want {
				t.Errorf("%s: it has %v, want %s", name, got, c.want)
			}
		}
	}
}

func FuzzImage(f *testing.F) {
	f.Add(bios(f))
	f.Add(makeDescriptor(6, 0x00200300))
	f.Add(makeStore(false, oneVar(0x3f, "A", "1"), oneVar(0x3f, "B", "2")))
	f.Add(makeStore(true, oneVar(0x3f, "A", "1")))
	f.Add(makeVolume(512, makeFile(nvarFile.String(), 1, makeNVAR())))
	f.Fuzz(func(t *testing.T, b []byte) {
		a := &scan.Area{R: bytes.NewReader(b), Size: int64(len(b))}
		all, err := volumes(a)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range flat(all) {
			if i.At != nil && (*i.At < 0 || *i.At+int64(len(i.b)) > int64(len(b)) || !bytes.Equal(b[*i.At:][:len(i.b)], i.b)) {
				t.Fatalf("%+v is not at its place", i)
			}
		}
		if _, err := stores(a); err != nil {
			t.Fatal(err)
		}
		_, _ = parseDescriptor(b, int64(len(b)))
	})
}

func TestInterrupted(t *testing.T) {
	in := tooltest.File(t, bios(t))
	tooltest.Interrupted(t, root, filepath.Dir(in), "list", "--in", in)
	tooltest.Interrupted(t, root, filepath.Dir(in), "extract", "First", "--in", in, "--out", in+".first")
	in = tooltest.File(t, slices.Concat(makeDescriptor(0), make([]byte, 0xf000)))
	tooltest.Interrupted(t, root, filepath.Dir(in), "regions", "--in", in)
}

// Files and sections of 16 MiB and more have another head.
func TestLarge(t *testing.T) {
	body := bytes.Repeat([]byte("large"), 17<<20/5)
	section := slices.Concat([]byte{0xff, 0xff, 0xff, 0x19}, le.AppendUint32(nil, uint32(len(body)+8)), body)
	f := makeFile(idA, 7, nil)
	f[19] = 1
	f = append(le.AppendUint64(f, uint64(len(section)+32)), section...)
	f[16], f[17], f[23] = 0, 0, 0
	sum := byte(0)
	for _, c := range f[:32] {
		sum += c
	}
	f[16], f[23] = -sum, 0xf8
	in := tooltest.File(t, makeVolume(18<<20, f, driver(idB, "Behind")))
	out := in + ".raw"
	tooltest.OK(t, root(), "extract", idA, "--section", "raw", "--in", in, "--out", out)
	if !bytes.Equal(tooltest.Read(t, out), body) {
		t.Error("it is another section")
	}
	if got := tooltest.OK(t, root(), "list", "--in", in); !strings.Contains(got, "Behind") || strings.Contains(got, "!") {
		t.Errorf("it prints\n%s", got)
	}
}

// What is not read any more is not left out in silence.
func TestTooMany(t *testing.T) {
	b := bytes.Repeat(makeVolume(72), maxVolumes+2)
	if got, _ := notes(t, b); got != "there are more volumes behind it, which were not read\n" {
		t.Errorf("of volumes it says %q", got)
	}
	b = bytes.Repeat(makeStore(false), maxStores+2)
	all, err := stores(&scan.Area{R: bytes.NewReader(b), Size: int64(len(b))})
	if err != nil || len(all) != maxStores {
		t.Fatalf("it has %d stores, %v", len(all), err)
	}
	if got := strings.Join(all[maxStores-1].Notes, "; "); got != "there are more stores, which were not read" {
		t.Errorf("of stores it says %q", got)
	}
}

func TestUnpackLimit(t *testing.T) {
	r := &reader{area: &scan.Area{}, left: 9}
	b := packed(t, []byte("some"))[24:]
	for i, want := range []string{"some", "some", ""} {
		if got, err := r.unpack(b); string(got) != want || (err != nil) != (want == "") {
			t.Errorf("the %d. time it gave %q, %v", i+1, got, err)
		}
	}
}

// What is packed can be large, and is unpacked in memory.
func TestUnpackEndsAtASignal(t *testing.T) {
	ctx, end := context.WithCancel(t.Context())
	r := &reader{area: &scan.Area{Context: ctx}, left: 100}
	b := packed(t, []byte("some"))[24:] // behind the head of the section
	if got, err := r.unpack(b); string(got) != "some" || err != nil {
		t.Errorf("it gave %q, %v", got, err)
	}
	end()
	if _, err := r.unpack(b); !errors.Is(err, context.Canceled) {
		t.Errorf("after the signal it gave %v", err)
	}
}
