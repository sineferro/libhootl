// SPDX-License-Identifier: BSD-3-Clause

package wholefile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// watch replaces sync until the test ends. It returns the calls, each with the names that were in the directory at that moment.
// A call for the file gives ofFile, and one for the directory ofDir.
func watch(t *testing.T, dir string, ofFile, ofDir error) *[]string {
	t.Helper()
	was := sync
	t.Cleanup(func() { sync = was })
	var calls []string
	sync = func(f *os.File) error {
		is, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		names, err := filepath.Glob(filepath.Join(dir, "*"))
		if err != nil {
			t.Fatal(err)
		}
		for i := range names {
			names[i] = filepath.Base(names[i])
		}
		what, gives := "file", ofFile
		if is.IsDir() {
			what, gives = "directory", ofDir
		} else if is.Size() != int64(len("text")) {
			t.Errorf("the file has %d bytes when it is written to the disk", is.Size())
		}
		calls = append(calls, fmt.Sprintf("%s with %q", what, names))
		if gives != nil {
			return &fs.PathError{Op: "sync", Path: f.Name(), Err: gives}
		}
		return was(f)
	}
	return &calls
}

// A loss of power cannot be tested, so the test sees that the text is on the disk before the file has its name, and the name
// before the function returns.
func TestWhatIsOnTheDisk(t *testing.T) {
	before, after := `file with [".file.tmp"]`, `directory with ["file"]`
	linked := `directory with [".file.tmp" "file"]`
	for _, c := range []struct {
		name          string
		put           func(string, func(*os.File) error) error
		ofFile, ofDir error
		calls         []string
		want          error
		there         bool
	}{
		{"new", New, nil, nil, []string{before, linked}, nil, true},
		{"replace", Replace, nil, nil, []string{before, after}, nil, true},
		{"the file fails", Replace, syscall.EIO, nil, []string{before}, syscall.EIO, false},
		{"the file is not supported", Replace, syscall.EINVAL, nil, []string{before}, syscall.EINVAL, false},
		{"the directory of a new one fails", New, nil, syscall.EIO, []string{before, linked}, syscall.EIO, false},
		{"the directory fails", Replace, nil, syscall.EIO, []string{before, after}, syscall.EIO, true},
		{"the directory is full", Replace, nil, syscall.ENOSPC, []string{before, after}, syscall.ENOSPC, true},
		{"a directory gives EINVAL", New, nil, syscall.EINVAL, []string{before, linked}, nil, true},
		{"a directory gives ENOTSUP", Replace, nil, syscall.ENOTSUP, []string{before, after}, nil, true},
		{"a directory gives ENOSYS", Replace, nil, syscall.ENOSYS, []string{before, after}, nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			calls := watch(t, dir, c.ofFile, c.ofDir)
			err := c.put(filepath.Join(dir, "file"), func(f *os.File) error { _, err := f.WriteString("text"); return err })
			if !errors.Is(err, c.want) {
				t.Errorf("it gives %v", err)
			}
			if !slices.Equal(*calls, c.calls) {
				t.Errorf("it writes to the disk %q, want %q", *calls, c.calls)
			}
			all, err := os.ReadDir(dir)
			if err != nil || (len(all) == 1 && all[0].Name() == "file") != c.there || !c.there && len(all) > 0 {
				t.Errorf("the directory has %v, %v", all, err)
			}
		})
	}
}

// The names of files that others renamed are written by themselves. Only a file system that cannot do that is no failure.
func TestSyncDir(t *testing.T) {
	for _, c := range []struct{ gives, want error }{{nil, nil}, {syscall.EINVAL, nil}, {syscall.ENOTSUP, nil},
		{syscall.EIO, syscall.EIO}} {
		dir := t.TempDir()
		calls := watch(t, dir, nil, c.gives)
		if err := os.Mkdir(filepath.Join(dir, "renamed"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := SyncDir(dir); !errors.Is(err, c.want) {
			t.Errorf("where the disk gives %v it gives %v", c.gives, err)
		}
		if want := []string{`directory with ["renamed"]`}; !slices.Equal(*calls, want) {
			t.Errorf("it writes to the disk %q, want %q", *calls, want)
		}
	}
	if err := SyncDir(filepath.Join(t.TempDir(), "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no directory gives %v", err)
	}
}

func TestErrorsInARootHideItsPath(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, c := range [][2]error{{syscall.EIO, nil}, {nil, syscall.EIO}} {
		t.Run(fmt.Sprint(c), func(t *testing.T) {
			watch(t, dir, c[0], c[1])
			err := ReplaceIn(root, "file", func(f *os.File) error { _, err := f.WriteString("text"); return err })
			if !errors.Is(err, syscall.EIO) || strings.Contains(err.Error(), dir) {
				t.Errorf("it gives %v", err)
			}
		})
	}
}
