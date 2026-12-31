// SPDX-License-Identifier: BSD-3-Clause

// Command fdt prints and changes the device trees in an image.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/firmware/fdt"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

func main() { os.Exit(program.Main(root(), "")) }

func root() *cobra.Command {
	return tool.New("fdt", "Print and change the device trees in an image",
		`Fdt prints and changes flattened device trees, also within a larger image. A change keeps the size of the tree.

It writes values as the source of a device tree does: strings as "a", "b", numbers of 32 bits as <0x1 0x2>, bytes as
[00 ff], and nothing for a property without a value. The tree itself does not say which a value is, so that is a guess.`,
		find(), list(), nodes(), get(), set(), remove(), add(), create())
}

func find() *cobra.Command {
	var in string
	var asJSON bool
	c := &cobra.Command{
		Use:   "find",
		Short: "Print where the image has device trees, and their sizes",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			image, err := tool.Open(c.Context(), in)
			if err != nil {
				return err
			}
			defer image.Close()
			type found struct {
				At   int64 `json:"at"`
				Size int64 `json:"size"`
			}
			all := []found{}
			for place, err := range fdt.Find(image, image.Size) {
				if err != nil {
					return fmt.Errorf("%s: %w", in, err)
				}
				if _, _, err := image.Tree(place.At); err == nil {
					all = append(all, found(place))
				}
			}
			if len(all) == 0 {
				return fmt.Errorf("%s: there is no whole device tree in it", in)
			}
			if asJSON {
				return tool.Print(c, all)
			}
			for _, one := range all {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "0x%x %d\n", one.At, one.Size); err != nil {
					return err
				}
			}
			return nil
		},
	}
	tool.In(c, &in)
	tool.AsJSON(c, &asJSON)
	return c
}

// place is where a tree is.
type place struct {
	by *cobra.Command
	in string
	at tool.Number
}

func (p *place) flags(c *cobra.Command) *cobra.Command {
	p.by = c
	tool.In(c, &p.in)
	tool.At(c, &p.at, "the tree")
	return c
}

func (p *place) read(do func(*tool.Image, *fdt.Tree, []byte) error) error {
	image, err := tool.Open(p.by.Context(), p.in)
	if err != nil {
		return err
	}
	defer image.Close()
	tree, b, err := image.Tree(int64(p.at))
	if err != nil {
		return err
	}
	return do(image, tree, b)
}

// change makes a change of the tree, and writes the image with it.
func (p *place) change(out *tool.Out, do func(*fdt.Tree) error) error {
	return p.read(func(image *tool.Image, tree *fdt.Tree, b []byte) error {
		if err := do(tree); err != nil {
			return fmt.Errorf("%s: %w", p.in, err)
		}
		return out.Change(image, tool.Patch{At: int64(p.at), Data: b})
	})
}

const shown = 64 // the bytes of a value that list prints, unless it is text

func list() *cobra.Command {
	var p place
	var asJSON bool
	c := p.flags(&cobra.Command{
		Use:   "list",
		Short: "Print all nodes and properties",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return p.read(func(_ *tool.Image, tree *fdt.Tree, _ []byte) error {
				if asJSON {
					return tool.Print(c, describe(tree))
				}
				return write(c.OutOrStdout(), tree)
			})
		},
	})
	tool.AsJSON(c, &asJSON)
	return c
}

type described struct {
	Size  int    `json:"size"`
	Nodes []node `json:"nodes"`
}

type node struct {
	Path       string  `json:"path"`
	Properties []value `json:"properties"`
}

type value struct {
	Name  string  `json:"name"`
	Size  int     `json:"size"`
	Value *string `json:"value,omitempty"` // not there if it is long
}

func describe(tree *fdt.Tree) described {
	all := described{Size: tree.Size()}
	for path, n := range tree.Nodes() {
		one := node{path, []value{}}
		for name, v := range n.Properties() {
			says := value{Name: name, Size: len(v)}
			if len(v) <= shown || isText(v) {
				text := format(v)
				says.Value = &text
			}
			one.Properties = append(one.Properties, says)
		}
		all.Nodes = append(all.Nodes, one)
	}
	return all
}

func write(w io.Writer, tree *fdt.Tree) error {
	for _, n := range describe(tree).Nodes {
		if _, err := fmt.Fprintln(w, tool.Text(n.Path)); err != nil {
			return err
		}
		for _, v := range n.Properties {
			line := "    " + tool.Text(v.Name)
			switch {
			case v.Value == nil:
				line += fmt.Sprintf(" (%d bytes)", v.Size)
			case v.Size > 0:
				line += " = " + *v.Value
			}
			if _, err := fmt.Fprintln(w, line); err != nil {
				return err
			}
		}
	}
	return nil
}

