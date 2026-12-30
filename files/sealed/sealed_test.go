// SPDX-License-Identifier: BSD-3-Clause

package sealed_test

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/sineferro/libhootl/files/bounded"
	"github.com/sineferro/libhootl/files/sealed"
)

var format = sealed.Format{Program: "lamp", Kind: "Snapshot", Version: 12, Most: 200}

const (
	body  = "{\"on\":true}\n\nand more"
	whole = "lamp Snapshot 12 74d7dcfc749f8721c68609d4ce4c1f983e6fee955b73a0c35bc0a6022f63637e\n" + body
)

func giving(text string) func() ([]byte, error) {
	return func() ([]byte, error) { return []byte(text), nil }
}

func put(t testing.TB, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func has(t *testing.T, path, want string) {
	t.Helper()
	if b, err := os.ReadFile(path); err != nil || string(b) != want {
		t.Errorf("the file has %q, %v, want %q", b, err, want)
	}
}

func TestWritten(t *testing.T) {
	for name, write := range map[string]func(string, func() ([]byte, error)) error{
		"New": format.New, "Replace": format.Replace,
	} {
		for _, text := range []string{body, ""} {
			path := filepath.Join(t.TempDir(), "state")
			if err := write(path, giving(text)); err != nil {
				t.Fatal(name, err)
			}
			has(t, path, fmt.Sprintf("lamp Snapshot 12 %x\n%s", sha256.Sum256([]byte(text)), text))
			if is, err := os.Stat(path); err != nil || is.Mode().Perm() != 0o600 {
				t.Errorf("%s: %v, %v", name, is.Mode(), err)
			}
			if b, err := format.Read(path); err != nil || string(b) != text {
				t.Errorf("%s: it reads as %q, %v", name, b, err)
			}
		}
	}
}

// Files that were saved are read by every later release, so what is before the state is held to its bytes.
func TestLine(t *testing.T) {
	path := put(t, whole)
	if b, err := format.Read(path); err != nil || string(b) != body {
		t.Errorf("%q, %v", b, err)
	}
}

func TestOneThatIsThere(t *testing.T) {
	path := put(t, "other")
	if err := format.New(path, func() ([]byte, error) {
		t.Error("a state is taken for nothing")
		return nil, nil
	}); !errors.Is(err, fs.ErrExist) {
		t.Error("New gives", err)
	}
	has(t, path, "other")
	if err := format.Replace(path, giving(body)); err != nil {
		t.Error("Replace gives", err)
	}
	has(t, path, whole)
}

func TestNothingIsWritten(t *testing.T) {
	refused := errors.New("not now")
	big := strings.Repeat("a", int(format.Most))
	for name, write := range map[string]func(string, func() ([]byte, error)) error{
		"New": format.New, "Replace": format.Replace,
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "state")
		if err := write(path, func() ([]byte, error) { return []byte(body), refused }); err != refused {
			t.Errorf("%s: a state that is refused gives %v", name, err)
		}
		if err := write(path, giving(big)); !errors.Is(err, bounded.ErrTooLong) || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: a state that could not be read again gives %v", name, err)
		}
		if err := write(filepath.Join(dir, "none", "state"), func() ([]byte, error) {
			t.Errorf("%s: a state is taken where no file can be made", name)
			return nil, nil
		}); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: where there is no directory it gives %v", name, err)
		}
		if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
			t.Errorf("%s: it leaves %v, %v", name, left, err)
		}
	}
}

// The limit is that of the whole file, for who writes it and who reads it alike.
func TestLimit(t *testing.T) {
	exact := format
	exact.Most = int64(len(whole))
	path := filepath.Join(t.TempDir(), "state")
	if err := exact.New(path, giving(body)); err != nil {
		t.Fatal(err)
	}
	if b, err := exact.Read(path); err != nil || string(b) != body {
		t.Errorf("a file as long as it may be reads as %q, %v", b, err)
	}
	exact.Most--
	if err := exact.Replace(path, giving(body)); !errors.Is(err, bounded.ErrTooLong) {
		t.Error("one byte more is written:", err)
	}
	if _, err := exact.Read(path); !errors.Is(err, bounded.ErrTooLong) {
		t.Error("one byte more is read:", err)
	}
}

