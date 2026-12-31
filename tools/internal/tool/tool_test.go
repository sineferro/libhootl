// SPDX-License-Identifier: BSD-3-Clause

package tool

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/tools/internal/tooltest"
)

func TestParseNumber(t *testing.T) {
	for s, want := range map[string]int64{"0": 0, "010": 10, "4096": 4096, "0x10": 16, "0xFf": 255,
		"0x7fffffffffffffff": 1<<63 - 1} {
		if got, err := ParseNumber(s); err != nil || got != want {
			t.Errorf("ParseNumber(%q) = %d, %v, want %d", s, got, err, want)
		}
	}
	for _, s := range []string{"", "0x", "-1", "+1", "0x-1", "1k", "ff", "0b1", "0o7", "1_000", " 1", "0x8000000000000000"} {
		if got, err := ParseNumber(s); err == nil {
			t.Errorf("ParseNumber(%q) = %d", s, got)
		}
	}
}

func TestText(t *testing.T) {
	for in, want := range map[string]string{"a b": "a b", "a\nb": `"a\nb"`, "\x1b[2J": `"\x1b[2J"`, "\xff": `"\xff"`} {
		if got := Text(in); got != want {
			t.Errorf("Text(%q) = %s, want %s", in, got, want)
		}
	}
}

// fake is a program with one command, which ends with err.
func fake(err error) *cobra.Command {
	var at Number
	c := &cobra.Command{Use: "do", Short: "Do it", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return err }}
	At(c, &at, "it")
	return New("fake", "Fake", "Fake.", c)
}

func TestExitCodes(t *testing.T) {
	_, notThere := os.Open(filepath.Join(t.TempDir(), "x"))
	for _, c := range []struct {
		err  error
		args []string
		want exitcode.Code
	}{
		{errors.New("damaged"), []string{"do"}, 1},
		{io.ErrUnexpectedEOF, []string{"do"}, 1},
		{notThere, []string{"do"}, 2},
		{exitcode.Usagef("wrong"), []string{"do"}, 2},
		{nil, []string{"do", "--at", "1k"}, 2},
		{nil, []string{"do", "--at", ""}, 2},
		{nil, []string{"do", "more"}, 2},
		{nil, []string{"undo"}, 2},
	} {
		tooltest.Fails(t, c.want, fake(c.err), c.args...)
	}
	help := tooltest.OK(t, fake(nil), "do", "--help")
	for _, code := range []string{"\n  0   ", "\n  1   ", "\n  2   ", "\n  130 "} {
		if !strings.Contains(help, code) {
			t.Errorf("the help does not have %q:\n%s", code, help)
		}
	}
	if strings.Contains(help, "internal") {
		t.Errorf("the help has a code that no command ends with:\n%s", help)
	}
}

func image(t *testing.T, path string) *Image {
	t.Helper()
	i, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { i.Close() })
	return i
}

func TestPart(t *testing.T) {
	i := image(t, tooltest.File(t, []byte("0123456789")))
	for _, c := range []struct {
		at, size, most int64
		want           string // "" for an error
	}{
		{2, 3, 3, "234"}, {0, 0, 10, "0123456789"}, {8, 0, 10, "89"}, {8, 2, 10, "89"},
		{8, 3, 10, ""}, {11, 0, 10, ""}, {-1, 2, 10, ""}, {1, -1, 10, ""}, {1, 1<<63 - 1, 10, ""}, {2, 3, 2, ""},
	} {
		if got, err := i.Bytes(c.at, c.size, c.most); string(got) != c.want || (err == nil) != (c.want != "") {
			t.Errorf("Bytes(%d, %d, %d) = %q, %v, want %q", c.at, c.size, c.most, got, err, c.want)
		}
	}
}

