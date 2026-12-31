// SPDX-License-Identifier: BSD-3-Clause

package tool

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/files/bounded"
	"github.com/sineferro/libhootl/files/wholefile"
)

// Image is an image that is open for reading. Once its context has ended, reading fails, and so does all that is made of it.
type Image struct {
	ctx  context.Context
	f    *os.File
	Size int64
}

// Name returns the path of the image.
func (i *Image) Name() string { return i.f.Name() }

// Close closes the image.
func (i *Image) Close() error { return i.f.Close() }

func (i *Image) Read(b []byte) (int, error) {
	if err := i.ctx.Err(); err != nil {
		return 0, err
	}
	return i.f.Read(b[:min(len(b), step)])
}

// ReadAt is of io.ReaderAt.
func (i *Image) ReadAt(b []byte, at int64) (n int, err error) {
	for {
		if err := i.ctx.Err(); err != nil {
			return n, err
		}
		k, err := i.f.ReadAt(b[n:min(len(b), n+step)], at+int64(n))
		if n += k; err != nil || n == len(b) {
			return n, err
		}
	}
}

// Open opens the image of the flag --in, or another file that a command reads.
func Open(ctx context.Context, path string) (*Image, error) {
	f, err := bounded.Open(path)
	if err != nil {
		return nil, err
	}
	is, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Image{ctx, f, is.Size()}, nil
}

// File reads a file of at most most bytes.
func File(ctx context.Context, path string, most int64) ([]byte, error) {
	i, err := Open(ctx, path)
	if err != nil {
		return nil, err
	}
	defer i.Close()
	b, err := bounded.Read(i, most)
	if errors.Is(err, bounded.ErrTooLong) {
		err = &fs.PathError{Op: "read", Path: path, Err: err}
	}
	return b, err
}

// Part returns size bytes of the image from at on. If size is 0, it is all from there to the end.
func (i *Image) Part(at, size int64) (*io.SectionReader, error) {
	if at < 0 || size < 0 || at > i.Size || size > i.Size-at {
		return nil, fmt.Errorf("%s has %d bytes, and not %d from %d on", i.Name(), i.Size, size, at)
	}
	if size == 0 {
		size = i.Size - at
	}
	return io.NewSectionReader(i, at, size), nil
}

// Bytes is Part as bytes, of which there may be at most most.
func (i *Image) Bytes(at, size, most int64) ([]byte, error) {
	part, err := i.Part(at, size)
	if err != nil {
		return nil, err
	}
	if part.Size() > most {
		return nil, fmt.Errorf("%s: a part of %d bytes is too long, the limit is %d", i.Name(), part.Size(), most)
	}
	b := make([]byte, part.Size())
	if _, err := io.ReadFull(part, b); err != nil {
		return nil, fmt.Errorf("%s: %w", i.Name(), err)
	}
	return b, nil
}

// Out is where a command writes the image that it changed.
type Out struct {
	file, backup string
	inPlace      bool
	by           *cobra.Command
}

// Backup adds the flag --backup, for a command that writes with Change.
func (o *Out) Backup(c *cobra.Command) {
	c.Flags().StringVar(&o.backup, "backup", "", "a new `file` for what is overwritten, from the first byte to the last")
	o.by = c
}

// Flags adds the flags --out and --in-place, one of which has to be given.
func (o *Out) Flags(c *cobra.Command) {
	OutFile(c, &o.file)
	c.Flags().BoolVar(&o.inPlace, "in-place", false, "change the image itself")
	c.MarkFlagsOneRequired("out", "in-place")
	c.MarkFlagsMutuallyExclusive("out", "in-place")
}

// OutFile adds the flag --out.
func OutFile(c *cobra.Command, out *string) {
	c.Flags().StringVar(out, "out", "", "the `file` to write, which must not exist")
}

// Path returns the file that is written if the image is that of in. If in is a link, it is what the link leads to.
func (o *Out) Path(in string) (string, error) {
	if !o.inPlace {
		return o.file, nil
	}
	return filepath.EvalSymlinks(in)
}

// Patch is new bytes for a place in an image.
type Patch struct {
	At   int64
	Data []byte
}

