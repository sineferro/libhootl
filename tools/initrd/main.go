// SPDX-License-Identifier: BSD-3-Clause

// Command initrd lists, unpacks and makes the archives that a Linux kernel unpacks as its first root file system.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/encoding/cpio"
	"github.com/sineferro/libhootl/files/bounded"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

func main() { os.Exit(program.Main(root(), "")) }

func root() *cobra.Command {
	return tool.New("initrd", "List, unpack and make the first root file system of a kernel",
		`Initrd works on what a Linux kernel unpacks as its first root file system: cpio archives one after the other, each
compressed by itself or not at all. It reads and writes gzip, zstd and xz.`, list(), extract(), build(), extend(), put())
}

const maxTarget = 4096 // the bytes of where a link leads

// kinds has the types of a mode in both notations.
var kinds = []struct {
	cpio uint32
	fs   fs.FileMode
}{
	{cpio.TypeFile, 0}, {cpio.TypeDir, fs.ModeDir}, {cpio.TypeLink, fs.ModeSymlink}, {cpio.TypePipe, fs.ModeNamedPipe},
	{cpio.TypeSocket, fs.ModeSocket}, {cpio.TypeBlock, fs.ModeDevice}, {cpio.TypeChar, fs.ModeDevice | fs.ModeCharDevice},
}

var special = []struct {
	cpio uint32
	fs   fs.FileMode
}{{0o4000, fs.ModeSetuid}, {0o2000, fs.ModeSetgid}, {0o1000, fs.ModeSticky}}

func toFS(mode uint32) fs.FileMode {
	is := fs.ModeIrregular
	for _, k := range kinds {
		if mode&cpio.TypeMask == k.cpio {
			is = k.fs
		}
	}
	for _, s := range special {
		if mode&s.cpio != 0 {
			is |= s.fs
		}
	}
	return is | fs.FileMode(mode&0o777)
}

func fromFS(mode fs.FileMode) uint32 {
	is := uint32(mode.Perm())
	for _, k := range kinds {
		if mode.Type() == k.fs {
			is |= k.cpio
		}
	}
	for _, s := range special {
		if mode&s.fs != 0 {
			is |= s.cpio
		}
	}
	return is
}

// read walks through the image of the flag --in.
func read(ctx context.Context, in string, visit visitor) ([]part, error) {
	image, err := tool.Open(ctx, in)
	if err != nil {
		return nil, err
	}
	defer image.Close()
	parts, err := walk(image, image.Size, visit)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", in, err)
	}
	return parts, nil
}

type listed struct {
	Part   int     `json:"part"`
	Name   string  `json:"name"`
	Mode   string  `json:"mode"`
	UID    uint32  `json:"uid"`
	GID    uint32  `json:"gid"`
	Size   int64   `json:"size"`
	Target string  `json:"target,omitempty"`
	Device *[2]int `json:"device,omitempty"`
}

