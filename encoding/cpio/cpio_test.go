// SPDX-License-Identifier: BSD-3-Clause

package cpio

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

type file struct {
	Entry
	data string
}

func write(t testing.TB, before int64, files ...file) []byte {
	t.Helper()
	var b bytes.Buffer
	w := NewWriter(&b, before)
	for _, f := range files {
		f.Size = int64(len(f.data))
		if err := w.Entry(f.Entry); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func read(from io.Reader) (files []file, err error) {
	r := NewReader(from)
	for {
		e, err := r.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return files, err
		}
		data, err := io.ReadAll(r)
		if err != nil {
			return files, err
		}
		files = append(files, file{*e, string(data)})
	}
}

var some = []file{
	{Entry{Name: "dev", Inode: 1, Mode: TypeDir | 0o755, Links: 2}, ""},
	{Entry{Name: "dev/console", Inode: 2, Mode: TypeChar | 0o600, Links: 1, On: Device{8, 1}, Special: Device{5, 1}}, ""},
	{Entry{Name: "init", Inode: 3, Mode: TypeFile | 0o755, UID: 10, GID: 0xabcdef, Links: 1, MTime: 1700000000}, "#!/x\n"},
	{Entry{Name: "sh", Inode: 4, Mode: TypeLink | 0o777, Links: 1}, "busybox"},
	{Entry{Name: "four", Inode: 5, Mode: TypeFile, Links: 1}, "1234"},
}

// The bytes, by hand.
func TestBytes(t *testing.T) {
	const zero = "00000000"
	want := "070701" + "00000003" + "000081ED" + "0000000A" + "00ABCDEF" + "00000001" + "6553F100" + "00000005" +
		"00000008" + "00000001" + "00000005" + "00000002" + "00000005" + zero + "init\x00" + "\x00" +
		"#!/x\n\x00\x00\x00" +
		"070701" + zero + zero + zero + zero + "00000001" + zero + zero + zero + zero + zero + zero + "0000000B" + zero +
		"TRAILER!!!\x00\x00\x00\x00"
	one := some[2]
	one.On, one.Special = Device{8, 1}, Device{5, 2}
	if got := write(t, 0, one); string(got) != want {
		t.Errorf("it wrote\n%q, want\n%q", got, want)
	}
}

func TestReadsWhatItWrote(t *testing.T) {
	b := write(t, 0, some...)
	want := slices.Clone(some)
	for i := range want {
		want[i].Size = int64(len(want[i].data))
	}
	for name, r := range map[string]io.Reader{
		"at once":              bytes.NewReader(b),
		"byte by byte":         iotest.OneByteReader(bytes.NewReader(b)),
		"with the end at once": iotest.DataErrReader(bytes.NewReader(b)),
	} {
		if got, err := read(r); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: it read %+v, %v", name, got, err)
		}
	}
}

