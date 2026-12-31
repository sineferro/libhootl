// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/tools/internal/tooltest"
)

// tree makes a directory with files smaller and larger than a block, and returns what is in the files.
func tree(t testing.TB) (dir string, has map[string][]byte) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "tree")
	has = map[string][]byte{"empty": nil, "etc/deep/er/one": []byte("one\n")}
	noise := rand.NewChaCha8([32]byte{1})
	for _, n := range []int{1, 4095, 4096, 4097, 131072, 700001} {
		b := make([]byte, n)
		_, _ = noise.Read(b)
		has[fmt.Sprintf("bin/%d", n)] = b
		has[fmt.Sprintf("bin/even%d", n)] = bytes.Repeat([]byte("ab"), n/2)
	}
	for i := range 40 { // which share a block in a squashfs
		has[fmt.Sprintf("etc/small%d", i)] = fmt.Appendf(nil, "the small file %d", i)
	}
	for name, b := range has {
		at := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, b, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	holes, err := os.Create(filepath.Join(dir, "holes"))
	if err != nil {
		t.Fatal(err)
	}
	defer holes.Close()
	if _, err := holes.WriteAt([]byte("x"), 300000); err != nil {
		t.Fatal(err)
	}
	has["holes"] = append(make([]byte, 300000), 'x')
	for name, to := range map[string]string{"near": "etc/small1", "far": "/" + strings.Repeat("long/", 20), "out": "../../out"} {
		if err := os.Symlink(to, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir, has
}

func run(t testing.TB, name string, args ...string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Skip("there is no " + name + " to make an image with")
	}
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", name, err, out)
	}
}

func makeExt4(t testing.TB, dir string, options ...string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "ext4")
	args := append([]string{"-q", "-F", "-E", "root_owner=0:0", "-d", dir}, options...)
	run(t, "mkfs.ext4", append(args, out, "16M")...)
	return out
}

func makeSquashfs(t testing.TB, dir string, options ...string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "squashfs")
	run(t, "mksquashfs", append([]string{dir, out, "-quiet", "-no-progress", "-all-root"}, options...)...)
	return out
}

func TestFiles(t *testing.T) {
	dir, has := tree(t)
	images := map[string]func(t *testing.T) string{
		"ext4":               func(t *testing.T) string { return makeExt4(t, dir) },
		"ext4, 1 KiB blocks": func(t *testing.T) string { return makeExt4(t, dir, "-b", "1024") },
		"ext4, plain":        func(t *testing.T) string { return makeExt4(t, dir, "-O", "^64bit,^metadata_csum,^has_journal") },
	}
	for _, how := range []string{"gzip", "xz", "zstd", "lzo"} {
		images["squashfs, "+how] = func(t *testing.T) string { return makeSquashfs(t, dir, "-comp", how, "-b", "64K") }
	}
	for name, image := range images {
		t.Run(name, func(t *testing.T) {
			in := image(t)
			tooltest.OK(t, root(), "extract", "--in", in, "--out", in+".d")
			got := map[string]bool{}
			err := filepath.WalkDir(in+".d", func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				name, _ := filepath.Rel(in+".d", path)
				if d.Type() == fs.ModeSymlink {
					to, _ := os.Readlink(path)
					if want, _ := os.Readlink(filepath.Join(dir, name)); to != want {
						t.Errorf("%s leads to %s, want %s", name, to, want)
					}
					return nil
				}
				got[name] = true
				if !bytes.Equal(tooltest.Read(t, path), has[name]) {
					t.Errorf("%s has other data", name)
				}
				return nil
			})
			if err != nil || len(got) != len(has) {
				t.Errorf("there are %d files, %v, want %d", len(got), err, len(has))
			}
			tooltest.OK(t, root(), "get", "/bin/4097", "--in", in, "--out", in+".1")
			if !bytes.Equal(tooltest.Read(t, in+".1"), has["bin/4097"]) {
				t.Error("a single file has other data")
			}
		})
	}
}

