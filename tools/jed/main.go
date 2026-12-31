// SPDX-License-Identifier: BSD-3-Clause

// Command jed reads JEDEC files, which have the fuses of programmable logic.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

func main() { os.Exit(program.Main(root(), "")) }

func root() *cobra.Command {
	return tool.New("jed", "Read JEDEC files, which have the fuses of programmable logic",
		`Jed reads files of the standard JESD3, which programs for programmable logic write and device programmers read. It tells
what such a file is for and whether it is whole. What the fuses mean depends on the device, and it does not know that.`,
		show(), check())
}

func read(ctx context.Context, in string) (*file, error) {
	b, err := tool.File(ctx, in, maxFile)
	if err != nil {
		return nil, err
	}
	f, err := parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", in, err)
	}
	return f, nil
}

func show() *cobra.Command {
	var in string
	var asJSON bool
	c := &cobra.Command{
		Use:   "show",
		Short: "Print the notes, the number of the fuses, and the checksums",
		Long: `Show prints the text and the notes at the beginning of the file as they stand, such as the design, the device
and the pins, then how many fuses there are and in which rows, every other field, and both checksums.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			f, err := read(c.Context(), in)
			if err != nil {
				return err
			}
			if asJSON {
				return tool.Print(c, f)
			}
			return f.write(c.OutOrStdout())
		},
	}
	tool.In(c, &in)
	tool.AsJSON(c, &asJSON)
	return c
}

func check() *cobra.Command {
	var in string
	c := &cobra.Command{
		Use:   "check",
		Short: "Tell whether the file is whole and its checksums are right",
		Long: `Check prints nothing if the file is whole and the checksums that it has are right, and fails otherwise. A file
may have no checksum: show says so.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			f, err := read(c.Context(), in)
			if err != nil {
				return err
			}
			var all []error
			for _, d := range f.Damage {
				all = append(all, fmt.Errorf("%s: %s", in, d))
			}
			for _, one := range f.checksums() {
				if one.wrong() {
					all = append(all, fmt.Errorf("%s: the %s is %s, and the file says %s", in, one.name, one.Is, one.Stated))
				}
			}
			return errors.Join(all...)
		},
	}
	tool.In(c, &in)
	return c
}

type named struct {
	name string
	*checksum
}

func (f *file) checksums() []named {
	return []named{{"fuse checksum", &f.FuseSum}, {"transmission checksum", &f.Transmission}}
}

func (f *file) write(w io.Writer) error {
	var err error
	line := func(format string, args ...any) {
		if err == nil {
			_, err = fmt.Fprintf(w, format+"\n", args...)
		}
	}
	if f.Design != "" {
		line("design: %s", tool.Text(f.Design))
	}
	for _, n := range f.Notes {
		line("note: %s", tool.Text(n))
	}
	preset := ""
	if f.Default != nil {
		preset = fmt.Sprintf(", %d where they are not listed", *f.Default)
	}
	line("fuses: %d%s", f.Fuses, preset)
	for _, a := range f.Areas {
		rows := fmt.Sprintf("%d rows of %d", a.Rows, a.Width)
		if a.Rows == 1 {
			rows = fmt.Sprintf("1 row of %d", a.Width)
		} else if a.Width == 0 {
			rows = fmt.Sprintf("%d rows of different lengths", a.Rows)
		}
		line("  from %d on: %d in %s", a.At, a.Fuses, rows)
	}
	for _, one := range f.Fields {
		line("field %s: %s", tool.Text(one.Name), tool.Text(one.Value))
	}
	if f.Vectors > 0 {
		line("test vectors: %d", f.Vectors)
	}
	for _, one := range f.checksums() {
		switch {
		case one.Is == "":
		case one.Right == nil:
			line("%s: none, and it is %s", one.name, one.Is)
		case *one.Right:
			line("%s: %s, right", one.name, one.Is)
		default:
			line("%s: wrong, as it is %s, and the file says %s", one.name, one.Is, tool.Text(one.Stated))
		}
	}
	for _, d := range f.Damage {
		line("! %s", d)
	}
	return err
}