func TestChange(t *testing.T) {
	patches := []Patch{{1, []byte("ab")}, {9, []byte("c")}}
	const before, after = "0123456789", "0ab345678c"
	t.Run("a new file", func(t *testing.T) {
		in := tooltest.File(t, []byte(before))
		if err := os.Chmod(in, 0o640); err != nil {
			t.Fatal(err)
		}
		out := Out{file: in + ".new"}
		if err := out.Change(image(t, in), patches...); err != nil {
			t.Fatal(err)
		}
		is, err := os.Stat(out.file)
		if err != nil || is.Mode() != 0o640 || string(tooltest.Read(t, out.file)) != after {
			t.Errorf("it wrote %q, %v, %v", tooltest.Read(t, out.file), is.Mode(), err)
		}
		if string(tooltest.Read(t, in)) != before {
			t.Error("the image changed")
		}
		if err := out.Change(image(t, in), Patch{0, []byte("x")}); !errors.Is(err, os.ErrExist) {
			t.Errorf("it wrote over a file: %v", err)
		}
		if string(tooltest.Read(t, out.file)) != after {
			t.Error("the file that was there changed")
		}
	})
	t.Run("in place, by a link", func(t *testing.T) {
		in := tooltest.File(t, []byte(before))
		link := in + ".link"
		if err := os.Symlink(in, link); err != nil {
			t.Fatal(err)
		}
		if err := (&Out{inPlace: true}).Change(image(t, link), patches...); err != nil {
			t.Fatal(err)
		}
		if to, err := os.Readlink(link); err != nil || to != in || string(tooltest.Read(t, in)) != after {
			t.Errorf("the image has %q, and the link leads to %q, %v", tooltest.Read(t, in), to, err)
		}
	})
	t.Run("with a backup", func(t *testing.T) {
		in := tooltest.File(t, []byte(before))
		var says bytes.Buffer
		c := &cobra.Command{}
		c.SetErr(&says)
		out := Out{inPlace: true, backup: in + ".old", by: c}
		if err := out.Change(image(t, in), Patch{7, []byte("x")}, Patch{2, []byte("ab")}); err != nil {
			t.Fatal(err)
		}
		undo := "to undo it: flash put " + out.backup + " --at 0x2 --in " + in + " --in-place\n"
		if got := string(tooltest.Read(t, out.backup)); got != "234567" || says.String() != undo {
			t.Errorf("the backup is %q, and it says %s", got, says.String())
		}
		if err := out.Change(image(t, in), Patch{0, []byte("y")}); !errors.Is(err, os.ErrExist) {
			t.Errorf("it wrote over a backup: %v", err)
		}
		if got := string(tooltest.Read(t, in)); got != "01ab456x89" {
			t.Errorf("the image is %q", got)
		}
		fails := Out{file: in, backup: in + ".older", by: c}
		if err := fails.Change(image(t, in), Patch{0, []byte("y")}); err == nil {
			t.Error("it wrote over the image")
		}
		tooltest.NotThere(t, fails.backup)
		if says.String() != undo {
			t.Errorf("of a change that failed it says how to undo it: %s", says.String())
		}
	})
	t.Run("names that a shell would take apart", func(t *testing.T) {
		in := filepath.Join(t.TempDir(), "an image")
		if err := os.WriteFile(in, []byte(before), 0o600); err != nil {
			t.Fatal(err)
		}
		var says bytes.Buffer
		c := &cobra.Command{}
		c.SetErr(&says)
		out := Out{inPlace: true, backup: in + "'s $old", by: c}
		if err := out.Change(image(t, in), Patch{0, []byte("x")}); err != nil {
			t.Fatal(err)
		}
		command := strings.TrimPrefix(says.String(), "to undo it: flash ")
		words, err := exec.CommandContext(t.Context(), "sh", "-c", "printf '%s\\n' "+command).Output()
		if want := "put\n" + out.backup + "\n--at\n0x0\n--in\n" + in + "\n--in-place\n"; err != nil || string(words) != want {
			t.Errorf("a shell reads %q, %v, want %q", words, err, want)
		}
	})
	t.Run("past the end", func(t *testing.T) {
		in := tooltest.File(t, []byte(before))
		for _, p := range []Patch{{9, []byte("ab")}, {11, nil}, {-1, []byte("a")}} {
			if err := (&Out{inPlace: true}).Change(image(t, in), patches[0], p); err == nil {
				t.Errorf("it wrote %d bytes at %d", len(p.Data), p.At)
			}
			if string(tooltest.Read(t, in)) != before {
				t.Fatal("the image changed")
			}
		}
	})
}

func TestCreate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new")
	broken := errors.New("broken")
	err := Create(t.Context(), path, func(w io.Writer) error {
		if _, err := io.WriteString(w, "half"); err != nil {
			return err
		}
		return broken
	})
	if !errors.Is(err, broken) {
		t.Error(err)
	}
	tooltest.NotThere(t, path)
	whole := func(w io.Writer) error { _, err := io.WriteString(w, "whole"); return err }
	if err := Create(t.Context(), path, whole); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(tooltest.Read(t, path), []byte("whole")) {
		t.Error("it is not whole")
	}
}

func TestOpenRefusesWhatIsNoFile(t *testing.T) {
	if _, err := Open(t.Context(), t.TempDir()); err == nil {
		t.Error("it opened a directory")
	}
}