func TestList(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	if err := errors.Join(os.MkdirAll(dir+"/a/b", 0o755), os.WriteFile(dir+"/a/b/c", []byte("1234"), 0o600),
		os.Symlink("b/c", dir+"/a/l")); err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string]func() string{
		"squashfs": func() string { return makeSquashfs(t, dir) },
		"ext4":     func() string { return makeExt4(t, dir, "-E", "root_owner=0:0") },
	} {
		image := in()
		got := tooltest.OK(t, root(), "list", "a", "--in", image)
		// Only the program that makes a squashfs is told that all belongs to root.
		got = strings.ReplaceAll(got, fmt.Sprintf(" %d:%d ", os.Getuid(), os.Getgid()), " 0:0 ")
		var lines []string
		for line := range strings.Lines(got) {
			if !strings.HasPrefix(line, "d") {
				lines = append(lines, line)
			}
		}
		slices.Sort(lines)
		want := []string{"-rw------- 0:0        4 a/b/c\n", "lrwxrwxrwx 0:0        3 a/l -> b/c\n"}
		if !slices.Equal(lines, want) || !strings.Contains(got, " a/b\n") {
			t.Errorf("%s: it printed %s", name, got)
		}
		one := tooltest.OK(t, root(), "list", "/a/l", "--in", image, "--json")
		if !strings.Contains(one, `"target": "b/c"`) || strings.Count(one, "name") != 1 {
			t.Errorf("%s: it printed %s", name, one)
		}
		for _, path := range []string{"none", "a/l/x", "a/b/c/x"} {
			tooltest.Fails(t, 1, root(), "list", path, "--in", image)
		}
		for _, path := range []string{"a/l", "a", "none"} {
			tooltest.Fails(t, 1, root(), "get", path, "--in", image, "--out", image+".1")
		}
		tooltest.NotThere(t, image+".1")
	}
}

// Damage gives an error, or something, but never a panic, and a cut image never passes for a whole one.
func TestDamaged(t *testing.T) {
	dir, _ := tree(t)
	noise := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // the same damage each time
	for name, in := range map[string]string{"squashfs": makeSquashfs(t, dir), "ext4": makeExt4(t, dir)} {
		whole := tooltest.Read(t, in)
		for _, n := range []int{0, 90, 1100, 5000, len(whole) / 2, len(whole) - 5000} {
			cut := tooltest.File(t, whole[:n])
			tooltest.Fails(t, 1, root(), "extract", "--in", cut, "--out", cut+".d")
			tooltest.NotThere(t, cut+".d")
		}
		// The bytes that say how the file system is built are at its beginning or, in a squashfs, at its end.
		for range 300 {
			b := bytes.Clone(whole)
			for range 1 + noise.IntN(8) {
				at := noise.IntN(6000)
				if name == "squashfs" {
					if at = noise.IntN(1500); at >= 96 {
						at = len(whole) - at
					}
				}
				b[at] = byte(noise.Uint32())
			}
			f, err := open(io.NewSectionReader(bytes.NewReader(b), 0, int64(len(b))))
			if err != nil {
				continue
			}
			_ = f.walk(".", func(e entry) error {
				if !e.mode.IsRegular() || e.size > 1<<20 {
					return nil
				}
				if r, err := f.open(e); err == nil {
					_, _ = io.Copy(io.Discard, r)
				}
				return nil
			})
		}
	}
	tooltest.Fails(t, 1, root(), "list", "--in", tooltest.File(t, make([]byte, 1<<16)))
}

func TestGuard(t *testing.T) {
	if err := guard(func() error { panic("x") }); err == nil {
		t.Error("a panic was no error")
	}
}

func TestWhatIsNotRead(t *testing.T) {
	for want, in := range map[string]string{
		"ext2": makeExt4(t, t.TempDir(), "-t", "ext2"),
		"lz4":  makeSquashfs(t, t.TempDir(), "-comp", "lz4"),
		// Neither is damaged.
		"inode_size": makeExt4(t, t.TempDir(), "-I", "128"), "inline_data": makeExt4(t, t.TempDir(), "-O", "inline_data"),
	} {
		if got := tooltest.Fails(t, 1, root(), "list", "--in", in); !strings.Contains(got, want) {
			t.Errorf("it said %s", got)
		}
	}
}

const twoParts = "disk:1M@1M(boot),2M(root)"