// Change writes the image with the patches in it. Its size and its mode stay. A patch that is not within the image is an error,
// and then nothing is written. The image itself is replaced by a whole new file, so that it is never half changed.
func (o *Out) Change(i *Image, patches ...Patch) error {
	from, to := i.Size, int64(0) // what is overwritten
	for _, p := range patches {
		if p.At < 0 || p.At > i.Size || int64(len(p.Data)) > i.Size-p.At {
			return fmt.Errorf("%s has %d bytes, so %d bytes at %d would go past its end", i.Name(), i.Size, len(p.Data), p.At)
		}
		from, to = min(from, p.At), max(to, p.At+int64(len(p.Data)))
	}
	if err := o.keep(i, from, to); err != nil {
		return err
	}
	err := o.write(i, i.Size, func(f *os.File) error {
		for _, p := range patches {
			if _, err := io.Copy(until{i.ctx, io.NewOffsetWriter(f, p.At)}, bytes.NewReader(p.Data)); err != nil {
				return err
			}
		}
		is, err := f.Stat()
		if err == nil && is.Size() != i.Size {
			err = fmt.Errorf("%s has %d bytes, and would have %d", i.Name(), i.Size, is.Size())
		}
		return err
	})
	if o.backup == "" {
		return err
	}
	if err != nil {
		_ = os.Remove(o.backup) // keep made it, and nothing was overwritten
		return err
	}
	changed := o.file
	if o.inPlace {
		changed = i.Name()
	}
	fmt.Fprintf(o.by.ErrOrStderr(), "to undo it: flash put %s --at 0x%x --in %s --in-place\n",
		quoted(o.backup), from, quoted(changed))
	return nil
}

// quoted returns a name as a shell needs it.
func quoted(name string) string {
	if !strings.ContainsFunc(name, func(r rune) bool {
		return !strings.ContainsRune("/._-+:,@%=", r) && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		return name
	}
	return "'" + strings.ReplaceAll(name, "'", `'\''`) + "'"
}

// keep writes the backup, if there is to be one.
func (o *Out) keep(i *Image, from, to int64) error {
	if o.backup == "" {
		return nil
	}
	return Create(i.ctx, o.backup, func(w io.Writer) error {
		_, err := io.Copy(w, io.NewSectionReader(i, from, to-from))
		return err
	})
}

// Behind writes the image with only its first from bytes, and behind them what write writes.
func (o *Out) Behind(i *Image, from int64, write func(io.Writer) error) error {
	return o.write(i, from, func(f *os.File) error { return write(until{i.ctx, f}) })
}

// write writes a copy of the first from bytes of the image that change has changed. What change gets is at its end.
func (o *Out) write(i *Image, from int64, change func(*os.File) error) error {
	is, err := i.f.Stat()
	if err != nil {
		return err
	}
	write := func(f *os.File) error {
		n, err := io.Copy(f, io.NewSectionReader(i, 0, from))
		if err != nil {
			return err
		}
		if n != from {
			return errors.New(i.Name() + " became shorter while it was read")
		}
		if err := change(f); err != nil {
			return err
		}
		return finish(i.ctx, f, is.Mode())
	}
	if !o.inPlace {
		return wholefile.New(o.file, write)
	}
	// Replace would put the file in the place of a link to the image.
	path, err := o.Path(i.Name())
	if err != nil {
		return err
	}
	return wholefile.Replace(path, write)
}

// finish is the last step before a file gets its name. The disk may take long, so it is waited for before the last question
// whether a signal came.
func finish(ctx context.Context, f *os.File, mode fs.FileMode) error {
	if err := errors.Join(f.Chmod(mode.Perm()), f.Sync()); err != nil {
		return err
	}
	return ctx.Err()
}

// Create makes a new file with what write writes. If that fails, there is no file.
func Create(ctx context.Context, path string, write func(io.Writer) error) error {
	return CreateFile(ctx, path, func(f *os.File) error { return write(until{ctx, f}) })
}

// CreateFile is Create for what is not written from the first byte to the last.
func CreateFile(ctx context.Context, path string, write func(*os.File) error) error {
	return wholefile.New(path, func(f *os.File) error {
		if err := write(f); err != nil {
			return err
		}
		mask := syscall.Umask(0) // nothing else makes a file at this moment
		syscall.Umask(mask)
		return finish(ctx, f, 0o666&^os.FileMode(mask)) //nolint:gosec // a mask has nine bits
	})
}
