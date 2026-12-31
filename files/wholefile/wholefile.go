// SPDX-License-Identifier: BSD-3-Clause

// Package wholefile writes a file completely or not at all, even if the program is killed or the computer loses power while it
// writes. Once a function here has returned nil, the file also survives a loss of power, unless the file system cannot write a
// directory to the disk on request. Only its owner can read the file.
//
// Each call reads the names in the directory, and waits for the disk. If a file need not survive a loss of power, os.Rename is
// enough, and faster.
package wholefile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// New makes a new file with what write writes. If the file exists, New leaves it as it is and returns an error that wraps
// fs.ErrExist.
//
// The file that write gets is empty and open for writing only. Write may use all of it, for example Truncate and WriteAt to leave
// holes. It must not close, rename or remove the file, nor keep it after it returns.
//
// If the file cannot be made, write is not called. If write fails, New returns its error unchanged, and makes no file. A program
// that is killed during the call leaves a temporary file behind: see Temp.
//
// New needs a file system with hard links. On one without them, such as FAT, it calls write and then returns an error. Replace
// works there.
func New(path string, write func(*os.File) error) error { return at(path, true, write) }

// Replace is like New, but replaces the file if it exists. If two callers replace a file at once, the later one wins, and the
// file is never a mixture. If path is a symbolic link, Replace replaces the link with a file. What the link led to stays as it
// was.
func Replace(path string, write func(*os.File) error) error { return at(path, false, write) }

// NewIn is New for a name inside root. It never writes outside of root. Its own errors contain the name, but not the path of
// root. An error of the *os.File that write gets contains the whole path.
func NewIn(root *os.Root, name string, write func(*os.File) error) error {
	return put(root, name, true, write)
}

// ReplaceIn is Replace for a name inside root. It never writes outside of root. Its errors are like those of NewIn.
func ReplaceIn(root *os.Root, name string, write func(*os.File) error) error {
	return put(root, name, false, write)
}

// SyncDir writes the names in the directory dir to the disk, so that files which the caller itself renamed there keep them after
// a loss of power. That is for several files that change together, whose contents are on the disk already: New and Replace do it
// for theirs. A file system that cannot do it is no error.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return syncNames(d)
}

// Temp returns the name of the temporary file that this package writes first, in the same directory as name. If several callers
// write name at once, the others add a number, as in .name.tmp1. Do not use such names for anything else: every New or Replace of
// name first removes all of these files that no running writer holds. On a file system without locks, and in a
// browser, nobody can tell, and they stay.
func Temp(name string) string {
	dir, base := filepath.Split(name)
	return dir + temp(base, 0)
}

func temp(name string, n int) string {
	end := ".tmp"
	if n > 0 {
		end += strconv.Itoa(n)
	}
	if most := maxName - len(".") - len(end); len(name) > most {
		name = strings.ToValidUTF8(name[:most], "") // because some systems refuse half a character
	}
	return "." + name + end
}

// maxName is the most bytes that a file name may have. The name of the temporary file has to fit too.
const maxName = 255

func at(path string, fresh bool, write func(*os.File) error) error {
	dir, name := filepath.Split(path)
	root, err := os.OpenRoot(filepath.Clean(dir))
	if err != nil {
		return err
	}
	defer root.Close()
	var wrote error
	err = put(root, name, fresh, func(f *os.File) error {
		wrote = write(f)
		return wrote
	})
	if err != nil && wrote == nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return err
}

func put(root *os.Root, name string, fresh bool, write func(*os.File) error) error {
	sub, name := filepath.Split(name)
	dir, err := root.OpenRoot(filepath.Clean(sub))
	if err != nil {
		return err
	}
	defer dir.Close()
	// Look first, so that a bad name is refused before write is called.
	if _, err := dir.Lstat(name); err == nil && fresh {
		return &fs.PathError{Op: "create", Path: name, Err: fs.ErrExist}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	d, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	if err := clean(dir, d, name); err != nil {
		return err
	}
	f, beside, err := begin(dir, name)
	if err != nil {
		return err
	}
	defer f.Close() // last, because its lock keeps other writers away from the file
	renamed := false
	defer func() {
		if !renamed {
			_ = dir.Remove(beside)
		}
	}()
	if err := write(f); err != nil {
		return err
	}
	if err := sync(f); err != nil {
		return fmt.Errorf("sync %s: %w", name, cause(err))
	}
	if !fresh {
		if err := dir.Rename(beside, name); err != nil {
			return err
		}
		renamed = true
		return syncNames(d)
	}
	if err := dir.Link(beside, name); err != nil {
		return err
	}
	if err := syncNames(d); err != nil {
		_ = dir.Remove(name) // the caller is told that there is no file, so there must be none
		return err
	}
	return nil
}

// clean removes the temporary files of name that killed programs left. d is dir, open for reading. A file that cannot be removed
// stays, because the writer can take another name.
func clean(dir *os.Root, d *os.File, name string) error {
	var found []string
	for {
		some, err := d.Readdirnames(256)
		for _, at := range some {
			if isTemp(at, name) {
				found = append(found, at)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read the directory of %s: %w", name, cause(err))
		}
	}
	for _, at := range found {
		remove(dir, at)
	}
	return nil
}

func isTemp(at, name string) bool {
	end := strings.LastIndex(at, ".tmp")
	if end < 0 {
		return false
	}
	n, _ := strconv.Atoi(at[end+len(".tmp"):])
	return at == temp(name, n)
}

// remove removes a temporary file unless a running writer holds it. The file is never reused, because New may already have linked
// it to its final name.
func remove(dir *os.Root, at string) {
	f, err := dir.OpenFile(at, os.O_WRONLY|atOnce, 0)
	if err != nil {
		return
	}
	defer f.Close()
	if lock(f) == nil {
		if same, err := still(dir, at, f); same && err == nil {
			_ = dir.Remove(at)
		}
	}
}

// begin makes the temporary file and locks it for as long as it is open. The lock tells other writers that the file is in use.
func begin(dir *os.Root, name string) (*os.File, string, error) {
	for n := 0; ; {
		at := temp(name, n)
		f, err := dir.OpenFile(at, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			n++
			continue
		}
		if err != nil {
			return nil, "", err
		}
		if !errors.Is(lock(f), syscall.EWOULDBLOCK) { // any other error means that the file system has no locks
			same, err := still(dir, at, f)
			if same {
				return f, at, nil
			}
			if err != nil {
				f.Close()
				return nil, "", err
			}
		}
		f.Close() // another writer took it for an abandoned file before it was locked
	}
}

// still reports whether f is still the file of that name. Nobody removes the file once it is locked, so the answer then holds.
func still(dir *os.Root, at string, f *os.File) (bool, error) {
	named, err := dir.Lstat(at)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	is, err := f.Stat()
	if err != nil {
		return false, cause(err)
	}
	return is.Mode().IsRegular() && os.SameFile(is, named), nil
}

// sync is a variable so that a test can see that it is called, and let it fail.
var sync = (*os.File).Sync

// syncNames writes the names in a directory to the disk, so that they too survive a loss of power. Some file systems cannot do
// that for a directory, and answer EINVAL or that it is not supported. No caller could change that, so it is no error.
func syncNames(d *os.File) error {
	err := sync(d)
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, errors.ErrUnsupported) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("sync the directory: %w", cause(err))
	}
	return nil
}

// cause drops the path from an error of a file, because it contains the path of the root.
func cause(err error) error {
	if at, is := errors.AsType[*fs.PathError](err); is {
		return at.Err
	}
	return err
}