func list() *cobra.Command {
	var in string
	var asJSON bool
	c := &cobra.Command{
		Use:   "list",
		Short: "Print what is in it",
		Long: `List prints each entry with its mode, owner, size and name. Before the entries of each part it prints
where the part begins, its size, and how it is compressed.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			all := struct {
				Parts   []part   `json:"parts"`
				Entries []listed `json:"entries"`
			}{Entries: []listed{}}
			var err error
			all.Parts, err = read(c.Context(), in, func(at place, e *cpio.Entry, data io.Reader) error {
				mode := toFS(e.Mode)
				one := listed{Part: at.part, Name: e.Name, Mode: tool.Mode(mode), UID: e.UID, GID: e.GID, Size: e.Size}
				if mode&fs.ModeSymlink != 0 {
					target, err := bounded.Read(data, maxTarget)
					if err != nil {
						return err
					}
					one.Target = string(target)
				}
				if mode&fs.ModeDevice != 0 {
					one.Device = &[2]int{int(e.Special.Major), int(e.Special.Minor)}
				}
				all.Entries = append(all.Entries, one)
				return nil
			})
			if err != nil {
				return err
			}
			if asJSON {
				return tool.Print(c, all)
			}
			return write(c.OutOrStdout(), all.Parts, all.Entries)
		},
	}
	tool.In(c, &in)
	tool.AsJSON(c, &asJSON)
	return c
}

func write(w io.Writer, parts []part, entries []listed) error {
	for i, p := range parts {
		how := p.Compression
		if p.Check == none {
			how += " without a checksum"
		} else if p.Check != "" {
			how += " with " + p.Check
		}
		if _, err := fmt.Fprintf(w, "part %d at 0x%x, %d bytes, compression %s\n", i, p.At, p.Size, how); err != nil {
			return err
		}
		for len(entries) > 0 && entries[0].Part == i {
			e := entries[0]
			entries = entries[1:]
			size, to := fmt.Sprint(e.Size), ""
			if e.Device != nil {
				size = fmt.Sprintf("%d,%d", e.Device[0], e.Device[1])
			}
			if e.Target != "" {
				to = " -> " + tool.Text(e.Target)
			}
			if _, err := fmt.Fprintf(w, "%s %d:%d %8s %s%s\n", e.Mode, e.UID, e.GID, size, tool.Text(e.Name), to); err != nil {
				return err
			}
		}
	}
	return nil
}

func extract() *cobra.Command {
	var in, out string
	c := &cobra.Command{
		Use:   "extract",
		Short: "Unpack it into a new directory",
		Long: `Extract unpacks all parts into a new directory, a later entry of a name in the place of an earlier one, as a kernel
does. What a kernel leaves out, as its directory has no entry before it, is there too, and the program says so. It
writes nothing outside of that directory. It needs no root, and so leaves out devices, and does not keep owners.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			skipped, orphans := 0, []string(nil)
			err := tool.Unpack(c.Context(), out, func(d *tool.Dir) error {
				u := unpacker{dir: d, linked: map[file]string{}}
				_, err := read(c.Context(), in, u.entry)
				skipped, orphans = d.Skipped, d.Orphans
				return err
			})
			if err == nil && skipped > 0 {
				fmt.Fprintf(c.ErrOrStderr(), "left out, as they are neither files, directories nor links: %d\n", skipped)
			}
			if err == nil && len(orphans) > 0 {
				fmt.Fprintf(c.ErrOrStderr(), "a kernel leaves these out, as no entry before them makes their directory: %d, "+
					"the first is %s\n", len(orphans), tool.Text(orphans[0]))
			}
			return err
		},
	}
	tool.In(c, &in)
	c.Flags().StringVar(&out, "out", "", "the `directory` to make, which must not exist")
	_ = c.MarkFlagRequired("out")
	return c
}

// file is what the names of one file have in common. The numbers of files begin anew in each archive.
type file struct {
	part, archive int
	inode         uint32
	on            cpio.Device
}

type unpacker struct {
	dir    *tool.Dir
	linked map[file]string // the first name of each file that has several
}

func (u *unpacker) entry(at place, e *cpio.Entry, data io.Reader) error {
	mode := toFS(e.Mode)
	switch mode.Type() {
	case 0:
		if e.Links < 2 {
			return u.dir.File(e.Name, mode, data)
		}
		id := file{at.part, at.archive, e.Inode, e.On}
		first, there := u.linked[id]
		// The data is with the last name.
		if !there {
			u.linked[id] = e.Name
			return u.dir.File(e.Name, mode, data)
		}
		if e.Size > 0 {
			if err := u.dir.Fill(first, data); err != nil {
				return err
			}
		}
		return u.dir.Link(first, e.Name)
	case fs.ModeDir:
		return u.dir.Mkdir(e.Name, mode)
	case fs.ModeSymlink:
		target, err := bounded.Read(data, maxTarget)
		if err != nil {
			return err
		}
		return u.dir.Symlink(string(target), e.Name)
	default:
		u.dir.Skipped++
		return nil
	}
}

// source is what an archive is made of.
type source struct{ from, compression string }

func (s *source) flags(c *cobra.Command) {
	c.Flags().StringVar(&s.from, "from", "", "the `directory` that the archive is made of")
	_ = c.MarkFlagRequired("from")
	c.Flags().StringVar(&s.compression, "compress", none, "`how` to compress it: none, gzip, zstd or xz")
}

