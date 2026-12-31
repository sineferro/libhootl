// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/encoding/cpio"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

// edit is a file for an archive, in the place of an entry or, if that is empty, as a new one there.
type edit struct {
	name, file string
	place      place
	entry      cpio.Entry
}

func put() *cobra.Command {
	var in string
	var out tool.Out
	var size tool.Number
	c := &cobra.Command{
		Use:   "put NAME=FILE...",
		Short: "Replace or add single files, and leave the rest as it is",
		Long: `Put gives a file in the archive other data. Its mode, owner and time stay, and so does every byte of the other
entries. If there are several files of the name, it is the last, which is the one that a kernel leaves there. A name that is
not there becomes a new file at the end, which belongs to root and has the mode of FILE.

What is compressed is compressed again in the same way, so its bytes differ, but not what comes out of them.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			var edits []edit
			for _, arg := range args {
				name, file, ok := strings.Cut(arg, "=")
				if !ok || clean(name) == "." || file == "" {
					return exitcode.Usagef("%q is not NAME=FILE", arg)
				}
				if slices.ContainsFunc(edits, func(e edit) bool { return clean(e.name) == clean(name) }) {
					return exitcode.Usagef("%s is given twice", name)
				}
				edits = append(edits, edit{name: name, file: file})
			}
			parts, err := locate(c.Context(), in, edits)
			if err != nil {
				return err
			}
			image, err := tool.Open(c.Context(), in)
			if err != nil {
				return err
			}
			defer image.Close()
			end := cutZeros(parts)
			from := parts[edits[0].place.part].At // what is before it stays
			return out.Behind(image, from, func(w io.Writer) error {
				n := &sized{w: w, n: from}
				if err := splice(c.Context(), n, image, end, parts, edits); err != nil {
					return err
				}
				return refill(w, n.n, int64(size), end, image.Size)
			})
		},
	}
	tool.In(c, &in)
	out.Flags(c)
	sizeFlag(c, &size)
	return c
}

func clean(name string) string { return path.Clean(strings.TrimLeft(name, "/")) }

// locate finds the place of each edit, and puts them in the order of their places.
func locate(ctx context.Context, in string, edits []edit) ([]part, error) {
	dirs := map[string]bool{".": true}
	parts, err := read(ctx, in, func(at place, e *cpio.Entry, _ io.Reader) error {
		name := clean(e.Name)
		dirs[name] = e.Mode&cpio.TypeMask == cpio.TypeDir
		for i := range edits {
			if clean(edits[i].name) == name {
				edits[i].place, edits[i].entry = at, *e
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	last := len(parts) - 1
	for i := range edits {
		e := &edits[i]
		is, err := os.Stat(e.file)
		switch {
		case err != nil:
			return nil, err
		case !is.Mode().IsRegular():
			return nil, exitcode.Usagef("%s is no file", e.file)
		case e.entry.Name == "":
			if dir := path.Dir(clean(e.name)); !dirs[dir] {
				return nil, fmt.Errorf("%s: there is no directory %s for %s", in, dir, e.name)
			}
			e.place = place{part: last, from: parts[last].end, to: parts[last].end}
			e.entry = cpio.Entry{Name: clean(e.name), Mode: fromFS(is.Mode()), Links: 1}
		case e.entry.Mode&cpio.TypeMask != cpio.TypeFile || e.entry.Links > 1:
			return nil, fmt.Errorf("%s: %s is no file, or one of several names", in, e.name)
		}
		e.entry.Size = is.Size()
	}
	slices.SortStableFunc(edits, func(a, b edit) int {
		if a.place.part != b.place.part {
			return a.place.part - b.place.part
		}
		return int(a.place.from - b.place.from)
	})
	return parts, nil
}

// splice writes the image, which counts up to end, from the first part with an edit on.
func splice(ctx context.Context, w *sized, image *tool.Image, end int64, parts []part, edits []edit) error {
	for i := edits[0].place.part; i < len(parts); i++ {
		p := parts[i]
		n := 0
		for n < len(edits) && edits[n].place.part == i {
			n++
		}
		before := w.n
		if err := p.write(ctx, w, image, edits[:n]); err != nil {
			return err
		}
		edits = edits[n:]
		// What follows stays at a multiple of 4 if it was at one, and is before the next part or the end.
		next := end
		if i+1 < len(parts) {
			next = parts[i+1].At
		}
		rest := io.NewSectionReader(image, p.At+p.Size, next-p.At-p.Size)
		if p.At+p.Size < end && n > 0 {
			if _, err := w.Write(make([]byte, (p.Size-(w.n-before))&3)); err != nil {
				return err
			}
		}
		if _, err := io.Copy(w, rest); err != nil {
			return err
		}
	}
	return nil
}

// write writes the part with the edits, or as it is if there are none.
func (p part) write(ctx context.Context, w io.Writer, image *tool.Image, edits []edit) error {
	if len(edits) == 0 {
		_, err := io.Copy(w, io.NewSectionReader(image, p.At, p.Size))
		return err
	}
	var from io.Reader = io.NewSectionReader(image, p.At, p.Size)
	if open := readers[p.Compression]; open != nil {
		var err error
		if from, _, err = open(image, p.At, p.At+p.Size); err != nil {
			return err
		}
	}
	z, err := compress(w, p.Compression)
	if err != nil {
		return err
	}
	at := int64(0)
	for _, e := range edits {
		if _, err := io.CopyN(z, from, e.place.from-at); err != nil {
			return err
		}
		if err := e.write(ctx, z); err != nil {
			return err
		}
		if _, err := io.CopyN(io.Discard, from, e.place.to-e.place.from); err != nil {
			return err
		}
		at = e.place.to
	}
	if _, err := io.Copy(z, from); err != nil {
		return err
	}
	return z.Close()
}

func (e edit) write(ctx context.Context, w io.Writer) error {
	f, err := tool.Open(ctx, e.file)
	if err != nil {
		return err
	}
	defer f.Close()
	a := cpio.NewWriter(w, 0) // it begins at a multiple of 4
	if err := a.Entry(e.entry); err != nil {
		return err
	}
	n, err := io.Copy(a, f)
	if err != nil {
		return err
	}
	if n != e.entry.Size {
		return errors.New(e.file + " changed while it was read")
	}
	_, err = w.Write(make([]byte, -n&3))
	return err
}

// sized counts what is written to it.
type sized struct {
	w io.Writer
	n int64
}

func (s *sized) Write(b []byte) (int, error) {
	n, err := s.w.Write(b)
	s.n += int64(n)
	return n, err
}

func sizeFlag(c *cobra.Command, size *tool.Number) {
	c.Flags().Var(size, "size", "put zero bytes behind it up to this size")
}

// cutZeros takes the zero bytes behind the last archive out of its part, and returns where they begin. A kernel skips them, so
// they are free for something else.
func cutZeros(parts []part) (end int64) {
	last := &parts[len(parts)-1]
	if last.Compression == none {
		last.Size = last.end + headerSize(trailer)
	}
	return last.At + last.Size
}

// refill is pad for an image that had was bytes, those from end on zero. If it had any there, it keeps its size without one that
// was asked for, as long as there is room.
func refill(w io.Writer, n, size, end, was int64) error {
	if size == 0 && end < was {
		size = max(n, was)
	}
	return pad(w, n, size)
}

// pad puts zero bytes behind the n that were written, up to a size if one was asked for.
func pad(w io.Writer, n, size int64) error {
	if size == 0 {
		return nil
	}
	if n > size {
		return fmt.Errorf("it has %d bytes, and not the %d of --size", n, size)
	}
	_, err := io.CopyN(w, zeros{}, size-n)
	return err
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) {
	clear(b)
	return len(b), nil
}