func TestBuild(t *testing.T) {
	boot, all := tooltest.File(t, []byte("the boot files")), tooltest.File(t, bytes.Repeat([]byte("r"), 2<<20))
	args := []string{"build", "--blkdevparts", twoParts, "--size", "0x500000", "boot=" + boot, "2=" + all}
	plain, table := boot+".plain", boot+".gpt"
	tooltest.OK(t, root(), append(args, "--out", plain)...)
	want := make([]byte, 5<<20)
	copy(want[1<<20:], "the boot files")
	copy(want[2<<20:], tooltest.Read(t, all))
	if !bytes.Equal(tooltest.Read(t, plain), want) {
		t.Error("the image is another")
	}
	tooltest.OK(t, root(), append(args, "--gpt", "--out", table)...)
	tooltest.OK(t, root(), append(args, "--gpt", "--out", table+"2")...)
	b := tooltest.Read(t, table)
	if !bytes.Equal(b, tooltest.Read(t, table+"2")) {
		t.Error("the same list gave another table")
	}
	if !bytes.Equal(b[1<<20:4<<20], want[1<<20:4<<20]) {
		t.Error("the partitions have other data")
	}
	says := "1 at 0x100000, 1048576 bytes: boot\n2 at 0x200000, 2097152 bytes: root\n"
	for _, args := range [][]string{{"--in", plain, "--blkdevparts", twoParts}, {"--in", table}} {
		if got := tooltest.OK(t, root(), append([]string{"parts"}, args...)...); got != says {
			t.Errorf("%v printed %s", args, got)
		}
		out := args[1] + ".root"
		tooltest.OK(t, root(), append([]string{"cut", "root", "--out", out}, args...)...)
		if !bytes.Equal(tooltest.Read(t, out), want[2<<20:4<<20]) {
			t.Error("the partition has other data")
		}
	}
	if _, err := exec.LookPath("sfdisk"); err == nil {
		out, err := exec.Command("sfdisk", "--verify", table).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "No errors") {
			t.Errorf("sfdisk: %v, %s", err, out)
		}
	}
	// The table at the end is there for this.
	erased, renamed := bytes.Clone(b), bytes.Clone(b)
	clear(erased[:34*512])
	renamed[1024+60]++
	for name, b := range map[string][]byte{"erased": erased, "a name changed": renamed} {
		in := tooltest.File(t, b)
		if got := tooltest.OK(t, root(), "parts", "--in", in); got != says {
			t.Errorf("%s: by the second table it printed %s", name, got)
		}
		if got := tooltest.Says(t, root(), "cut", "boot", "--in", in, "--out", in+".boot"); !strings.Contains(got, "at the end") {
			t.Errorf("%s: it said %q", name, got)
		}
	}
	clear(erased[len(erased)-512:])
	tooltest.Fails(t, 1, root(), "parts", "--in", tooltest.File(t, erased))
	tooltest.Fails(t, 2, root(), "parts", "--in", table, "--device", "disk") // which is for a list
}

func TestBuildRefuses(t *testing.T) {
	file := tooltest.File(t, make([]byte, 1025))
	for list, c := range map[string]struct {
		code exitcode.Code
		args []string
	}{
		"d:1k(a)":           {1, []string{"a=" + file}},
		"d:2k(a)":           {1, []string{"b=" + file}},
		"d:2k(a),2k(b)":     {2, []string{"a=" + file, "1=" + file}},
		"d:2k(a),1k@1k(b)":  {1, nil},
		"d:1025k(a)":        {1, nil},
		"d:1k@16k(a)":       {1, []string{"--gpt"}},
		"d:513@64k(a)":      {1, []string{"--gpt"}},
		"d:-@64k(a)":        {1, []string{"--gpt"}},
		"d:2k@64k(a)":       {2, []string{"--gpt", "a"}},
		"d:3k@64k(a)":       {2, []string{"a=" + file + ".none"}},
		"d:4k@64k(a),1k(a)": {1, []string{"a=" + file}},
		"d:x":               {2, nil},
		"d:1k@64k(" + strings.Repeat("n", 37) + ")": {1, []string{"--gpt"}},
	} {
		args := append([]string{"build", "--size", "1048576", "--blkdevparts", list, "--out", file + ".out"}, c.args...)
		tooltest.Fails(t, c.code, root(), args...)
		tooltest.NotThere(t, file+".out")
	}
}