// check looks at the flags, before anything is written to out.
func (s *source) check(out string) error {
	if !slices.Contains([]string{none, withGzip, withZstd, withXZ}, s.compression) {
		return exitcode.Usagef("--compress is none, gzip, zstd or xz, and not %s", s.compression)
	}
	if is, err := os.Stat(s.from); err != nil {
		return err
	} else if !is.IsDir() {
		return exitcode.Usagef("%s is no directory", s.from)
	}
	var err error
	if s.from, err = filepath.EvalSymlinks(s.from); err != nil { // WalkDir does not follow a link
		return err
	}
	from, err := filepath.Abs(s.from)
	if err != nil {
		return err
	}
	into, err := filepath.EvalSymlinks(filepath.Dir(out))
	if err != nil {
		return err
	}
	if into, err = filepath.Abs(into); err != nil {
		return err
	}
	if below, err := filepath.Rel(from, into); err == nil && filepath.IsLocal(below) {
		return exitcode.Usagef("%s is within the directory of --from, and so would be a part of itself", out)
	}
	return nil
}

const byOne = `Everything in it belongs to root, has no time and is in the order of its name, so the same directory gives
the same bytes. A file with several names is written once for each.`

func build() *cobra.Command {
	var s source
	var out string
	var size tool.Number
	c := &cobra.Command{
		Use:   "build",
		Short: "Make one of a directory",
		Long:  "Build makes an archive of what is in a directory. " + byOne,
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if err := s.check(out); err != nil {
				return err
			}
			return tool.Create(c.Context(), out, func(w io.Writer) error {
				n := &sized{w: w}
				if err := s.write(c.Context(), n, 0); err != nil {
					return err
				}
				return pad(w, n.n, int64(size))
			})
		},
	}
	s.flags(c)
	sizeFlag(c, &size)
	tool.OutFile(c, &out)
	_ = c.MarkFlagRequired("out")
	return c
}

func extend() *cobra.Command {
	var s source
	var in string
	var out tool.Out
	var size tool.Number
	c := &cobra.Command{
		Use:   "append",
		Short: "Put a directory behind what is there",
		Long: `Append writes an archive of a directory as a part of its own behind the others, which stay as they are. A
kernel unpacks it last, so a file in it takes the place of one of the same name. ` + byOne,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			into, err := out.Path(in)
			if err != nil {
				return err
			}
			if err := s.check(into); err != nil {
				return err
			}
			// Behind something damaged a kernel would never come to it.
			parts, err := read(c.Context(), in, func(place, *cpio.Entry, io.Reader) error { return nil })
			if err != nil {
				return err
			}
			image, err := tool.Open(c.Context(), in)
			if err != nil {
				return err
			}
			defer image.Close()
			end := cutZeros(parts)
			return out.Behind(image, end, func(w io.Writer) error {
				n := &sized{w: w, n: end}
				if err := s.write(c.Context(), n, end); err != nil {
					return err
				}
				return refill(w, n.n, int64(size), end, image.Size)
			})
		},
	}
	tool.In(c, &in)
	s.flags(c)
	sizeFlag(c, &size)
	out.Flags(c)
	return c
}

// write writes the archive behind before bytes.
func (s *source) write(ctx context.Context, w io.Writer, before int64) error {
	if s.compression != none {
		before = 0 // within what is compressed a kernel counts anew
	}
	z, err := compress(w, s.compression)
	if err != nil {
		return err
	}
	a := cpio.NewWriter(z, before)
	inode := uint32(0)
	err = filepath.WalkDir(s.from, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == s.from {
			return err
		}
		name, err := filepath.Rel(s.from, path)
		if err != nil {
			return err
		}
		inode++
		return add(ctx, a, path, name, inode, d)
	})
	if err != nil {
		return err
	}
	return errors.Join(a.Close(), z.Close())
}

func add(ctx context.Context, a *cpio.Writer, path, name string, inode uint32, d fs.DirEntry) error {
	is, err := d.Info()
	if err != nil {
		return err
	}
	e := cpio.Entry{Name: name, Inode: inode, Mode: fromFS(is.Mode()), Links: 1}
	var data io.Reader = strings.NewReader("")
	switch is.Mode().Type() {
	case fs.ModeDir:
	case fs.ModeSymlink:
		target, err := os.Readlink(path)
		if err != nil {
			return err
		}
		e.Size, data = int64(len(target)), strings.NewReader(target)
	case 0:
		f, err := tool.Open(ctx, path)
		if err != nil {
			return err
		}
		defer f.Close()
		e.Size, data = is.Size(), f
	default:
		return exitcode.Usagef("%s is neither a file, a directory nor a link", path)
	}
	if err := a.Entry(e); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, err := io.Copy(a, data); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
