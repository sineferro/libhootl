// SPDX-License-Identifier: BSD-3-Clause

// Command ubootenv prints and changes the variables that U-Boot keeps in an image of flash memory.
package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/firmware/ubootenv"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

func main() { os.Exit(program.Main(root(), "")) }

func root() *cobra.Command {
	return tool.New("ubootenv", "Print and change the variables of U-Boot in an image",
		`Ubootenv prints and changes the variables that U-Boot keeps in flash memory. The image may be that of the whole
flash, with --at and --size for the place of the variables, or a file with them alone.`, list(), get(), set(), remove())
}

const maxRegion = 16 << 20

var errSum = errors.New("there are no variables there: the checksum does not hold")

// place is where the variables are.
type place struct {
	in                  string
	at, size, redundant tool.Number
	twice               bool
	form                ubootenv.Form
}

func (p *place) flags(c *cobra.Command) *cobra.Command {
	tool.In(c, &p.in)
	tool.At(c, &p.at, "the region of the variables")
	c.Flags().Var(&p.size, "size", "the size of the region, or 0 for all up to the end of the image")
	c.Flags().Var(&p.redundant, "redundant", "where the second copy begins, if the variables are kept twice")
	c.Flags().BoolVar(&p.form.BigEndian, "big-endian", false, "the checksum is big endian, as on a processor that is")
	return c
}

// regions is what an image has: one region, or both copies.
type regions struct {
	image *tool.Image
	b     [][]byte
	vars  ubootenv.Vars
	reads bool
	// current is the copy that counts.
	current int
}

func (p *place) read(c *cobra.Command) (*regions, error) {
	p.twice = c.Flags().Changed("redundant")
	if apart := p.at - p.redundant; p.twice && (p.size == 0 || max(apart, -apart) < p.size) {
		return nil, exitcode.Usagef("--redundant needs a --size, and copies that do not overlap")
	}
	image, err := tool.Open(c.Context(), p.in)
	if err != nil {
		return nil, err
	}
	r := &regions{image: image}
	places := []tool.Number{p.at}
	if p.twice {
		places = append(places, p.redundant)
	}
	for _, at := range places {
		b, err := image.Bytes(int64(at), int64(p.size), maxRegion)
		if err != nil {
			image.Close()
			return nil, err
		}
		r.b = append(r.b, b)
	}
	if p.twice {
		r.vars, r.current, r.reads = p.form.ReadCopies(r.b[0], r.b[1])
	} else {
		r.vars, r.reads = p.form.Read(r.b[0])
	}
	return r, nil
}

// have is read for a command that only looks.
func (p *place) have(c *cobra.Command) (*regions, error) {
	r, err := p.read(c)
	if err != nil {
		return nil, err
	}
	r.image.Close()
	if !r.reads {
		return nil, fmt.Errorf("%s: %w", p.in, errSum)
	}
	return r, nil
}

func (p *place) write(r *regions, v ubootenv.Vars, out *tool.Out) (err error) {
	var a, b []byte
	if p.twice {
		a, b, err = p.form.WriteCopies(v, r.b[0], r.b[1])
	} else {
		a, err = p.form.Write(v, len(r.b[0]))
	}
	if errors.Is(err, ubootenv.ErrFull) {
		return fmt.Errorf("%s: the variables take %d bytes, and do not fit", p.in, v.Size())
	}
	if err != nil {
		return err
	}
	patches := []tool.Patch{{At: int64(p.at), Data: a}}
	if p.twice {
		patches = append(patches, tool.Patch{At: int64(p.redundant), Data: b})
	}
	return out.Change(r.image, patches...)
}

