// SPDX-License-Identifier: BSD-3-Clause

package tool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/sineferro/libhootl/cli/exitcode"
)

// MaxUnpacked is how much may come out of an image, as a damaged one can seem to be without end.
const MaxUnpacked = 16 << 30

// Dir is a new directory that what is in an image is written into. Nothing is written outside of it, whatever the names and the
// links in the image say. Only the owner may write in it, and owners and times are not kept.
type Dir struct {
	ctx  context.Context
	root *os.Root
	left int64
	// Skipped counts what cannot be made without privileges, such as devices.
	Skipped int
	// Orphans are the names whose directory had no entry before them. A kernel leaves these out.
	Orphans []string
	made    map[string]bool // the directories that were made for them
}

// Unpack makes a directory that has what fill puts into it. If fill fails, there is none.
func Unpack(ctx context.Context, at string, fill func(*Dir) error) error {
	at = filepath.Clean(at)
	if _, err := os.Lstat(at); err == nil {
		return &fs.PathError{Op: "create", Path: at, Err: fs.ErrExist}
	}
	beside, err := os.MkdirTemp(filepath.Dir(at), "."+filepath.Base(at)+".tmp")
	if err != nil {
		return err
	}
	defer os.RemoveAll(beside) // there is nothing of that name if all went well
	root, err := os.OpenRoot(beside)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := fill(&Dir{ctx: ctx, root: root, left: MaxUnpacked, made: map[string]bool{}}); err != nil {
		return err
	}
	if err := os.Chmod(beside, 0o755); err != nil { //nolint:gosec // as mkdir makes one
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(beside, at)
}

// theirs gives an error that the image causes the code for that. Those of the disk are the user's.
func theirs(err error) error {
	for _, disk := range []error{syscall.ENOSPC, syscall.EDQUOT, syscall.EIO, syscall.EROFS, syscall.EACCES, syscall.EPERM} {
		if errors.Is(err, disk) {
			return err
		}
	}
	return exitcode.Findings.Of(err)
}

// clean returns the name of an entry as one below the directory.
func clean(name string) (string, error) {
	if slices.Contains(strings.Split(name, "/"), "..") {
		return "", exitcode.Findings.Of(fmt.Errorf("the name %s leads out of the directory", Text(name)))
	}
	return strings.TrimPrefix(path.Clean("/"+name), "/"), nil
}

// place returns the clean name, below which nothing is that would be in the way. A later entry of a name counts, as in a kernel.
func (d *Dir) place(name string) (string, error) {
	name, err := clean(name)
	if err != nil {
		return "", err
	}
	if name == "" {
		return "", exitcode.Findings.Of(errors.New("the root is no directory"))
	}
	if err := d.parent(name); err != nil {
		return "", err
	}
	if err := d.root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", theirs(err)
	}
	return name, nil
}

// parent makes the directory that a name is in, if no entry did.
func (d *Dir) parent(name string) error {
	dir := path.Dir(name)
	for at := dir; at != "." && !d.made[at]; at = path.Dir(at) {
		if _, err := d.root.Stat(at); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		d.made[at] = true
	}
	if d.made[dir] {
		d.Orphans = append(d.Orphans, name)
	}
	return theirs(d.root.MkdirAll(dir, 0o755))
}

// Mkdir makes a directory, also in the place of something else, or gives one that is there the mode.
func (d *Dir) Mkdir(name string, mode fs.FileMode) error {
	name, err := clean(name)
	if err != nil || name == "" {
		return err
	}
	if err := d.parent(name); err != nil {
		return err
	}
	if !d.made[path.Dir(name)] {
		delete(d.made, name)
	}
	is, err := d.root.Lstat(name)
	if err == nil && !is.IsDir() {
		err = d.root.Remove(name)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return theirs(err)
	}
	if err := d.root.MkdirAll(name, 0o755); err != nil {
		return theirs(err)
	}
	// Without these rights it could be neither filled nor removed.
	return theirs(d.root.Chmod(name, mode.Perm()|0o700))
}

// File makes a file with all of r in it. If there is a file of the name, that gets the data and the mode, under all names that
// it has.
func (d *Dir) File(name string, mode fs.FileMode, r io.Reader) error {
	if at, err := clean(name); err == nil && at != "" {
		if is, err := d.root.Lstat(at); err == nil && is.Mode().IsRegular() {
			return d.refill(at, mode, r)
		}
	}
	name, err := d.place(name)
	if err != nil {
		return err
	}
	f, err := d.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return theirs(err)
	}
	return d.fill(f, mode, r)
}

// fill writes all of r into a new or empty file, and closes it.
func (d *Dir) fill(f *os.File, mode fs.FileMode, r io.Reader) error {
	defer f.Close()
	n, err := io.Copy(until{d.ctx, f}, io.LimitReader(r, d.left+1))
	if d.left -= n; d.left < 0 {
		return fmt.Errorf("more than %d bytes come out of it", int64(MaxUnpacked))
	}
	if err != nil {
		return err
	}
	if err := f.Chmod(mode.Perm()); err != nil {
		return err
	}
	return f.Close()
}

// Symlink makes a link, which may lead anywhere. Nothing is written through one that leads out of the directory.
func (d *Dir) Symlink(target, name string) error {
	name, err := d.place(name)
	if err != nil {
		return err
	}
	return theirs(d.root.Symlink(target, name))
}

// Link gives a file another name.
func (d *Dir) Link(file, name string) error {
	file, err := clean(file)
	if err != nil {
		return err
	}
	if name, err = clean(name); err != nil || name == file {
		return err
	}
	if name, err = d.place(name); err != nil {
		return err
	}
	return theirs(d.root.Link(file, name))
}

// Fill gives a file other data, under all names that it has.
func (d *Dir) Fill(name string, r io.Reader) error {
	name, err := clean(name)
	if err != nil {
		return err
	}
	is, err := d.root.Lstat(name)
	if err != nil {
		return theirs(err)
	}
	if !is.Mode().IsRegular() {
		return exitcode.Findings.Of(fmt.Errorf("%s is no file any more", Text(name)))
	}
	return d.refill(name, is.Mode(), r)
}

func (d *Dir) refill(name string, mode fs.FileMode, r io.Reader) error {
	if err := d.root.Chmod(name, 0o600); err != nil { // it may be one that nobody may write
		return theirs(err)
	}
	f, err := d.root.OpenFile(name, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return theirs(err)
	}
	return d.fill(f, mode, r)
}