func TestWrongFile(t *testing.T) {
	long := strings.Repeat("a", 2*int(format.Most))
	line, _, _ := strings.Cut(whole, "\n")
	none := sealedText("")
	for name, c := range map[string]struct {
		text string
		want error
	}{
		"empty":                               {"", sealed.ErrOther},
		"something else":                      {"{}\n", sealed.ErrOther},
		"something else that is long":         {long, sealed.ErrOther},
		"of another program":                  {"l" + whole, sealed.ErrOther},
		"of another kind":                     {strings.Replace(whole, "Snapshot", "Kept", 1), sealed.ErrOther},
		"of a kind that begins as this one":   {strings.Replace(whole, "Snapshot", "Snapshots", 1), sealed.ErrOther},
		"of another version":                  {strings.Replace(whole, " 12 ", " 13 ", 1), sealed.ErrVersion},
		"of another version, long":            {strings.Replace(whole, " 12 ", " 1 ", 1) + long, sealed.ErrVersion},
		"of a version with another line":      {"lamp Snapshot 13 a new sum\n", sealed.ErrVersion},
		"of this version as nobody writes it": {strings.Replace(whole, " 12 ", " 012 ", 1), sealed.ErrVersion},
		"cut in its version":                  {"lamp Snapshot 1", sealed.ErrDamaged},
		"cut in its digest":                   {line[:len(line)-1], sealed.ErrDamaged},
		"the line alone":                      {line + "\n", sealed.ErrDamaged},
		"with nothing in it, and cut":         {none[:len(none)-1], sealed.ErrDamaged},
		"a letter changed":                    {strings.Replace(whole, "true", "trua", 1), sealed.ErrDamaged},
		"a byte more":                         {whole + "\n", sealed.ErrDamaged},
		"its digest in capitals":              {line[:17] + strings.ToUpper(line[17:]) + "\n" + body, sealed.ErrDamaged},
		"too long":                            {whole + long, bounded.ErrTooLong},
	} {
		t.Run(name, func(t *testing.T) {
			path := put(t, c.text)
			b, err := format.Read(path)
			if b != nil || !errors.Is(err, c.want) || !strings.Contains(err.Error(), path) {
				t.Errorf("it gives %q, %v, want %v", b, err, c.want)
			}
			for _, other := range []error{sealed.ErrOther, sealed.ErrVersion, sealed.ErrDamaged, bounded.ErrTooLong} {
				if other != c.want && errors.Is(err, other) {
					t.Errorf("%v is %v too", err, other)
				}
			}
		})
	}
}

func sealedText(text string) string {
	return fmt.Sprintf("lamp Snapshot 12 %x\n%s", sha256.Sum256([]byte(text)), text)
}

func TestEveryCut(t *testing.T) {
	for n := range len(whole) {
		_, err := format.Read(put(t, whole[:n]))
		want := sealed.ErrDamaged
		if n < len("lamp Snapshot ") {
			want = sealed.ErrOther
		}
		if !errors.Is(err, want) {
			t.Errorf("cut to %d bytes it gives %v, want %v", n, err, want)
		}
	}
}

func TestNoFileToRead(t *testing.T) {
	if _, err := format.Read(filepath.Join(t.TempDir(), "none")); !errors.Is(err, fs.ErrNotExist) ||
		errors.Is(err, sealed.ErrOther) {
		t.Error("one that is not there gives", err)
	}
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{fifo, "/dev/zero", t.TempDir()} {
		if _, err := format.Read(path); !errors.Is(err, sealed.ErrOther) || !errors.Is(err, bounded.ErrNotRegular) ||
			strings.Count(err.Error(), path) != 1 {
			t.Errorf("%s gives %v", path, err)
		}
	}
}

// What is read is, byte for byte, what would be written of it.
func FuzzRead(f *testing.F) {
	for _, text := range []string{whole, sealedText(""), "", "lamp Snapshot 12 ", "lamp Snapshot 1", whole[:len(whole)-1]} {
		f.Add([]byte(text))
	}
	f.Fuzz(func(t *testing.T, text []byte) {
		b, err := format.Read(put(t, string(text)))
		if err != nil {
			if b != nil {
				t.Errorf("%q beside %v", b, err)
			}
			return
		}
		if !bytes.Equal(text, []byte(sealedText(string(b)))) {
			t.Errorf("%q reads as %q", text, b)
		}
	})
}