func list() *cobra.Command {
	var p place
	var asJSON bool
	c := p.flags(&cobra.Command{
		Use:   "list",
		Short: "Print all variables",
		Long: `List prints each variable as NAME=VALUE. With --json, one that is no UTF-8 has another field, bytes, with
NAME=VALUE in base64, as the text cannot have it whole.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			r, err := p.have(c)
			if err != nil {
				return err
			}
			if asJSON {
				type variable struct {
					Name  string `json:"name"`
					Value string `json:"value"`
					Bytes []byte `json:"bytes,omitempty"` // of name, = and value, if they are no UTF-8
				}
				all := struct {
					Size      int        `json:"size"`
					Used      int        `json:"used"`
					Copy      *int       `json:"copy,omitempty"`
					Variables []variable `json:"variables"`
				}{Size: len(r.b[0]), Used: r.vars.Size(), Variables: []variable{}}
				if p.twice {
					all.Used++ // the flag
					all.Copy = &r.current
				}
				for _, v := range r.vars {
					one := variable{Name: v.Name, Value: v.Value}
					if both := v.Name + "=" + v.Value; !utf8.ValidString(both) {
						one.Bytes = []byte(both)
					}
					all.Variables = append(all.Variables, one)
				}
				return tool.Print(c, all)
			}
			for _, v := range r.vars {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "%s=%s\n", tool.Text(v.Name), tool.Text(v.Value)); err != nil {
					return err
				}
			}
			return nil
		},
	})
	tool.AsJSON(c, &asJSON)
	return c
}

func find(v ubootenv.Vars, name string) int {
	return slices.IndexFunc(v, func(o ubootenv.Var) bool { return o.Name == name })
}

func get() *cobra.Command {
	var p place
	return p.flags(&cobra.Command{
		Use:   "get NAME",
		Short: "Print the value of a variable",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			r, err := p.have(c)
			if err != nil {
				return err
			}
			i := find(r.vars, args[0])
			if i < 0 {
				return fmt.Errorf("%s: there is no variable %s", p.in, args[0])
			}
			_, err = fmt.Fprintln(c.OutOrStdout(), r.vars[i].Value)
			return err
		},
	})
}

func set() *cobra.Command {
	var p place
	var out tool.Out
	var fresh, behind, before bool
	c := p.flags(&cobra.Command{
		Use:   "set NAME=VALUE...",
		Short: "Set variables, and make the checksum right",
		Long: `Set gives variables a value, new ones too, and makes the checksum right. Of variables that are kept twice both
copies get the same.

An entry without = is not kept, and of several of the same name only the last value is, as U-Boot reads them.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if fresh && p.size == 0 { // all of the region is written, and what is behind the variables may be a kernel
				return exitcode.Usagef("--new needs a --size: all behind the variables is overwritten up to that")
			}
			var want ubootenv.Vars
			for _, arg := range args {
				name, value, ok := strings.Cut(arg, "=")
				if !ok || name == "" {
					return exitcode.Usagef("%q is not NAME=VALUE", arg)
				}
				want = append(want, ubootenv.Var{Name: name, Value: value})
			}
			r, err := p.read(c)
			if err != nil {
				return err
			}
			defer r.image.Close()
			if !r.reads && !fresh {
				return fmt.Errorf("%s: %w. With --new these would be the first", p.in, errSum)
			}
			if r.reads && fresh {
				return fmt.Errorf("%s: there are variables already, which --new would lose", p.in)
			}
			for _, v := range want {
				at := find(r.vars, v.Name)
				if (behind || before) && at < 0 {
					return fmt.Errorf("%s: there is no variable %s", p.in, v.Name)
				}
				if behind {
					v.Value = r.vars[at].Value + " " + v.Value
				} else if before {
					v.Value += " " + r.vars[at].Value
				}
				r.vars = ubootenv.Merge(r.vars, []ubootenv.Var{v})
			}
			return p.write(r, r.vars, &out)
		},
	})
	out.Flags(c)
	out.Backup(c)
	c.Flags().BoolVar(&behind, "append", false, "put VALUE behind the present value, with a space between them")
	c.Flags().BoolVar(&before, "prepend", false, "put VALUE before the present value, with a space between them")
	c.Flags().BoolVar(&fresh, "new", false, "there are no variables yet: begin with those that are given, in a region of --size")
	c.MarkFlagsMutuallyExclusive("append", "prepend", "new")
	return c
}

func remove() *cobra.Command {
	var p place
	var out tool.Out
	c := p.flags(&cobra.Command{
		Use:   "delete NAME...",
		Short: "Delete variables, and make the checksum right",
		Long: `Delete takes variables away, and makes the checksum right.

An entry without = is not kept, and of several of the same name only the last value is, as U-Boot reads them.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			r, err := p.read(c)
			if err != nil {
				return err
			}
			defer r.image.Close()
			if !r.reads {
				return fmt.Errorf("%s: %w", p.in, errSum)
			}
			for _, name := range args {
				i := find(r.vars, name)
				if i < 0 {
					return fmt.Errorf("%s: there is no variable %s", p.in, name)
				}
				r.vars = slices.Delete(r.vars, i, i+1)
			}
			return p.write(r, r.vars, &out)
		},
	})
	out.Flags(c)
	out.Backup(c)
	return c
}
