// SPDX-License-Identifier: BSD-3-Clause

// Command kernel reads the symbols and the code of kernels, kernel modules and other ELF files.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/tools/internal/scan"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

func main() { os.Exit(program.Main(root(), "")) }

func root() *cobra.Command {
	return tool.New("kernel", "Read the symbols and the code of a kernel, a module or another ELF file",
		`Kernel reads ELF files, such as a kernel module, and the flat image of a Linux kernel, whose names it finds in the table
kallsyms. The image must not be compressed any more.`,
		symbols(), disassemble())
}

// read loads the image for do.
func read(r *tool.Region, do func(*image) error) error {
	return r.Read(func(a *scan.Area) error {
		if a.Size > maxImage {
			return fmt.Errorf("it has more than %d bytes: take a part of it", maxImage)
		}
		b := a.Bytes(0, a.Size)
		if b == nil {
			return errors.New("it became shorter while it was read")
		}
		i, err := load(b)
		if err != nil {
			return err
		}
		return do(i)
	})
}

func symbols() *cobra.Command {
	var r tool.Region
	var asJSON bool
	c := r.Flags(&cobra.Command{
		Use:   "symbols",
		Short: "Print the symbols by their addresses",
		Long: `Symbols prints for each symbol its address, the letter that nm has for its type, and its name. In a file that is
still to be linked, such as a module, the address is one in a section. If the kernel has no address in it, the addresses are
offsets in the image.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return read(&r, func(i *image) error {
				if asJSON {
					return tool.Print(c, i.symbols)
				}
				var out bytes.Buffer
				for _, s := range i.symbols {
					fmt.Fprintf(&out, "%s %s %s\n", s.place(), s.Type, tool.Text(s.Name))
				}
				_, err := c.OutOrStdout().Write(out.Bytes())
				return err
			})
		},
	}, "the kernel or file")
	tool.AsJSON(c, &asJSON)
	return c
}

func disassemble() *cobra.Command {
	var r tool.Region
	var arch string
	c := r.Flags(&cobra.Command{
		Use:   "disassemble FUNCTION",
		Short: "Print the instructions of a function for arm or arm64",
		Long: `Disassemble prints the address, the word and the text of each instruction, and behind a semicolon what a call, a
jump or a literal leads to. FUNCTION is its name, or its address as symbols prints it. If the image is a flat kernel, --at has
to be the first byte of that.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if arch != "" && arch != arm && arch != arm64 {
				return exitcode.Usagef("--arch is arm or arm64")
			}
			return read(&r, func(i *image) error {
				var out bytes.Buffer // nothing is printed if it fails in the middle
				if err := i.disassemble(&out, args[0], arch); err != nil {
					return err
				}
				_, err := c.OutOrStdout().Write(out.Bytes())
				return err
			})
		},
	}, "the kernel or file")
	c.Flags().StringVar(&arch, "arch", "", "`arm` or arm64, for a flat image that does not say it")
	return c
}
