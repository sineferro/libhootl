// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/encoding/cpio"
	"github.com/sineferro/libhootl/tools/internal/tooltest"
)

type entry struct {
	cpio.Entry
	data string
}

func dir(name string) entry {
	return entry{cpio.Entry{Name: name, Mode: cpio.TypeDir | 0o755, Links: 1}, ""}
}
func text(name, s string) entry {
	return entry{cpio.Entry{Name: name, Mode: cpio.TypeFile | 0o644, Links: 1}, s}
}
func link(name, to string) entry {
	return entry{cpio.Entry{Name: name, Mode: cpio.TypeLink | 0o777, Links: 1}, to}
}

// archive makes an archive, compressed or not.
func archive(t testing.TB, compression string, entries ...entry) []byte {
	t.Helper()
	var b bytes.Buffer
	z, err := compress(&b, compression)
	if err != nil {
		t.Fatal(err)
	}
	a := cpio.NewWriter(z, 0)
	for _, e := range entries {
		e.Size = int64(len(e.data))
		if err := a.Entry(e.Entry); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(a, e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(a.Close(), z.Close()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

var all = []string{none, withGzip, withZstd, withXZ}

// tree makes a directory to build from.
func tree(t *testing.T) string {
	t.Helper()
	at := t.TempDir()
	if err := errors.Join(
		os.MkdirAll(filepath.Join(at, "etc"), 0o755),
		os.WriteFile(filepath.Join(at, "init"), []byte("#!/bin/sh\n"), 0o600),
		os.Chmod(filepath.Join(at, "init"), 0o755|os.ModeSetuid),
		os.WriteFile(filepath.Join(at, "etc", "a\nb"), bytes.Repeat([]byte("text "), 1000), 0o600),
		os.Symlink("init", filepath.Join(at, "linuxrc")),
	); err != nil {
		t.Fatal(err)
	}
	return at
}

const treeListed = `drwxr-xr-x 0:0        0 etc
-rw------- 0:0     5000 "etc/a\nb"
-rwsr-xr-x 0:0       10 init
lrwxrwxrwx 0:0        4 linuxrc -> init
`

func TestBuild(t *testing.T) {
	from := tree(t)
	for _, compression := range all {
		t.Run(compression, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "initrd")
			for _, one := range []string{out, out + "2"} {
				tooltest.OK(t, root(), "build", "--from", from, "--compress", compression, "--out", one)
			}
			b := tooltest.Read(t, out)
			if !bytes.Equal(b, tooltest.Read(t, out+"2")) {
				t.Error("the same directory gave other bytes")
			}
			got := tooltest.OK(t, root(), "list", "--in", out)
			says := compression
			switch compression {
			case withXZ:
				says = "xz with crc32"
			case withZstd:
				says = "zstd with xxh64"
			}
			head, rest, _ := strings.Cut(got, "\n")
			if !strings.HasPrefix(head, "part 0 at 0x0, ") || !strings.HasSuffix(head, "compression "+says) ||
				rest != treeListed {
				t.Errorf("it has %s", got)
			}
			tooltest.OK(t, root(), "extract", "--in", out, "--out", out+".d")
			if to, err := os.Readlink(out + ".d/linuxrc"); err != nil || to != "init" ||
				string(tooltest.Read(t, out+".d/init")) != "#!/bin/sh\n" || len(tooltest.Read(t, out+".d/etc/a\nb")) != 5000 {
				t.Errorf("it unpacked something else, or %v", err)
			}
		})
	}
	// A kernel checks nothing but CRC32, which is 1 in the flags of a stream.
	if b := archive(t, withXZ, text("a", "")); !bytes.Equal(b[6:8], []byte{0, 1}) {
		t.Errorf("the flags of the stream are %x", b[6:8])
	}
}

func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

// Each part ends where the next begins, whatever is compressed how.
func TestParts(t *testing.T) {
	for _, first := range all {
		for _, second := range all {
			t.Run(first+", "+second, func(t *testing.T) {
				a, b := archive(t, first, dir("d"), text("d/a", "1")), archive(t, second, text("d/a", "22"), link("l", "d"))
				a = append(a, make([]byte, 4+-len(a)&3)...)
				var names []string
				image := join(a, b, make([]byte, 5))
				parts, err := walk(bytes.NewReader(image), int64(len(image)), func(at place, e *cpio.Entry, _ io.Reader) error {
					names = append(names, string(rune('0'+at.part))+e.Name)
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				if first == none && second == none {
					if len(parts) != 1 || parts[0].Size != int64(len(image)) || strings.Join(names, " ") != "0d 0d/a 0d/a 0l" {
						t.Errorf("it found %v, %v", parts, names)
					}
					return
				}
				if len(parts) != 2 || strings.Join(names, " ") != "0d 0d/a 1d/a 1l" || parts[0].At != 0 ||
					parts[1].Compression != second {
					t.Fatalf("it found %v, %v", parts, names)
				}
				if second != none && (parts[1].At != int64(len(a)) || parts[1].Size != int64(len(b))) {
					t.Errorf("the second is %v, want %d bytes at %d", parts[1], len(b), len(a))
				}
			})
		}
	}
}

// What the programs of the system write is read too.
func TestSystem(t *testing.T) {
	plain := archive(t, none, text("a", strings.Repeat("some text ", 100000)))
	for _, c := range []struct {
		compression string
		command     []string
	}{
		{withGzip, []string{"gzip", "-c"}},
		{withXZ, []string{"xz", "-c", "--check=crc32"}}, {withXZ, []string{"xz", "-c", "-T2", "--block-size=4096"}},
		{withZstd, []string{"zstd", "-c"}}, {withZstd, []string{"zstd", "-c", "--no-check", "-19"}},
	} {
		if _, err := exec.LookPath(c.command[0]); err != nil {
			t.Logf("there is no %s here", c.command[0])
			continue
		}
		cmd := exec.CommandContext(t.Context(), c.command[0], c.command[1:]...)
		cmd.Stdin = bytes.NewReader(plain)
		packed, err := cmd.Output()
		if err != nil {
			t.Fatal(c.command, err)
		}
		pad := make([]byte, -len(packed)&3)
		image := join(packed, pad, packed, pad, plain)
		n := 0
		parts, err := walk(bytes.NewReader(image), int64(len(image)), func(_ place, _ *cpio.Entry, data io.Reader) error {
			b, err := io.ReadAll(data)
			n += len(b)
			return err
		})
		// Without zero bytes between them, two frames of zstd are one part.
		if err != nil || len(parts) != 3 && c.compression != withZstd || n != 3*1000000 || parts[0].Compression != c.compression {
			t.Errorf("%v: %v, %d bytes, %v", c.command, parts, n, err)
		}
	}
}

func TestListsJSON(t *testing.T) {
	console := entry{Entry: cpio.Entry{Name: "console", Mode: cpio.TypeChar | 0o600, Links: 1,
		Special: cpio.Device{Major: 5, Minor: 1}}}
	in := tooltest.File(t, archive(t, none, console, link("l", "<a>")))
	want := `{
  "parts": [
    {
      "at": 0,
      "size": 360,
      "compression": "none"
    }
  ],
  "entries": [
    {
      "part": 0,
      "name": "console",
      "mode": "crw-------",
      "uid": 0,
      "gid": 0,
      "size": 0,
      "device": [
        5,
        1
      ]
    },
    {
      "part": 0,
      "name": "l",
      "mode": "lrwxrwxrwx",
      "uid": 0,
      "gid": 0,
      "size": 3,
      "target": "<a>"
    }
  ]
}
`
	if got := tooltest.OK(t, root(), "list", "--json", "--in", in); got != want {
		t.Errorf("it printed %s", got)
	}
}

func TestExtract(t *testing.T) {
	one, two, three := text("one", ""), text("two", ""), text("three", "all")
	for _, e := range []*entry{&one, &two, &three} {
		e.Inode, e.Links, e.Mode = 7, 3, cpio.TypeFile|0o444
	}
	other := text("other", "alone") // the same number, in another archive
	other.Inode, other.Links = 7, 2
	console := entry{cpio.Entry{Name: "console", Mode: cpio.TypeChar, Links: 1}, ""}
	first := archive(t, none, dir("."), one, two, three, text("a", "old"), console)
	in := tooltest.File(t, join(first, archive(t, withGzip, text("a", "new"), other)))
	out := in + ".d"
	tooltest.OK(t, root(), "extract", "--in", in, "--out", out)
	for name, want := range map[string]string{"one": "all", "two": "all", "three": "all", "a": "new", "other": "alone"} {
		if got := string(tooltest.Read(t, filepath.Join(out, name))); got != want {
			t.Errorf("%s has %q, want %q", name, got, want)
		}
	}
	tooltest.NotThere(t, filepath.Join(out, "console"))
	tooltest.Fails(t, 2, root(), "extract", "--in", in, "--out", out) // it is there
	bad := tooltest.File(t, archive(t, withGzip, text("a", ""), text("../b", "")))
	tooltest.Fails(t, 1, root(), "extract", "--in", bad, "--out", bad+".d")
	tooltest.NotThere(t, bad+".d")
	tooltest.NotThere(t, filepath.Join(filepath.Dir(bad), "b"))
}

// The numbers of files begin anew in each archive, also in one behind another in the same part.
func TestExtractsEachArchiveByItself(t *testing.T) {
	names := func(one, two, data string) []entry {
		a, b := text(one, ""), text(two, data)
		for _, e := range []*entry{&a, &b} {
			e.Inode, e.Links = 1, 2
		}
		return []entry{a, b}
	}
	both := join(archive(t, none, names("a", "b", "first")...), archive(t, none, names("c", "d", "second")...))
	in := tooltest.File(t, both)
	tooltest.OK(t, root(), "extract", "--in", in, "--out", in+".d")
	for name, want := range map[string]string{"a": "first", "b": "first", "c": "second", "d": "second"} {
		if got := string(tooltest.Read(t, filepath.Join(in+".d", name))); got != want {
			t.Errorf("%s has %q, want %q", name, got, want)
		}
	}
}

func TestExtractTellsWhatAKernelLeavesOut(t *testing.T) {
	in := tooltest.File(t, archive(t, none, dir("d"), text("d/a", ""), text("no/b", "b"), text("no/c", "")))
	got := tooltest.Says(t, root(), "extract", "--in", in, "--out", in+".d")
	if !strings.Contains(got, ": 2, the first is no/b\n") || string(tooltest.Read(t, in+".d/no/b")) != "b" {
		t.Errorf("it said %q", got)
	}
	in = tooltest.File(t, archive(t, none, dir("d"), text("d/a", "")))
	if got := tooltest.Says(t, root(), "extract", "--in", in, "--out", in+".d"); got != "" {
		t.Errorf("it said %q", got)
	}
}

func TestFromALink(t *testing.T) {
	from := tree(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(from, link); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "initrd")
	tooltest.OK(t, root(), "build", "--from", from, "--out", out)
	tooltest.OK(t, root(), "build", "--from", link, "--out", out+".link")
	if !bytes.Equal(tooltest.Read(t, out), tooltest.Read(t, out+".link")) {
		t.Error("by a link the archive is another")
	}
	tooltest.OK(t, root(), "append", "--from", link, "--in", out, "--out", out+".more")
	if got := tooltest.OK(t, root(), "list", "--in", out+".more"); strings.Count(got, " linuxrc") != 2 {
		t.Errorf("it appended nothing: %s", got)
	}
}

// What is written would be in what it is made of.
func TestRefusesAnOutputInItsSource(t *testing.T) {
	from := tree(t)
	in := filepath.Join(from, "etc", "initrd")
	if err := os.WriteFile(in, archive(t, none, text("a", "")), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"build", "--out", filepath.Join(from, "new")}, {"build", "--out", filepath.Join(from, "etc", "new")},
		{"append", "--in", in, "--out", filepath.Join(from, "new")}, {"append", "--in", in, "--in-place"},
	} {
		if got := tooltest.Fails(t, 2, root(), append(args, "--from", from)...); !strings.Contains(got, "--from") {
			t.Errorf("%v: it said %s", args, got)
		}
	}
	beside := from + ".new" // only begins with the same letters
	tooltest.OK(t, root(), "build", "--from", from, "--out", beside)
}

func TestAppend(t *testing.T) {
	from := tree(t)
	for _, first := range all {
		for _, second := range all {
			before := archive(t, first, text("init", "old"))
			in := tooltest.File(t, before)
			tooltest.OK(t, root(), "append", "--in", in, "--from", from, "--compress", second, "--out", in+".new")
			if b := tooltest.Read(t, in+".new"); !bytes.HasPrefix(b, before) || !bytes.Equal(tooltest.Read(t, in), before) {
				t.Errorf("%s, %s: what was there changed", first, second)
			}
			tooltest.OK(t, root(), "extract", "--in", in+".new", "--out", in+".d")
			if got := string(tooltest.Read(t, in+".d/init")); got != "#!/bin/sh\n" {
				t.Errorf("%s, %s: init is %q", first, second, got)
			}
		}
	}
	junk := tooltest.File(t, append(archive(t, none, text("a", "")), "junk"...))
	tooltest.Fails(t, 1, root(), "append", "--in", junk, "--from", from, "--in-place")
}

func damaged(t testing.TB) map[string][]byte {
	good := archive(t, none, text("a", "1234"))
	bad := map[string][]byte{
		"nothing":               nil,
		"zero bytes":            make([]byte, 64),
		"something else":        []byte("something else"),
		"not at a multiple":     join(good, []byte{0}, good),
		"junk behind":           join(good, []byte("junk")),
		"an archive cut":        good[:len(good)-8],
		"lz4":                   []byte("\x02\x21\x4c\x18...."),
		"a zstd frame too long": []byte("\x28\xb5\x2f\xfd\x00\x58\xff\xff\xff"),
	}
	for _, c := range all[1:] {
		b := archive(t, c, text("a", strings.Repeat("1234", 100)))
		bad[c+" cut"] = b[:len(b)-3]
		bad[c+" cut early"] = b[:7]
		changed := bytes.Clone(b)
		changed[len(b)/2] ^= 0x55
		bad[c+" changed"] = changed
		bad[c+" with junk behind"] = join(b, []byte("junk"))
		var packed bytes.Buffer
		z, err := compress(&packed, c)
		if err != nil {
			t.Fatal(err)
		}
		_, err = z.Write([]byte("no archive"))
		if err := errors.Join(err, z.Close()); err != nil {
			t.Fatal(err)
		}
		bad[c+" of something else"] = packed.Bytes()
	}
	return bad
}

func TestDamaged(t *testing.T) {
	for name, b := range damaged(t) {
		t.Run(name, func(t *testing.T) {
			in := tooltest.File(t, b)
			tooltest.Fails(t, 1, root(), "list", "--in", in)
			tooltest.Fails(t, 1, root(), "extract", "--in", in, "--out", in+".d")
			tooltest.NotThere(t, in+".d")
		})
	}
}

func TestLimited(t *testing.T) {
	if b, err := io.ReadAll(&limited{strings.NewReader("1234"), 4}); err != nil || string(b) != "1234" {
		t.Errorf("up to the limit: %q, %v", b, err)
	}
	if _, err := io.ReadAll(&limited{strings.NewReader("12345"), 4}); err == nil {
		t.Error("past the limit it is no error")
	}
}

func TestRefusesTheCommandLine(t *testing.T) {
	from := tree(t)
	out := filepath.Join(t.TempDir(), "out")
	tooltest.Fails(t, 2, root(), "build", "--from", from, "--compress", "lz4", "--out", out)
	tooltest.Fails(t, 2, root(), "build", "--from", filepath.Join(from, "init"), "--out", out)
	tooltest.Fails(t, 2, root(), "build", "--from", filepath.Join(from, "none"), "--out", out)
	tooltest.NotThere(t, out)
}

func FuzzWalk(f *testing.F) {
	for _, b := range damaged(f) {
		f.Add(b)
	}
	for _, c := range all {
		f.Add(archive(f, c, dir("d"), text("d/a", "1")))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		was := place{part: -1}
		parts, err := walk(bytes.NewReader(b), int64(len(b)), func(at place, _ *cpio.Entry, _ io.Reader) error {
			if at.part < was.part || at.part == was.part && at.from < was.to || at.to-at.from < 112 {
				t.Fatalf("an entry is at %v, behind one at %v", at, was)
			}
			was = at
			return nil
		})
		end := int64(0)
		for _, p := range parts {
			if err != nil || p.At < end || p.Size <= 0 || p.At+p.Size > int64(len(b)) {
				t.Fatalf("the parts are %v, %v", parts, err)
			}
			end = p.At + p.Size
		}
	})
}

// unpacked is what comes out of the first part of an image, without zeros at the end.
func unpacked(t *testing.T, compression string, b []byte) []byte {
	t.Helper()
	if open := readers[compression]; open != nil {
		r, _, err := open(bytes.NewReader(b), 0, int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		if b, err = io.ReadAll(r); err != nil {
			t.Fatal(err)
		}
	} else if end := bytes.Index(b, []byte("TRAILER!!!")); end >= 0 {
		b = b[:end]
	}
	return bytes.TrimRight(b, "\x00")
}

// What is before and behind a file stays as it is, whatever is compressed.
func TestPut(t *testing.T) {
	longer, empty := tooltest.File(t, []byte("longer than before")), tooltest.File(t, nil)
	if err := os.Chmod(longer, 0o750); err != nil {
		t.Fatal(err)
	}
	inits := entry{cpio.Entry{Name: "./init", Mode: cpio.TypeFile | 0o711, Links: 1, UID: 5, MTime: 9, Inode: 7}, "old"}
	put := inits
	put.data = "longer than before"
	added := entry{cpio.Entry{Name: "d/new", Mode: cpio.TypeFile | 0o750, Links: 1}, put.data}
	before, after := []entry{dir("d"), text("init", "the first")}, []entry{text("z", "zz"), link("l", "init")}
	for _, first := range all {
		for _, second := range all {
			t.Run(first+", "+second, func(t *testing.T) {
				gap := make([]byte, 512)
				one := func(e ...entry) []byte {
					b := archive(t, first, e...)
					return append(b, gap[:512-len(b)%512]...)
				}
				tail := archive(t, second, after...)
				image := join(one(append(before, inits)...), tail, gap)
				in := tooltest.File(t, image)
				tooltest.OK(t, root(), "put", "/init="+longer, "--in", in, "--out", in+".1")
				// The zero bytes at the end make room, so the size stays.
				got := tooltest.Read(t, in+".1")
				if !bytes.Equal(unpacked(t, first, got), unpacked(t, first, archive(t, first, append(before, put)...))) ||
					!bytes.HasSuffix(bytes.TrimRight(got, "\x00"), bytes.TrimRight(tail, "\x00")) || len(got) != len(image) {
					t.Error("not only the file changed")
				}
				tooltest.OK(t, root(), "extract", "--in", in+".1", "--out", in+".d")
				if got := string(tooltest.Read(t, in+".d/init")); got != put.data {
					t.Errorf("init is %q", got)
				}
				tooltest.OK(t, root(), "put", "d/new="+longer, "z="+empty, "--in", in, "--out", in+".2")
				start := one(append(before, inits)...)
				want := unpacked(t, second, archive(t, second, text("z", ""), after[1], added))
				if got := tooltest.Read(t, in+".2"); !bytes.HasPrefix(got, start) ||
					!bytes.Equal(unpacked(t, second, got[len(start):]), want) {
					t.Error("not only the files of the second part changed")
				}
			})
		}
	}
}

func TestPutWritesTheCleanName(t *testing.T) {
	in := tooltest.File(t, archive(t, none, dir("d")))
	tooltest.OK(t, root(), "put", "new/="+in, "/d/x/../y="+in, "--in", in, "--out", in+".new")
	got := tooltest.OK(t, root(), "list", "--in", in+".new")
	if !strings.Contains(got, " new\n") || !strings.Contains(got, " d/y\n") {
		t.Errorf("it has %s", got)
	}
}

func TestPutRefuses(t *testing.T) {
	twice := text("two", "")
	twice.Links = 2
	b := archive(t, none, text("init", "old"), link("l", "init"), twice)
	in := tooltest.File(t, b)
	for _, c := range []struct {
		code exitcode.Code
		args []string
	}{
		{1, []string{"l=" + in}},
		{1, []string{"two=" + in}},
		{1, []string{"none/new=" + in}},
		{1, []string{"init/new=" + in}},
		{1, []string{"../new=" + in}},
		{1, []string{"init=" + in, "--size", "16"}},
		{2, []string{"init"}},
		{2, []string{"/=" + in}},
		{2, []string{"init=" + in, "./init=" + in}},
		{2, []string{"init=" + in + ".none"}},
		{2, []string{"init=" + filepath.Dir(in)}},
	} {
		tooltest.Fails(t, c.code, root(), append([]string{"put", "--in", in, "--in-place"}, c.args...)...)
	}
	if !bytes.Equal(tooltest.Read(t, in), b) {
		t.Error("the image changed")
	}
}

func TestSize(t *testing.T) {
	from := tree(t)
	in := tooltest.File(t, archive(t, withXZ, text("init", "old")))
	for name, args := range map[string][]string{
		"build": {"--from", from}, "append": {"--from", from, "--in", in}, "put": {"init=" + in, "--in", in},
	} {
		args = append([]string{name, "--out", in + name}, args...)
		tooltest.Fails(t, 1, root(), append(args, "--size", "100")...)
		tooltest.OK(t, root(), append(args, "--size", "0x2000")...)
		if n := len(tooltest.Read(t, in+name)); n != 0x2000 {
			t.Errorf("%s made %d bytes", name, n)
		}
		tooltest.OK(t, root(), "list", "--in", in+name)
	}
}

func TestInterrupted(t *testing.T) {
	in := tooltest.File(t, join(archive(t, withGzip, text("a", "1")), archive(t, withXZ, dir("d"), text("d/b", "2"))))
	from := tree(t)
	tooltest.Interrupted(t, root, filepath.Dir(in), "list", "--in", in)
	tooltest.Interrupted(t, root, filepath.Dir(in), "extract", "--in", in, "--out", in+".d")
	for _, compression := range all {
		tooltest.Interrupted(t, root, filepath.Dir(in),
			"build", "--compress", compression, "--from", from, "--out", in+compression)
	}
	tooltest.Interrupted(t, root, filepath.Dir(in), "put", "a="+from+"/init", "--in", in, "--in-place")
	tooltest.Interrupted(t, root, filepath.Dir(in), "append", "--from", from, "--in", in, "--in-place")
}

// The zero bytes at the end are what is free of a region.
func TestFilledRegion(t *testing.T) {
	from := tree(t)
	for _, compression := range all {
		in := tooltest.File(t, nil) + compression
		tooltest.OK(t, root(), "build", "--from", from, "--size", "0x3000", "--compress", compression, "--out", in)
		more, large := tooltest.File(t, bytes.Repeat([]byte("x"), 600)), t.TempDir()
		tooltest.OK(t, root(), "put", "more="+more, "--in", in, "--size", "0x3000", "--out", in+".sized")
		tooltest.OK(t, root(), "put", "more="+more, "--in", in, "--in-place")
		if b := tooltest.Read(t, in); len(b) != 0x3000 || !bytes.Equal(b, tooltest.Read(t, in+".sized")) {
			t.Errorf("%s: after put it has %d bytes", compression, len(b))
		}
		tooltest.OK(t, root(), "append", "--from", filepath.Join(from, "etc"), "--compress", withXZ, "--in", in, "--in-place")
		got := tooltest.OK(t, root(), "list", "--in", in)
		if n := len(tooltest.Read(t, in)); n != 0x3000 || !strings.Contains(got, " more\n") || strings.Count(got, "a\\nb") != 2 {
			t.Errorf("%s: after append it has %d bytes, and %s", compression, n, got)
		}
		if err := os.WriteFile(filepath.Join(large, "z"), make([]byte, 0x3000), 0o600); err != nil {
			t.Fatal(err)
		}
		tooltest.Fails(t, 1, root(), "append", "--from", large, "--in", in, "--in-place", "--size", "0x3000")
		tooltest.OK(t, root(), "append", "--from", large, "--in", in, "--in-place")
		if n := len(tooltest.Read(t, in)); n <= 0x3000 {
			t.Errorf("%s: what does not fit makes %d bytes", compression, n)
		}
		tooltest.OK(t, root(), "list", "--in", in)
	}
}

// Damage in a part without a checksum does not show, so the list says that there is none.
func TestListSaysThatThereIsNoChecksum(t *testing.T) {
	for _, c := range []struct {
		compression string
		command     []string
	}{{withZstd, []string{"zstd", "-c", "--no-check"}}, {withXZ, []string{"xz", "-c", "--check=none"}}} {
		if _, err := exec.LookPath(c.command[0]); err != nil {
			t.Logf("there is no %s here", c.command[0])
			continue
		}
		cmd := exec.CommandContext(t.Context(), c.command[0], c.command[1:]...)
		cmd.Stdin = bytes.NewReader(archive(t, none, text("a", "1")))
		packed, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		in := tooltest.File(t, packed)
		want := "compression " + c.compression + " without a checksum\n"
		if got := tooltest.OK(t, root(), "list", "--in", in); !strings.Contains(got, want) {
			t.Errorf("it printed %s", got)
		}
		if got := tooltest.OK(t, root(), "list", "--json", "--in", in); !strings.Contains(got, `"check": "none"`) {
			t.Errorf("it printed %s", got)
		}
	}
}
