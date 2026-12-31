// SPDX-License-Identifier: BSD-3-Clause

// Command uefi looks into the image of a BIOS.
package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/tools/internal/scan"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

func main() { os.Exit(program.Main(root(), "")) }

func root() *cobra.Command {
	return tool.New("uefi", "Look into the image of a BIOS",
		`Uefi reads the image of a flash memory with a UEFI firmware: its regions, the volumes and the files in them, and the
variables. It finds volumes and variables wherever they are in an image. It changes nothing.`,
		regions(), list(), extract(), variables())
}

func regions() *cobra.Command {
	var r tool.Region
	var asJSON bool
	c := r.Flags(&cobra.Command{
		Use:   "regions",
		Short: "Print the regions of a flash descriptor, and who may read and write them",
		Long: `Regions reads the flash descriptor of Intel, with which such an image begins. It prints the regions, by their
offsets from the descriptor on, and which of them each part of the computer may read and write.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return r.Read(func(a *scan.Area) error {
				d, err := parseDescriptor(a.Bytes(0, descriptorSize), a.Size)
				if err != nil {
					return err
				}
				if asJSON {
					return tool.Print(c, d)
				}
				return d.write(c.OutOrStdout())
			})
		},
	}, "the descriptor")
	tool.AsJSON(c, &asJSON)
	return c
}

// found reads the volumes, with their places in the whole image.
func found(r *tool.Region, do func([]*item) error) error {
	return r.Read(func(a *scan.Area) error {
		all, err := volumes(a)
		if err != nil {
			return err
		}
		if len(all) == 0 {
			return errors.New("there is no volume in it")
		}
		for _, i := range flat(all) {
			if i.At != nil {
				*i.At += r.At()
			}
		}
		return do(all)
	})
}

func list() *cobra.Command {
	var r tool.Region
	var asJSON bool
	c := r.Flags(&cobra.Command{
		Use:   "list",
		Short: "Print the volumes, and the files in them",
		Long: `List prints each volume and below it its files, with offset, size, kind, GUID, name and version. What is in a
file that is packed with LZMA is listed too, without an offset. If a part is damaged, it says so and goes on behind it.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return found(&r, func(all []*item) error {
				if asJSON {
					return tool.Print(c, all)
				}
				return write(c.OutOrStdout(), all, "")
			})
		},
	}, "the part to look in")
	tool.AsJSON(c, &asJSON)
	return c
}

func write(w io.Writer, all []*item, indent string) error {
	for _, i := range all {
		at := "-"
		if i.At != nil {
			at = fmt.Sprintf("0x%x", *i.At)
		}
		words := []string{i.Kind, i.GUID.String()}
		if i.Name != "" {
			words = append(words, tool.Text(i.Name))
		}
		if i.Version != "" {
			words = append(words, "version "+tool.Text(i.Version))
		}
		if i.Packed != "" {
			words = append(words, "unpacked with "+i.Packed)
		}
		if i.Free > 0 {
			words = append(words, fmt.Sprintf("0x%x free", i.Free))
		}
		about := strings.Join(words, ", ")
		if _, err := fmt.Fprintf(w, "%-11s %-10s %s%s\n", at, fmt.Sprintf("0x%x", i.Size), indent, about); err != nil {
			return err
		}
		for _, note := range i.Notes {
			if _, err := fmt.Fprintf(w, "%-22s %s! %s\n", "", indent, note); err != nil {
				return err
			}
		}
		if err := write(w, i.Inside, indent+"  "); err != nil {
			return err
		}
	}
	return nil
}

