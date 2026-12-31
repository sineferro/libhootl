// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/bits"
	"os"
	"path"
	"strings"
	"time"

	"github.com/diskfs/go-diskfs/backend"
	"github.com/diskfs/go-diskfs/filesystem"
	"github.com/diskfs/go-diskfs/filesystem/ext4"
	"github.com/diskfs/go-diskfs/filesystem/squashfs"

	"github.com/sineferro/libhootl/tools/internal/tool"
)

const (
	maxDepth   = 128     // directories within each other: a damaged one can have itself in it
	maxEntries = 4 << 20 // the entries of a file system
)

// guard calls f, which reads something with go-diskfs, and returns an error if that panics, as it does on some damaged images.
func guard(f func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("it is damaged, or of a kind that the reader does not know: %v", p)
		}
	}()
	return f()
}

// disk is a part of an image as go-diskfs wants it. Nothing is written to it.
type disk struct{ *io.SectionReader }

var _ backend.Storage = disk{}

func (disk) Close() error                            { return nil }
func (disk) Path() string                            { return "" }
func (disk) Sys() (*os.File, error)                  { return nil, backend.ErrNotSuitable }
func (disk) Writable() (backend.WritableFile, error) { return nil, backend.ErrIncorrectOpenMode }
func (d disk) Stat() (fs.FileInfo, error)            { return size(d.Size()), nil }

// older is an ext4 file system that may be without checksums. Its superblock then has no kind of checksum either, and go-diskfs
// takes only the one kind there is, also where it does not use it.
type older struct{ io.ReaderAt }

func (o older) ReadAt(b []byte, at int64) (int, error) {
	n, err := o.ReaderAt.ReadAt(b, at)
	if kind := 1024 + 0x175 - at; kind >= 0 && kind < int64(n) && b[kind] == 0 {
		b[kind] = 1
	}
	return n, err
}

// size is what there is to say of a disk.
type size int64

func (size) Name() string       { return "image" }
func (s size) Size() int64      { return int64(s) }
func (size) Mode() fs.FileMode  { return 0 }
func (size) ModTime() time.Time { return time.Time{} }
func (size) IsDir() bool        { return false }
func (size) Sys() any           { return nil }

// files is a file system in an image.
type files struct {
	filesystem.FileSystem
	kind string
	// dirty says that changes may be only in the journal, which is not looked at.
	dirty bool
}

// open opens the file system that is at the beginning of a part of an image.
func open(image *io.SectionReader) (*files, error) {
	b := make([]byte, 2048)
	if n, err := image.ReadAt(b, 0); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	} else if n < len(b) {
		clear(b[n:])
	}
	f := &files{}
	var used, over uint64 // the size of the file system
	var read func() (filesystem.FileSystem, error)
	switch {
	case string(b[:4]) == "hsqs":
		f.kind = "squashfs"
		used = binary.LittleEndian.Uint64(b[40:])
		if binary.LittleEndian.Uint16(b[20:]) == 5 {
			return nil, errors.New("the squashfs is compressed with lz4, which this program does not read")
		}
		read = func() (filesystem.FileSystem, error) { return squashfs.Read(disk{image}, image.Size(), 0, 0) }
	case binary.LittleEndian.Uint16(b[1080:]) == 0xef53:
		f.kind = "ext4"
		super := b[1024:]
		features := binary.LittleEndian.Uint32(super[96:])
		if features&0x40 == 0 {
			return nil, errors.New("it is ext2 or ext3, or an ext4 without extents, which this program does not read")
		}
		if features&0x8000 != 0 {
			return nil, errors.New("the ext4 has files within their inodes (inline_data), which this program does not read")
		}
		if inode := binary.LittleEndian.Uint16(super[88:]); inode < 160 {
			return nil, fmt.Errorf("the ext4 has an inode_size of %d, and this program reads no less than 160", inode)
		}
		f.dirty = features&4 != 0
		blocks := uint64(binary.LittleEndian.Uint32(super[4:]))
		if features&0x80 != 0 {
			blocks |= uint64(binary.LittleEndian.Uint32(super[336:])) << 32
		}
		over, used = bits.Mul64(blocks, 1024<<min(binary.LittleEndian.Uint32(super[24:]), 32))
		read = func() (filesystem.FileSystem, error) {
			return ext4.Read(disk{io.NewSectionReader(older{image}, 0, image.Size())}, image.Size(), 0, 0)
		}
	default:
		return nil, errors.New("there is neither a squashfs nor an ext4 file system")
	}
	if over > 0 || used > uint64(image.Size()) { //nolint:gosec // a size is not negative
		return nil, fmt.Errorf("the %s file system is cut short: there are %d bytes of it", f.kind, image.Size())
	}
	err := guard(func() (err error) {
		f.FileSystem, err = read()
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", f.kind, err)
	}
	return f, nil
}