// Next goes on also if the data was not read, and nothing behind the archive is.
func TestReadsNoMoreThanTheArchive(t *testing.T) {
	r := strings.NewReader(string(write(t, 0, some...)) + "behind")
	a := NewReader(r)
	n := 0
	for ; ; n++ {
		if _, err := a.Next(); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if rest, _ := io.ReadAll(r); n != len(some) || string(rest) != "behind" {
		t.Errorf("after %d entries %q is left", n, rest)
	}
	if _, err := a.Next(); !errors.Is(err, io.EOF) {
		t.Errorf("after the end: %v", err)
	}
}

// An archive that follows others is padded from the beginning of them all.
func TestBefore(t *testing.T) {
	whole := write(t, 0, some...)
	for before := range int64(4) {
		b := write(t, before, some...)
		if pad := int(-before & 3); !bytes.Equal(b[pad:], whole) || strings.Trim(string(b[:pad]), "\x00") != "" {
			t.Errorf("after %d bytes the archive is another", before)
		}
	}
}

func TestWriterRefuses(t *testing.T) {
	one := Entry{Name: "a", Size: 1}
	for what, do := range map[string]func(w *Writer) error{
		"no name":                 func(w *Writer) error { return w.Entry(Entry{}) },
		"a long name":             func(w *Writer) error { return w.Entry(Entry{Name: strings.Repeat("x", maxName)}) },
		"a zero byte in the name": func(w *Writer) error { return w.Entry(Entry{Name: "a\x00b"}) },
		"the name of the end":     func(w *Writer) error { return w.Entry(Entry{Name: trailer}) },
		"4 GiB":                   func(w *Writer) error { return w.Entry(Entry{Name: "a", Size: 1 << 32}) },
		"a negative size":         func(w *Writer) error { return w.Entry(Entry{Name: "a", Size: -1}) },
		"data without an entry":   func(w *Writer) error { _, err := w.Write([]byte("x")); return err },
		"more data than the size": func(w *Writer) error {
			if err := w.Entry(one); err != nil {
				return errors.New("it refuses the entry")
			}
			_, err := io.WriteString(w, "xy")
			return err
		},
		"less data than the size":            func(w *Writer) error { return errors.Join(w.Entry(one), w.Entry(one)) },
		"less data than the size at the end": func(w *Writer) error { return errors.Join(w.Entry(one), w.Close()) },
	} {
		if err := do(NewWriter(io.Discard, 0)); !errors.Is(err, ErrEntry) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := NewWriter(io.Discard, 0).Entry(Entry{Name: strings.Repeat("x", maxName-1)}); err != nil {
		t.Errorf("the longest name: %v", err)
	}
}

func damaged(t testing.TB) map[string][]byte {
	whole := write(t, 0, some[2])
	at := func(field int, digits string) []byte {
		b := bytes.Clone(whole)
		copy(b[6+8*field:], digits)
		return b
	}
	sum := at(12, "00000001")
	copy(sum, summed)
	name := bytes.Clone(whole)
	name[header+4] = 'x'
	return map[string][]byte{
		"nothing":                     nil,
		"another form":                append([]byte("070707"), whole[6:]...),
		"cut in the header":           whole[:50],
		"cut in the name":             whole[:header+2],
		"cut in the data":             whole[:header+6+2],
		"no end":                      whole[:header+6+8],
		"no number":                   at(1, "0000x000"),
		"a sign":                      at(1, "+0000000"),
		"a name of 4 GiB":             at(11, "FFFFFFFF"),
		"no name":                     at(11, "00000001"),
		"a name without its end":      name,
		"a name with a zero byte":     at(11, "00000006"),
		"data of 4 GiB":               at(6, "FFFFFFFF"),
		"data with another sum":       sum,
		"an entry in the wrong place": at(6, "00000001"),
	}
}

func TestDamaged(t *testing.T) {
	for what, b := range damaged(t) {
		if _, err := read(bytes.NewReader(b)); !errors.Is(err, ErrArchive) {
			t.Errorf("%s: %v", what, err)
		}
	}
	broken := errors.New("broken")
	cut := io.MultiReader(bytes.NewReader(write(t, 0, some...)[:300]), iotest.ErrReader(broken))
	if _, err := read(cut); !errors.Is(err, broken) {
		t.Errorf("an error of the reader: %v", err)
	}
}

// Each entry has a sum of its own.
func TestSum(t *testing.T) {
	other := file{Entry{Name: "five", Inode: 6, Mode: TypeFile, Links: 1}, "5"}
	b := write(t, 0, some[4], other)
	second := bytes.Index(b, []byte("five\x00")) - header
	for at, sum := range map[int]string{0: "000000ca", second: "00000035"} { // '1' + '2' + '3' + '4', and '5'
		copy(b[at:], summed)
		copy(b[at+6+8*12:], sum)
	}
	if got, err := read(bytes.NewReader(b)); err != nil || len(got) != 2 || got[0].data != "1234" || got[1].data != "5" {
		t.Errorf("it read %v, %v", got, err)
	}
}

// What GNU cpio writes is written again byte for byte, and GNU cpio lists what this package writes.
func TestSystem(t *testing.T) {
	if _, err := exec.LookPath("cpio"); err != nil {
		t.Skip("there is no cpio here")
	}
	run := func(dir, input string, args ...string) []byte {
		cmd := exec.CommandContext(t.Context(), "cpio", args...)
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(input)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("cpio %v: %v", args, err)
		}
		return out
	}
	dir := t.TempDir()
	a := filepath.Join(dir, "d", "a")
	if err := errors.Join(os.Mkdir(filepath.Join(dir, "d"), 0o700), os.WriteFile(a, []byte("hello"), 0o600),
		os.Symlink("d/a", filepath.Join(dir, "l")), os.Link(a, filepath.Join(dir, "d", "b"))); err != nil {
		t.Fatal(err)
	}
	theirs := run(dir, "d\nd/a\nl\nd/b\n", "-o", "-H", "newc", "--quiet")
	files, err := read(bytes.NewReader(theirs))
	if err != nil {
		t.Fatal(err)
	}
	ours := write(t, 0, files...)
	if len(files) != 4 || !bytes.HasPrefix(theirs, ours) || strings.Trim(string(theirs[len(ours):]), "\x00") != "" {
		t.Errorf("%d entries were written differently", len(files))
	}
	names := ""
	for _, f := range some {
		names += fmt.Sprintln(f.Name)
	}
	if got := run(dir, string(write(t, 0, some...)), "-t", "--quiet"); string(got) != names {
		t.Errorf("cpio lists %q", got)
	}
}

// Whatever is read is written as an archive that reads the same.
func FuzzReader(f *testing.F) {
	f.Add(write(f, 0, some...))
	for _, b := range damaged(f) {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		files, err := read(bytes.NewReader(b))
		if err != nil {
			return
		}
		if again, err := read(bytes.NewReader(write(t, 0, files...))); err != nil || !reflect.DeepEqual(again, files) {
			t.Fatalf("it read %+v and then %+v, %v", files, again, err)
		}
	})
}
