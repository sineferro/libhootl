// SPDX-License-Identifier: BSD-3-Clause

// Command imgfs lists and copies files out of squashfs and ext4 file systems in an image, and finds and makes its partitions.
package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

func main() { os.Exit(program.Main(root(), "")) }

func root() *cobra.Command {
	return tool.New("imgfs", "List and copy files out of an image of a disk, and find and make its partitions",
		`Imgfs reads squashfs and ext4 file systems within an image, without mounting them and so without being root. It finds
partitions by a GPT, or by a list as a Linux kernel gets it in its parameter blkdevparts, and makes images with either.`,
		parts(), cut(), list(), get(), extract(), build())
}

// table is where the partitions are said.
type table struct{ list, device string }

func (t *table) flags(c *cobra.Command) {
	c.Flags().StringVar(&t.list, "blkdevparts", "", "the partitions as a `list` like that of the kernel's parameter")
	c.Flags().StringVar(&t.device, "device", "", "the `name` of the device in the list, if it has several")
}

func (t *table) read(c *cobra.Command, image *io.SectionReader) ([]partition, error) {
	if t.list != "" {
		return parse(t.list, t.device, image.Size())
	}
	all, backup, err := readGPT(image)
	if err == nil && backup {
		fmt.Fprintln(c.ErrOrStderr(), "the first GPT is damaged, so this is the one at the end")
	}
	return all, err
}

// place is a part of an image: a partition, or all from an offset on.
type place struct {
	table
	in   string
	at   tool.Number
	part string
}

func (p *place) flags(c *cobra.Command) *cobra.Command {
	p.whole(c, "the disk or the file system")
	c.Flags().StringVar(&p.part, "part", "", "the partition with the file system, by its `name` or number")
	return c
}

func (p *place) whole(c *cobra.Command, what string) {
	tool.In(c, &p.in)
	tool.At(c, &p.at, what)
	p.table.flags(c)
}

// read opens the image, and gives use the part.
func (p *place) read(c *cobra.Command, use func(*io.SectionReader) error) error {
	if p.device != "" && p.list == "" {
		return exitcode.Usagef("--device names a device of --blkdevparts, which is not given")
	}
	image, err := tool.Open(c.Context(), p.in)
	if err != nil {
		return err
	}
	defer image.Close()
	all, err := image.Part(int64(p.at), 0)
	if err != nil {
		return err
	}
	if p.part != "" {
		parts, err := p.table.read(c, all)
		if err != nil {
			return fmt.Errorf("%s: %w", p.in, err)
		}
		one, err := find(parts, p.part)
		if err != nil {
			return fmt.Errorf("%s: %w", p.in, err)
		}
		if one.At > all.Size() || one.Size > all.Size()-one.At {
			return fmt.Errorf("%s: the partition %s goes past the end", p.in, tool.Text(p.part))
		}
		all = io.NewSectionReader(all, one.At, one.Size)
	}
	if err := use(all); err != nil {
		if _, disk := errors.AsType[*fs.PathError](err); disk {
			return err
		}
		return fmt.Errorf("%s: %w", p.in, err)
	}
	return nil
}

// files is read for a command that wants the file system.
func (p *place) files(c *cobra.Command, use func(*files) error) error {
	return p.read(c, func(r *io.SectionReader) error {
		f, err := open(r)
		if err != nil {
			return err
		}
		if f.dirty {
			fmt.Fprintln(c.ErrOrStderr(), "the file system was in use, so its last changes may be missing here")
		}
		return use(f)
	})
}