func extract() *cobra.Command {
	var r tool.Region
	var out, kind string
	var nth int
	c := r.Flags(&cobra.Command{
		Use:   "extract FILE",
		Short: "Copy a file of a volume, or a section of it",
		Long: `Extract writes a file out of a volume, also of one that is packed. FILE is its GUID or its name. Without
--section it writes the file with its head, as other programs take it to put it into a volume.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if nth < 0 {
				return exitcode.Usagef("--nth is at least 1")
			}
			return found(&r, func(all []*item) error {
				b, err := choose(flat(all), args[0], nth, kind)
				if err != nil {
					return err
				}
				return tool.Create(c.Context(), out, func(w io.Writer) error { _, err := w.Write(b); return err })
			})
		},
	}, "the part to look in")
	c.Flags().StringVar(&kind, "section", "", "write only what is in the section of this `kind`, such as pe32, te or raw")
	c.Flags().IntVar(&nth, "nth", 0, "which one, from 1 on in the order of list, if there are several")
	tool.OutFile(c, &out)
	_ = c.MarkFlagRequired("out")
	return c
}

func choose(all []*item, name string, nth int, kind string) ([]byte, error) {
	id, isID := parseGUID(name)
	all = slices.DeleteFunc(all, func(i *item) bool {
		return strings.HasPrefix(i.Kind, "volume of") || i.Kind == volumeKinds[files2] ||
			i.Name != name && (!isID || i.GUID == nil || *i.GUID != id)
	})
	switch {
	case len(all) == 0:
		return nil, fmt.Errorf("there is no file %s", tool.Text(name))
	case nth == 0 && len(all) > 1:
		return nil, fmt.Errorf("there are %d files %s: choose one with --nth", len(all), tool.Text(name))
	case nth > len(all):
		return nil, fmt.Errorf("there are only %d files %s", len(all), tool.Text(name))
	}
	f := all[max(nth, 1)-1]
	if kind == "" {
		return f.b, nil
	}
	var found, kinds []string
	var b []byte
	for _, s := range f.sections {
		if kinds = append(kinds, s.kind); s.kind == kind {
			found, b = append(found, s.kind), s.body
		}
	}
	if len(found) != 1 {
		return nil, fmt.Errorf("the file has %d sections of the kind %s. It has: %s", len(found), kind, strings.Join(kinds, ", "))
	}
	return b, nil
}

func variables() *cobra.Command {
	var r tool.Region
	var every, asJSON bool
	c := r.Flags(&cobra.Command{
		Use:   "variables",
		Short: "Print the variables that the firmware keeps",
		Long: `Variables prints each store of variables, and for each variable its GUID, its attributes, the size of its value,
and its name. With --json it prints the values too. It reads the stores of the open implementation of UEFI, and those of the
form NVAR.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return r.Read(func(a *scan.Area) error {
				all, err := stores(a)
				if err != nil {
					return err
				}
				if len(all) == 0 {
					return errors.New("there is no store of variables in it")
				}
				for i := range all {
					if all[i].At != nil {
						*all[i].At += r.At()
					}
					if !every {
						all[i].Variables = slices.DeleteFunc(all[i].Variables, func(v variable) bool { return v.Deleted })
					}
				}
				slices.SortStableFunc(all, func(a, b store) int { return cmp.Compare(a.place(), b.place()) })
				if asJSON {
					return tool.Print(c, all)
				}
				return writeStores(c.OutOrStdout(), all)
			})
		},
	}, "the part to look in")
	c.Flags().BoolVar(&every, "all", false, "also print variables that were deleted or replaced, and are still there")
	tool.AsJSON(c, &asJSON)
	return c
}

// place puts what was unpacked behind the others.
func (s store) place() int64 {
	if s.At == nil {
		return 1<<63 - 1
	}
	return *s.At
}

func writeStores(w io.Writer, all []store) error {
	for _, s := range all {
		at := "unpacked"
		if s.At != nil {
			at = fmt.Sprintf("at 0x%x", *s.At)
		}
		if _, err := fmt.Fprintf(w, "store %s, 0x%x bytes, %s\n", at, s.Size, s.Form); err != nil {
			return err
		}
		for _, note := range s.Notes {
			if _, err := fmt.Fprintf(w, "! %s\n", note); err != nil {
				return err
			}
		}
		for _, v := range s.Variables {
			id, deleted := "-", ""
			if v.GUID != nil {
				id = v.GUID.String()
			}
			if v.Deleted {
				deleted = " (deleted)"
			}
			_, err := fmt.Fprintf(w, "%-36s 0x%02x %6d %s%s\n", id, v.Attributes, v.size, tool.Text(v.Name), deleted)
			if err != nil {
				return err
			}
		}
	}
	return nil
}