// entry is a file, directory, link or something else in a file system.
type entry struct {
	path     string
	mode     fs.FileMode
	size     int64
	uid, gid uint32
	target   string
}

// dir returns what is in a directory, whose name is . for the root.
func (f *files) dir(name string) ([]entry, error) {
	var all []entry
	err := guard(func() error {
		in, err := f.ReadDir(name)
		if err != nil {
			return err
		}
		for _, one := range in {
			if one.Name() == "." || one.Name() == ".." {
				continue
			}
			if one.Name() == "" || strings.ContainsAny(one.Name(), "/\x00") {
				return fmt.Errorf("%s has an entry with the name %q", tool.Text(name), one.Name())
			}
			is, err := one.Info()
			if err != nil {
				return err
			}
			e := entry{path: path.Join(name, one.Name()), mode: is.Mode(), size: is.Size()}
			switch s := is.Sys().(type) {
			case *squashfs.StatT:
				e.uid, e.gid, e.target = s.UID, s.GID, s.LinkTarget
			case *ext4.StatT:
				e.uid, e.gid, e.target = s.UID, s.GID, s.LinkTarget
				// What ReadDir says has only the type.
				more, err := f.Stat(e.path)
				if err != nil {
					return err
				}
				e.mode |= more.Mode() &^ fs.ModeType
			}
			if e.target != "" {
				e.size = int64(len(e.target)) // a squashfs says 0
			}
			all = append(all, e)
		}
		return nil
	})
	return all, err
}

// walk calls visit for everything below a directory, for each directory before what is in it.
func (f *files) walk(name string, visit func(entry) error) error {
	left := maxEntries
	var down func(name string, depth int) error
	down = func(name string, depth int) error {
		all, err := f.dir(name)
		if err != nil {
			return err
		}
		if left -= len(all); left < 0 || depth > maxDepth {
			return fmt.Errorf("there is no end to what is in it: more than %d entries, or %d directories within each other",
				maxEntries, maxDepth)
		}
		for _, e := range all {
			if err := visit(e); err != nil {
				return err
			}
			if e.mode.IsDir() {
				if err := down(e.path, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return down(name, 1)
}

// clean returns a path as the file systems have it, without a / before it.
func clean(name string) string { return path.Join(".", path.Clean("/" + name)[1:]) }

// stat returns what is at a path. The links in it are not followed.
func (f *files) stat(name string) (entry, error) {
	at := entry{path: ".", mode: fs.ModeDir}
	if name == "." {
		return at, nil
	}
	for _, one := range strings.Split(name, "/") {
		all, err := []entry(nil), error(nil)
		if at.mode.IsDir() {
			all, err = f.dir(at.path)
		}
		if err != nil {
			return entry{}, err
		}
		want, found := path.Join(at.path, one), false
		for _, e := range all {
			if e.path == want {
				at, found = e, true
				break
			}
		}
		if !found {
			more := ""
			if at.target != "" {
				more = fmt.Sprintf(", and %s is a link to %s", tool.Text(at.path), tool.Text(at.target))
			}
			return entry{}, fmt.Errorf("there is no %s%s", tool.Text(want), more)
		}
	}
	return at, nil
}

// reader reads a file, and fails if it does not have the size that its directory says.
type reader struct {
	from io.Reader
	e    entry
	n    int64
}

func (f *files) open(e entry) (*reader, error) {
	r := &reader{e: e}
	err := guard(func() error {
		from, err := f.OpenFile(e.path, os.O_RDONLY)
		r.from = from
		return err
	})
	return r, err
}

func (r *reader) Read(b []byte) (n int, err error) {
	err = guard(func() (err error) {
		n, err = r.from.Read(b)
		return err
	})
	r.n += int64(n)
	if r.n > r.e.size || errors.Is(err, io.EOF) && r.n != r.e.size {
		return 0, fmt.Errorf("%s has %d bytes, and %d were read", tool.Text(r.e.path), r.e.size, r.n)
	}
	return n, err
}
