// SPDX-License-Identifier: BSD-3-Clause

// Command pe reads the heads of PE files, also of all that are in an image.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/tools/internal/scan"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

func main() { os.Exit(program.Main(root(), "")) }

func root() *cobra.Command {
	return tool.New("pe", "Read the heads of PE files, also within an image",
		`Pe reads the heads of files of the form PE/COFF, which the programs and drivers of UEFI have, and many a boot loader and
kernel. It finds those within a larger image too, such as the image of a flash memory or a dump of memory.`,
		list(), show())
}

const maxFiles = 1 << 16 // in an image

func files(a *scan.Area) ([]*file, error) {
	all := []*file{}
	many := false
	err := a.Look([]scan.Pattern{{Is: []byte("MZ"), Hit: func(at int64) {
		if many = many || len(all) == maxFiles; many {
			return
		}
		if f, err := parse(a, at); err == nil {
			all = append(all, f)
		}
	}}}, nil)
	switch {
	case err != nil:
		return nil, err
	case many:
		return nil, fmt.Errorf("it has more than %d PE files: take a part of it", maxFiles)
	case len(all) == 0:
		return nil, errors.New("there is no PE file in it")
	}
	return all, nil
}

func list() *cobra.Command {
	var r tool.Region
	var asJSON bool
	c := r.Flags(&cobra.Command{
		Use:   "list",
		Short: "Print all PE files in an image",
		Long: `List prints for each PE file its offset, its size as a file, the processor, what it runs on, and the name that
its debug record has for it. So it is a map of the modules in the image. What is packed is not seen.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return r.Read(func(a *scan.Area) error {
				all, err := files(a)
				if err != nil {
					return err
				}
				for _, f := range all {
					f.At += r.At()
				}
				if asJSON {
					return tool.Print(c, all)
				}
				for _, f := range all {
					name := "-"
					if f.Name != "" {
						name = tool.Text(f.Name)
					}
					_, err := fmt.Fprintf(c.OutOrStdout(), "%-11s %-9s %s, %s: %s\n", fmt.Sprintf("0x%x", f.At),
						fmt.Sprintf("0x%x", f.Size), f.Subsystem, f.Machine, name)
					if err != nil {
						return err
					}
					for _, note := range f.Notes {
						if _, err := fmt.Fprintf(c.OutOrStdout(), "%-21s ! %s\n", "", note); err != nil {
							return err
						}
					}
				}
				return nil
			})
		},
	}, "the part to look in")
	tool.AsJSON(c, &asJSON)
	return c
}

func show() *cobra.Command {
	var r tool.Region
	var asJSON bool
	c := r.Flags(&cobra.Command{
		Use:   "show",
		Short: "Print the head, the sections and the debug entries of a PE file",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return r.Read(func(a *scan.Area) error {
				f, err := parse(a, 0)
				if err != nil {
					return err
				}
				f.At += r.At()
				if asJSON {
					return tool.Print(c, f)
				}
				return f.write(c.OutOrStdout())
			})
		},
	}, "the file")
	tool.AsJSON(c, &asJSON)
	return c
}

func (f *file) write(w io.Writer) error {
	out := &printer{w: w}
	out.line("%s for %s, 0x%x bytes, and 0x%x when it is loaded", f.Subsystem, f.Machine, f.Size, f.SizeLoaded)
	out.line("base 0x%x, entry 0x%x, stamp 0x%08x", f.Base, f.Entry, f.Stamp)
	if f.Loaded {
		out.line("it is loaded: what is in it is at the addresses, and not at the offsets")
	}
	for _, note := range f.Notes {
		out.line("! %s", note)
	}
	for _, s := range f.Sections {
		out.line("section %-8s %s offset 0x%x size 0x%x, address 0x%x size 0x%x", tool.Text(s.Name), s.Rights, s.Offset, s.Size,
			s.Address, s.SizeLoaded)
	}
	for _, e := range f.Debug {
		out.line("debug %s: offset 0x%x, address 0x%x, size 0x%x", e.Kind, e.Offset, e.Address, e.Size)
		if e.ID != "" {
			out.line("  %s, id %s, age %d", tool.Text(e.Path), e.ID, e.Age)
		}
	}
	return out.err
}

// printer keeps the first error of what is printed.
type printer struct {
	w   io.Writer
	err error
}

func (p *printer) line(format string, args ...any) {
	if p.err == nil {
		_, p.err = fmt.Fprintf(p.w, format+"\n", args...)
	}
}
