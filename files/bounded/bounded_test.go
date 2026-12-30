// SPDX-License-Identifier: BSD-3-Clause

package bounded_test

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/sineferro/libhootl/files/bounded"
)

func TestRead(t *testing.T) {
	broken := errors.New("broken")
	for _, c := range []struct {
		name string
		r    io.Reader
		most int64
		want string
		err  error
	}{
		{"shorter", strings.NewReader("four"), 5, "four", nil},
		{"as long as it may be", strings.NewReader("fives"), 5, "fives", nil},
		{"one byte longer", strings.NewReader("sixsix"), 5, "", bounded.ErrTooLong},
		{"in single bytes, and too long", iotest.OneByteReader(strings.NewReader("sixsix")), 5, "", bounded.ErrTooLong},
		{"nothing, where nothing may be", strings.NewReader(""), 0, "", nil},
		{"something, where nothing may be", strings.NewReader("a"), 0, "", bounded.ErrTooLong},
		{"no limit to speak of", strings.NewReader("four"), math.MaxInt64, "four", nil},
		{"a limit below nothing", strings.NewReader(""), -2, "", bounded.ErrTooLong},
		{"cut off", io.MultiReader(strings.NewReader("fo"), iotest.ErrReader(broken)), 5, "", broken},
		{"cut off where it may end", io.MultiReader(strings.NewReader("fives"), iotest.ErrReader(broken)), 5, "", broken},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, err := bounded.Read(c.r, c.most)
			if string(b) != c.want || !errors.Is(err, c.err) || (b == nil) != (c.err != nil) {
				t.Errorf("it gives %q, %v, want %q, %v", b, err, c.want, c.err)
			}
		})
	}
}

// An endless input is read only one byte past the limit.
func TestReadStops(t *testing.T) {
	r := &endless{}
	_, err := bounded.Read(r, 1000)
	if !errors.Is(err, bounded.ErrTooLong) || r.gave != 1001 {
		t.Errorf("it gives %v after %d bytes", err, r.gave)
	}
	if err == nil || !strings.Contains(err.Error(), "1000 bytes") {
		t.Errorf("%v does not tell the limit", err)
	}
}

type endless struct{ gave int }

func (e *endless) Read(b []byte) (int, error) {
	e.gave += len(b)
	return len(b), nil
}

func TestFile(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	pipe, sock := at("pipe"), at("sock")
	for _, err := range []error{
		os.WriteFile(at("fives"), []byte("fives"), 0o600),
		os.Symlink("fives", at("link")),
		os.Symlink("pipe", at("pipelink")),
		syscall.Mkfifo(pipe, 0o600),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir) // the path of a socket has to be short
	l, err := net.Listen("unix", "sock")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, c := range []struct {
		name, path string
		most       int64
		want       string
		err        error
	}{
		{"a file", at("fives"), 5, "fives", nil},
		{"a link to one", at("link"), 5, "fives", nil},
		{"too long", at("fives"), 4, "", bounded.ErrTooLong},
		{"none", at("none"), 5, "", fs.ErrNotExist},
		{"a pipe that nobody writes to", pipe, 5, "", bounded.ErrNotRegular},
		{"a link to one", at("pipelink"), 5, "", bounded.ErrNotRegular},
		{"a socket", sock, 5, "", bounded.ErrNotRegular},
		{"a directory", dir, 5, "", bounded.ErrNotRegular},
		{"a device", "/dev/zero", 5, "", bounded.ErrNotRegular},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, err := bounded.File(c.path, c.most)
			if string(b) != c.want || !errors.Is(err, c.err) {
				t.Fatalf("it gives %q, %v, want %q, %v", b, err, c.want, c.err)
			}
			if err == nil {
				return
			}
			var of *fs.PathError
			if !errors.As(err, &of) || of.Path != c.path {
				t.Fatalf("the error %v is not one of the path", err)
			}
			if strings.Contains(of.Err.Error(), c.path) {
				t.Errorf("without its path the error is %q", of.Err)
			}
		})
	}
}

// A pipe must not even be opened, because a program that writes to it would take that for its reader.
func TestFileLeavesAPipeAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	writes := make(chan error, 1)
	go func() {
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err == nil {
			_, err = f.WriteString("text")
			f.Close()
		}
		writes <- err
	}()
	for range 100 {
		if _, err := bounded.File(path, 5); !errors.Is(err, bounded.ErrNotRegular) {
			t.Fatalf("it gives %v", err)
		}
	}
	b, err := os.ReadFile(path)
	if werr := <-writes; string(b) != "text" || err != nil || werr != nil {
		t.Errorf("another reader has %q, %v, and the writer %v", b, err, werr)
	}
}

// The path may lead to a pipe just after it led to a file.
func TestFileThatTurnsIntoAPipe(t *testing.T) {
	dir := t.TempDir()
	path, pipe, link := filepath.Join(dir, "file"), filepath.Join(dir, "pipe"), filepath.Join(dir, "link")
	err := errors.Join(os.WriteFile(path, []byte("text"), 0o600), syscall.Mkfifo(pipe, 0o600), os.Symlink(path, link))
	if err != nil {
		t.Fatal(err)
	}
	stop, swapped := make(chan struct{}), make(chan error, 1)
	go func() {
		next := filepath.Join(dir, "next")
		for i := 0; ; i++ {
			select {
			case <-stop:
				swapped <- nil
				return
			default:
			}
			if err := errors.Join(os.Symlink([]string{pipe, path}[i%2], next), os.Rename(next, link)); err != nil {
				swapped <- err
				return
			}
		}
	}()
	for range 5000 {
		if b, err := bounded.File(link, 4); string(b) != "text" && !errors.Is(err, bounded.ErrNotRegular) {
			t.Errorf("it gives %q, %v", b, err)
			break
		}
	}
	close(stop)
	if err := <-swapped; err != nil {
		t.Error(err)
	}
}

func TestOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := bounded.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if b, err := bounded.Read(f, 4); string(b) != "text" || err != nil {
		t.Errorf("it reads %q, %v", b, err)
	}
}

func FuzzRead(f *testing.F) {
	for _, text := range []string{"", "four", "fives", "sixsix"} {
		for _, most := range []int64{-1, 0, 5, math.MaxInt64} {
			f.Add([]byte(text), most)
		}
	}
	f.Fuzz(func(t *testing.T, text []byte, most int64) {
		b, err := bounded.Read(iotest.HalfReader(bytes.NewReader(text)), most)
		if int64(len(text)) > most {
			if b != nil || !errors.Is(err, bounded.ErrTooLong) {
				t.Errorf("%d bytes of at most %d give %d bytes, %v", len(text), most, len(b), err)
			}
		} else if !bytes.Equal(b, text) || err != nil {
			t.Errorf("%d bytes of at most %d give %d bytes, %v", len(text), most, len(b), err)
		}
	})
}
