// SPDX-License-Identifier: BSD-3-Clause

// Command fit lists, extracts and replaces the members of a flattened image tree, in which boot loaders keep a kernel with what
// belongs to it.
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

func main() { os.Exit(program.Main(root(), "")) }

func root() *cobra.Command {
	return tool.New("fit", "List, extract and replace the members of an image tree",
		`Fit works on a flattened image tree (FIT): a device tree in which a boot loader keeps a kernel, device trees and file
systems, with their hashes. The data of a member may be in the tree or behind it. Fit neither checks nor makes signatures.`,
		list(), extract(), replace())
}

const maxMember = 1 << 30 // the bytes of a file that takes the place of a member

// place is where an image tree is.
type place struct {
	by *cobra.Command
	in string
	at tool.Number
}

func (p *place) flags(c *cobra.Command) *cobra.Command {
	p.by = c
	tool.In(c, &p.in)
	tool.At(c, &p.at, "the image tree")
	return c
}

func (p *place) read(do func(*fit) error) error {
	image, err := tool.Open(p.by.Context(), p.in)
	if err != nil {
		return err
	}
	defer image.Close()
	f, err := open(image, int64(p.at))
	if err != nil {
		return err
	}
	return do(f)
}

type listed struct {
	Size           int             `json:"size"` // of the tree
	Members        []listedMember  `json:"members"`
	Configurations []configuration `json:"configurations"`
}

type listedMember struct {
	Name        string       `json:"name"`
	Type        string       `json:"type"`
	Compression string       `json:"compression"`
	Description string       `json:"description"`
	Size        int          `json:"size"`
	At          *int64       `json:"at,omitempty"` // in the image, if it is behind the tree
	Encrypted   bool         `json:"encrypted"`
	Hashes      []listedHash `json:"hashes"`
	Signatures  []string     `json:"signatures"`
}

type listedHash struct {
	Algorithm string `json:"algorithm"`
	State     string `json:"state"`
}

type configuration struct {
	Name       string   `json:"name"`
	Default    bool     `json:"default"`
	Uses       []use    `json:"uses"`
	Signatures []string `json:"signatures"`
}

func describe(f *fit) listed {
	all := listed{Size: len(f.b), Configurations: []configuration{}}
	for i := range f.members {
		m := &f.members[i]
		one := listedMember{Name: m.name, Type: m.kind, Compression: m.compression, Description: m.description,
			Size: len(m.data), Encrypted: m.encrypted, Hashes: []listedHash{}, Signatures: append([]string{}, m.signatures...)}
		if m.start >= 0 {
			one.At = &m.start
		}
		for _, h := range m.hashes {
			state := "right"
			if is, err := h.of(m.data); err != nil {
				state = "unknown"
			} else if !bytes.Equal(is, h.value) {
				state = "wrong"
			}
			one.Hashes = append(one.Hashes, listedHash{h.algorithm, state})
		}
		all.Members = append(all.Members, one)
	}
	for _, c := range f.configs {
		all.Configurations = append(all.Configurations, configuration{c.name, c.isDefault,
			append([]use{}, c.uses...), append([]string{}, c.signatures...)})
	}
	return all
}

func list() *cobra.Command {
	var p place
	var asJSON bool
	c := p.flags(&cobra.Command{
		Use:   "list",
		Short: "Print the members, whether their hashes are right, and what is signed",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return p.read(func(f *fit) error {
				if asJSON {
					return tool.Print(c, describe(f))
				}
				return write(c.OutOrStdout(), describe(f))
			})
		},
	})
	tool.AsJSON(c, &asJSON)
	return c
}