func parts() *cobra.Command {
	var p place
	var asJSON bool
	c := &cobra.Command{
		Use:   "parts",
		Short: "Print the partitions",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return p.read(c, func(r *io.SectionReader) error {
				all, err := p.table.read(c, r)
				if err != nil {
					return err
				}
				if asJSON {
					return tool.Print(c, append([]partition{}, all...))
				}
				for _, one := range all {
					past := ""
					if one.At > r.Size() || one.Size > r.Size()-one.At {
						past = ", past the end of the image"
					}
					if _, err := fmt.Fprintf(c.OutOrStdout(), "%d at 0x%x, %d bytes: %s%s\n", one.Number, one.At, one.Size,
						tool.Text(one.Name), past); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	p.whole(c, "the disk")
	tool.AsJSON(c, &asJSON)
	return c
}

func cut() *cobra.Command {
	var p place
	var out string
	c := &cobra.Command{
		Use:   "cut PARTITION",
		Short: "Copy a partition into a new file",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			p.part = args[0]
			return p.read(c, func(r *io.SectionReader) error {
				return tool.Create(c.Context(), out, func(w io.Writer) error {
					_, err := io.Copy(w, r)
					return err
				})
			})
		},
	}
	p.whole(c, "the disk")
	tool.OutFile(c, &out)
	_ = c.MarkFlagRequired("out")
	return c
}

type listed struct {
	Name   string `json:"name"`
	Mode   string `json:"mode"`
	UID    uint32 `json:"uid"`
	GID    uint32 `json:"gid"`
	Size   int64  `json:"size"`
	Target string `json:"target,omitempty"`
}

func list() *cobra.Command {
	var p place
	var asJSON bool
	c := p.flags(&cobra.Command{
		Use:   "list [PATH]",
		Short: "Print what is in the file system, or below a path in it",
		Long: `List prints each entry with its mode, owner, size and name. In a squashfs it does not show the bits for another
user (setuid, setgid) and for shared directories.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			below := "."
			if len(args) > 0 {
				below = clean(args[0])
			}
			all := []listed{}
			err := p.files(c, func(f *files) error {
				add := func(e entry) error {
					all = append(all, listed{e.path, tool.Mode(e.mode), e.uid, e.gid, e.size, e.target})
					return nil
				}
				e, err := f.stat(below)
				if err != nil {
					return err
				}
				if !e.mode.IsDir() {
					return add(e)
				}
				return f.walk(below, add)
			})
			if err != nil {
				return err
			}
			if asJSON {
				return tool.Print(c, all)
			}
			for _, e := range all {
				to := ""
				if e.Target != "" {
					to = " -> " + tool.Text(e.Target)
				}
				if _, err := fmt.Fprintf(c.OutOrStdout(), "%s %d:%d %8d %s%s\n", e.Mode, e.UID, e.GID, e.Size, tool.Text(e.Name),
					to); err != nil {
					return err
				}
			}
			return nil
		},
	})
	tool.AsJSON(c, &asJSON)
	return c
}

func get() *cobra.Command {
	var p place
	var out string
	c := p.flags(&cobra.Command{
		Use:   "get PATH",
		Short: "Copy a single file out of the file system",
		Long:  "Get copies a single file into a new one. It does not follow links, but says where one leads.",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return p.files(c, func(f *files) error {
				e, err := f.stat(clean(args[0]))
				if err != nil {
					return err
				}
				if e.target != "" {
					return fmt.Errorf("%s is a link to %s", tool.Text(e.path), tool.Text(e.target))
				}
				if !e.mode.IsRegular() {
					return fmt.Errorf("%s is no file", tool.Text(e.path))
				}
				r, err := f.open(e)
				if err != nil {
					return err
				}
				return tool.Create(c.Context(), out, func(w io.Writer) error {
					_, err := io.Copy(w, r)
					return err
				})
			})
		},
	})
	tool.OutFile(c, &out)
	_ = c.MarkFlagRequired("out")
	return c
}

func extract() *cobra.Command {
	var p place
	var out string
	c := p.flags(&cobra.Command{
		Use:   "extract",
		Short: "Copy all files into a new directory",
		Long: `Extract copies the whole file system into a new directory. It writes nothing outside of that. It needs no root, and
so leaves out devices, and does not keep owners. A file with several names is copied for each.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			skipped := 0
			err := p.files(c, func(f *files) error {
				return tool.Unpack(c.Context(), out, func(d *tool.Dir) error {
					err := f.walk(".", func(e entry) error { return f.copy(d, e) })
					skipped = d.Skipped
					return err
				})
			})
			if err == nil && skipped > 0 {
				fmt.Fprintf(c.ErrOrStderr(), "left out, as they are neither files, directories nor links: %d\n", skipped)
			}
			return err
		},
	})
	c.Flags().StringVar(&out, "out", "", "the `directory` to make, which must not exist")
	_ = c.MarkFlagRequired("out")
	return c
}

func (f *files) copy(d *tool.Dir, e entry) error {
	switch e.mode.Type() {
	case 0:
		r, err := f.open(e)
		if err != nil {
			return err
		}
		return d.File(e.path, e.mode, r)
	case fs.ModeDir:
		return d.Mkdir(e.path, e.mode)
	case fs.ModeSymlink:
		return d.Symlink(e.target, e.path)
	default:
		d.Skipped++
		return nil
	}
}