// Somebody else's table, and a file system in a partition of an image that does not begin the file.
func TestPartition(t *testing.T) {
	dir, has := tree(t)
	system := tooltest.Read(t, makeSquashfs(t, dir))
	b := make([]byte, 8<<20)
	in := tooltest.File(t, b)
	c := exec.Command("sfdisk", "-q", in)
	c.Stdin = strings.NewReader("label: gpt\nstart=2048, size=2048, name=one\nstart=4096, size=8192, name=system\n")
	if _, err := exec.LookPath("sfdisk"); err != nil {
		t.Skip("there is no sfdisk to make a table with")
	} else if out, err := c.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	b = tooltest.Read(t, in)
	if copy(b[4096*512:][:8192*512], system) != len(system) {
		t.Fatal("the file system is too large for the test")
	}
	in = tooltest.File(t, append([]byte("something before it"), b...))
	tooltest.OK(t, root(), "get", "etc/small7", "--part", "system", "--in", in, "--at", "19", "--out", in+".7")
	if got := tooltest.Read(t, in+".7"); !bytes.Equal(got, has["etc/small7"]) {
		t.Errorf("the file is %q", got)
	}
	tooltest.Fails(t, 1, root(), "list", "--part", "one", "--in", in, "--at", "19")
	short := tooltest.File(t, b[:4<<20])
	if got := tooltest.OK(t, root(), "parts", "--in", short); strings.Count(got, "past the end") != 1 {
		t.Errorf("it printed %s", got)
	}
	tooltest.Fails(t, 1, root(), "cut", "system", "--in", short, "--out", short+".1")
}

func TestInterrupted(t *testing.T) {
	file := tooltest.File(t, []byte("some"))
	in := file + ".gpt"
	tooltest.Interrupted(t, root, filepath.Dir(file), "build", "--gpt", "--blkdevparts", twoParts, "--size", "0x500000", "--out",
		in,
		"boot="+file)
	tooltest.Interrupted(t, root, filepath.Dir(in), "parts", "--in", in)
	tooltest.Interrupted(t, root, filepath.Dir(in), "cut", "boot", "--in", in, "--out", in+".boot")
	dir := t.TempDir()
	if err := errors.Join(os.Mkdir(dir+"/a", 0o755), os.WriteFile(dir+"/a/b", []byte("1234"), 0o600)); err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{makeExt4(t, dir), makeSquashfs(t, dir)} {
		tooltest.Interrupted(t, root, filepath.Dir(in), "list", "--in", in)
		tooltest.Interrupted(t, root, filepath.Dir(in), "get", "a/b", "--in", in, "--out", in+".b")
		tooltest.Interrupted(t, root, filepath.Dir(in), "extract", "--in", in, "--out", in+".d")
	}
}

// A file that is shorter or longer than its directory says is not told as whole.
func TestReaderCountsTheBytes(t *testing.T) {
	for size, whole := range map[int64]bool{3: false, 4: true, 5: false} {
		b, err := io.ReadAll(&reader{from: strings.NewReader("1234"), e: entry{path: "a", size: size}})
		if (err == nil) != whole || whole && string(b) != "1234" {
			t.Errorf("of %d bytes it read %q, %v", size, b, err)
		}
	}
}

// The second table is found by the size that a sector has, too.
func TestErasedTableOfLargeSectors(t *testing.T) {
	if _, err := exec.LookPath("sfdisk"); err != nil {
		t.Skip("there is no sfdisk here")
	}
	in := tooltest.File(t, make([]byte, 4<<20))
	c := exec.CommandContext(t.Context(), "sfdisk", "--sector-size", "4096", in)
	c.Stdin = strings.NewReader("label: gpt\nstart=256, size=256, name=one\n")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("sfdisk: %v, %s", err, out)
	}
	want := tooltest.OK(t, root(), "parts", "--in", in)
	b := tooltest.Read(t, in)
	clear(b[:6*4096])
	if got := tooltest.OK(t, root(), "parts", "--in", tooltest.File(t, b)); got != want || !strings.Contains(got, "one") {
		t.Errorf("it printed %s, want %s", got, want)
	}
}