func nodes() *cobra.Command {
	var p place
	var compatible string
	var reg tool.Number
	c := p.flags(&cobra.Command{
		Use:   "nodes",
		Short: "Print the paths of the nodes for a kind of hardware, or with registers at an address",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return p.read(func(_ *tool.Image, tree *fdt.Tree, _ []byte) error {
				all := tree.Compatible(compatible)
				if c.Flags().Changed("reg") {
					all = tree.At(uint64(reg)) //nolint:gosec // it is not negative
				}
				found := false
				for path := range all {
					found = true
					if _, err := fmt.Fprintln(c.OutOrStdout(), tool.Text(path)); err != nil {
						return err
					}
				}
				if !found {
					return fmt.Errorf("%s: there is no such node", p.in)
				}
				return nil
			})
		},
	})
	c.Flags().StringVar(&compatible, "compatible", "", "the nodes whose property compatible has this `text`")
	c.Flags().Var(&reg, "reg", "the nodes with registers that begin at this address of their bus")
	c.MarkFlagsOneRequired("compatible", "reg")
	c.MarkFlagsMutuallyExclusive("compatible", "reg")
	return c
}

func get() *cobra.Command {
	var p place
	var raw bool
	c := p.flags(&cobra.Command{
		Use:   "get PATH PROPERTY",
		Short: "Print the value of a property",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			return p.read(func(_ *tool.Image, tree *fdt.Tree, _ []byte) error {
				n, ok := tree.Node(args[0])
				if !ok {
					return fmt.Errorf("%s: %w: %s", p.in, fdt.ErrNode, args[0])
				}
				v, ok := n.Property(args[1])
				if !ok {
					return fmt.Errorf("%s: %s has no property %s", p.in, args[0], args[1])
				}
				if !raw {
					v = []byte(format(v) + "\n")
				}
				_, err := c.OutOrStdout().Write(v)
				return err
			})
		},
	})
	c.Flags().BoolVar(&raw, "raw", false, "write the bytes as they are")
	return c
}

func set() *cobra.Command {
	var p place
	var out tool.Out
	c := p.flags(&cobra.Command{
		Use:   "set PATH PROPERTY VALUE",
		Short: "Give a property a value",
		Long: `Set gives a property a value, or adds it to its node. The size of the tree stays: without room nothing changes.
VALUE is strings as '"a", "b"', numbers of 32 bits as '<1 0x2>', bytes as '[00 ff]', a list of these, or ''.`,
		Args: cobra.ExactArgs(3),
		RunE: func(_ *cobra.Command, args []string) error {
			v, err := parse(args[2])
			if err != nil {
				return exitcode.Usage.Of(err)
			}
			return p.change(&out, func(tree *fdt.Tree) error { return tree.Set(args[0], args[1], v) })
		},
	})
	out.Flags(c)
	out.Backup(c)
	return c
}

func remove() *cobra.Command {
	var p place
	var out tool.Out
	c := p.flags(&cobra.Command{
		Use:   "delete PATH PROPERTY",
		Short: "Delete a property, whose bytes are then room for others",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return p.change(&out, func(tree *fdt.Tree) error { return tree.Delete(args[0], args[1]) })
		},
	})
	out.Flags(c)
	out.Backup(c)
	return c
}

func add() *cobra.Command {
	var p place
	var out tool.Out
	c := p.flags(&cobra.Command{
		Use:   "add PATH",
		Short: "Add a node without properties",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return p.change(&out, func(tree *fdt.Tree) error { return tree.Add(args[0]) })
		},
	})
	out.Flags(c)
	out.Backup(c)
	return c
}

func create() *cobra.Command {
	var out string
	var size tool.Number
	c := &cobra.Command{
		Use:   "new",
		Short: "Write a tree with only a root in it",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if size > tool.MaxTree {
				return exitcode.Usagef("--size is at most %d", tool.MaxTree)
			}
			b, err := fdt.New(int(size))
			if errors.Is(err, fdt.ErrRoom) {
				return exitcode.Usagef("a tree does not fit in a --size of %d", size)
			}
			if err != nil {
				return err
			}
			return tool.Create(c.Context(), out, func(w io.Writer) error { _, err := w.Write(b); return err })
		},
	}
	tool.OutFile(c, &out)
	_ = c.MarkFlagRequired("out")
	c.Flags().Var(&size, "size", "the size of the tree, which stays: leave room for what comes into it")
	_ = c.MarkFlagRequired("size")
	return c
}