func TestMode(t *testing.T) {
	for want, m := range map[string]fs.FileMode{
		"-rw-r-----": 0o640,
		"drwxrwxrwt": fs.ModeDir | fs.ModeSticky | 0o777,
		"d--------T": fs.ModeDir | fs.ModeSticky,
		"lrwxrwxrwx": fs.ModeSymlink | 0o777,
		"-rwsr-Sr-x": fs.ModeSetuid | fs.ModeSetgid | 0o745,
		"crw-------": fs.ModeDevice | fs.ModeCharDevice | 0o600,
		"brw-------": fs.ModeDevice | 0o600,
		"p---------": fs.ModeNamedPipe,
		"s---------": fs.ModeSocket,
		"?---------": fs.ModeIrregular,
	} {
		if got := Mode(m); got != want {
			t.Errorf("%v is written %s, want %s", m, got, want)
		}
	}
}

// ended is a context that ends once do was called.
func ended(t *testing.T) (ctx context.Context, do func()) {
	t.Helper()
	return context.WithCancel(t.Context())
}

// A signal in the midst of what one call reads or writes ends it at the next step.
func TestStepsOfAnImage(t *testing.T) {
	ctx, end := ended(t)
	path := tooltest.File(t, make([]byte, step+1))
	i, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer i.Close()
	b := make([]byte, step+1)
	if n, err := i.ReadAt(b, 0); n != step+1 || err != nil {
		t.Errorf("it read %d bytes, %v", n, err)
	}
	if n, err := i.ReadAt(b, 1); n != step || !errors.Is(err, io.EOF) {
		t.Errorf("at the end it read %d bytes, %v", n, err)
	}
	var wrote bytes.Buffer
	w := until{ctx, writer(func(b []byte) (int, error) { end(); return wrote.Write(b) })}
	if n, err := w.Write(b); n != step || wrote.Len() != step || !errors.Is(err, context.Canceled) {
		t.Errorf("it wrote %d bytes, %v", n, err)
	}
	for name, read := range map[string]func() (int, error){
		"Read": func() (int, error) { return i.Read(b) }, "ReadAt": func() (int, error) { return i.ReadAt(b, 0) },
	} {
		if n, err := read(); n != 0 || !errors.Is(err, context.Canceled) {
			t.Errorf("%s read %d bytes, %v", name, n, err)
		}
	}
}

type writer func([]byte) (int, error)

func (w writer) Write(b []byte) (int, error) { return w(b) }

// A signal that comes when all is written still leaves everything as it was.
func TestInterruptedAtTheEnd(t *testing.T) {
	for name, do := range map[string]func(ctx context.Context, end func(), i *Image) error{
		"Create": func(ctx context.Context, end func(), i *Image) error {
			return Create(ctx, i.Name()+".new", func(io.Writer) error { end(); return nil })
		},
		"CreateFile": func(ctx context.Context, end func(), i *Image) error {
			return CreateFile(ctx, i.Name()+".new", func(*os.File) error { end(); return nil })
		},
		"in place": func(_ context.Context, end func(), i *Image) error {
			return (&Out{inPlace: true}).Behind(i, 1, func(io.Writer) error { end(); return nil })
		},
		"Unpack": func(ctx context.Context, end func(), i *Image) error {
			return Unpack(ctx, i.Name()+".new", func(d *Dir) error {
				err := d.File("a", 0o600, text("a"))
				end()
				return err
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, end := ended(t)
			in := tooltest.File(t, []byte("0123"))
			i, err := Open(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			defer i.Close()
			if err := do(ctx, end, i); !errors.Is(err, context.Canceled) {
				t.Errorf("it ended with %v", err)
			}
			if all, err := os.ReadDir(filepath.Dir(in)); err != nil || len(all) != 1 || string(tooltest.Read(t, in)) != "0123" {
				t.Errorf("it left %v, %v", all, err)
			}
		})
	}
}

// What a command prints after a signal could lack what it could not read any more.
func TestPrintsNothingAfterASignal(t *testing.T) {
	ctx, end := ended(t)
	c := &cobra.Command{Use: "do", Short: "Do it", RunE: func(c *cobra.Command, _ []string) error {
		if _, err := io.WriteString(c.OutOrStdout(), "before"); err != nil {
			return err
		}
		end()
		return Print(c, "after")
	}}
	var out, errs bytes.Buffer
	code := program.Run(ctx, New("fake", "Fake", "Fake.", c), []string{"do"}, &out, &errs)
	if code != exitcode.Interrupted || out.String() != "before" {
		t.Errorf("it ended with %d and printed %q, and said %s", code, out.String(), errs.String())
	}
}