func write(w io.Writer, all listed) error {
	var b bytes.Buffer
	for _, m := range all.Members {
		fmt.Fprintf(&b, "member %s: %d bytes", tool.Text(m.Name), m.Size)
		if m.At != nil {
			fmt.Fprintf(&b, " at 0x%x", *m.At)
		}
		for _, one := range []struct{ name, value string }{
			{"type", m.Type}, {"compression", m.Compression}, {"description", m.Description}} {
			if one.value != "" {
				fmt.Fprintf(&b, ", %s %s", one.name, tool.Text(one.value))
			}
		}
		if m.Encrypted {
			b.WriteString(", encrypted")
		}
		b.WriteByte('\n')
		for _, h := range m.Hashes {
			fmt.Fprintf(&b, "    hash %s: %s\n", tool.Text(h.Algorithm), h.State)
		}
		signatures(&b, m.Signatures)
	}
	for _, c := range all.Configurations {
		fmt.Fprintf(&b, "configuration %s", tool.Text(c.Name))
		if c.Default {
			b.WriteString(", the default")
		}
		b.WriteByte('\n')
		for _, u := range c.Uses {
			fmt.Fprintf(&b, "    %s: %s", u.As, tool.Text(u.Member))
			if !u.There {
				b.WriteString(", which is not there")
			}
			b.WriteByte('\n')
		}
		signatures(&b, c.Signatures)
	}
	_, err := b.WriteTo(w)
	return err
}

func signatures(b *bytes.Buffer, paths []string) {
	for _, path := range paths {
		fmt.Fprintf(b, "    signature %s, not checked\n", tool.Text(path))
	}
}

func extract() *cobra.Command {
	var p place
	var out string
	var damaged bool
	c := p.flags(&cobra.Command{
		Use:   "extract MEMBER",
		Short: "Copy the data of a member to a file",
		Long: `Extract copies the data of a member as it is, so it stays compressed or encrypted. If one of its hashes is wrong,
that is refused, unless --damaged is given.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return p.read(func(f *fit) error {
				m, err := f.find(args[0])
				if err != nil {
					return err
				}
				for _, h := range m.hashes {
					is, err := h.of(m.data)
					if err == nil && !bytes.Equal(is, h.value) {
						err = fmt.Errorf("the hash %s of %s is wrong", tool.Text(h.algorithm), tool.Text(m.name))
						if !damaged {
							return fmt.Errorf("%s: %w. --damaged copies the data nevertheless", p.in, err)
						}
					}
					if err != nil {
						fmt.Fprintln(c.ErrOrStderr(), err)
					}
				}
				return tool.Create(c.Context(), out, func(w io.Writer) error { _, err := w.Write(m.data); return err })
			})
		},
	})
	tool.OutFile(c, &out)
	_ = c.MarkFlagRequired("out")
	c.Flags().BoolVar(&damaged, "damaged", false, "copy the data also if a hash of it is wrong")
	return c
}

func replace() *cobra.Command {
	var p place
	var out tool.Out
	var size tool.Number
	var how choice
	c := p.flags(&cobra.Command{
		Use:   "replace MEMBER FILE",
		Short: "Give a member other data, and make its hashes right",
		Long: `Replace puts a file in the place of the data of a member, as it is, and makes the hashes of the member right.
Neither the tree nor the image changes its size. For smaller data the member gets a smaller size, or with --pad zero bytes, over
which the hashes then go. Larger data is refused if there is no room before what is behind it, unless --move is given.

It makes no signature. If one is over the member, it stays as it is, no longer holds, and is named on the standard error.
What checks it will refuse the image.`,
		Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			how.region = int64(size)
			data, err := tool.File(c.Context(), args[1], maxMember)
			if err != nil {
				return err
			}
			return p.read(func(f *fit) error {
				m, err := f.find(args[0])
				if err != nil {
					return err
				}
				patches, err := f.replace(m, data, how)
				if err != nil {
					return err
				}
				if err := out.Change(f.image, patches...); err != nil {
					return err
				}
				for _, path := range f.signed(m) {
					fmt.Fprintf(c.ErrOrStderr(), "the signature %s no longer holds\n", tool.Text(path))
				}
				return nil
			})
		},
	})
	out.Flags(c)
	out.Backup(c)
	c.Flags().BoolVar(&how.pad, "pad", false, "put zero bytes behind smaller data, so that the size of the member stays")
	c.Flags().BoolVar(&how.move, "move", false, "let larger data move what is behind it")
	c.Flags().Var(&size, "size", "the size of the region for the tree and all behind it, for a last member that grows")
	return c
}
