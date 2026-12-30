// SPDX-License-Identifier: BSD-3-Clause

package bounded_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/sineferro/libhootl/files/bounded"
)

func TestFileIn(t *testing.T) {
	outside := t.TempDir()
	dir := filepath.Join(outside, "root")
	at := func(name string) string { return filepath.Join(dir, name) }
	for _, err := range []error{
		os.Mkdir(dir, 0o700),
		os.WriteFile(filepath.Join(outside, "secret"), []byte("fives"), 0o600),
		os.WriteFile(at("fives"), []byte("fives"), 0o600),
		os.Symlink("fives", at("link")),
		os.Symlink("../secret", at("out")),
		syscall.Mkfifo(at("pipe"), 0o600),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, c := range []struct {
		name string
		most int64
		want string
		err  error // nil with no want for any
	}{
		{"fives", 5, "fives", nil},
		{"link", 5, "fives", nil},
		{"fives", 4, "", bounded.ErrTooLong},
		{"none", 5, "", fs.ErrNotExist},
		{"pipe", 5, "", bounded.ErrNotRegular},
		{".", 5, "", bounded.ErrNotRegular},
		{"out", 5, "", nil},
		{"../secret", 5, "", nil},
	} {
		b, err := bounded.FileIn(root, c.name, c.most)
		if string(b) != c.want || (err == nil) != (c.want != "") || c.err != nil && !errors.Is(err, c.err) {
			t.Errorf("%s of at most %d gives %q, %v, want %q, %v", c.name, c.most, b, err, c.want, c.err)
		}
		if err == nil {
			continue
		}
		if of, is := errors.AsType[*fs.PathError](err); !is || of.Path != c.name || strings.Contains(err.Error(), outside) {
			t.Errorf("the error of %s is %v", c.name, err)
		}
	}
}
