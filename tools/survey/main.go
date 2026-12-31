// SPDX-License-Identifier: BSD-3-Clause

// Command survey tells what is where in an image or a dump of memory.
package main

import (
	"cmp"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/tools/internal/scan"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

func main() { os.Exit(program.Main(root(), "")) }

func root() *cobra.Command {
	return tool.New("survey", "Tell what is where in an image or a dump of memory",
		`Survey takes the first look at a file of which nothing is known, such as the image of a flash memory or a dump of memory.
It reads the file once, takes little memory, and unpacks nothing.`,
		list(), find())
}

const (
	minBlock = 4 << 10
	maxBlock = 1 << 20
	maxFound = 100_000 // what is listed. The rest is only counted
	inARow   = 4       // the findings of a kind that people get, one after the other
)

// blockFor returns the size of a block with which an area has at most some thousands.
func blockFor(size int64) int {
	block := minBlock
	for block < maxBlock && size/int64(block) > 4096 {
		block *= 2
	}
	return block
}

type surveyed struct {
	At        int64     `json:"at"`
	Size      int64     `json:"size"`
	Block     int       `json:"block"` // what the entropy is taken of
	Stretches []stretch `json:"stretches"`
	Found     []finding `json:"found"`
	More      int64     `json:"more"` // findings that are not listed
}

func survey(a *scan.Area, block int) (*surveyed, error) {
	all := &surveyed{Size: a.Size, Block: block, Found: []finding{}}
	patterns := make([]scan.Pattern, len(marks))
	passed := map[string]int64{} // the end of the last archive, whose entries begin as it does
	for i, m := range marks {
		patterns[i] = scan.Pattern{Is: []byte(m.is), Hit: func(at int64) {
			if at -= m.back; at < 0 || at < passed[m.kind] {
				return
			}
			size, about, ok := m.check(a, at)
			if !ok {
				return
			}
			if m.kind == "cpio" {
				passed[m.kind] = at + size
			}
			f := finding{at, size, size == cut || size > a.Size-at, m.kind, about}
			if size == cut {
				f.Size = 0
			}
			if len(all.Found) == maxFound {
				all.More++
				return
			}
			all.Found = append(all.Found, f)
		}}
	}
	k := blocks{size: block}
	if err := a.Look(patterns, k.add); err != nil {
		return nil, err
	}
	all.Stretches = k.joined()
	slices.SortStableFunc(all.Found, func(a, b finding) int { return cmp.Compare(a.At, b.At) })
	return all, nil
}

func list() *cobra.Command {
	var r tool.Region
	var every, asJSON bool
	c := r.Flags(&cobra.Command{
		Use:   "list",
		Short: "Print what is where",
		Long: `List prints two things in one list, by their offsets in the image. At the left are the stretches that are
alike, with the entropy of their bytes, from 0 to 8 bits: what is erased (0xff), zero or filled with another byte; text; data,
which code is too; and what is dense, so compressed, encrypted or random. Behind them, further to the right, is what begins there
and is known by its head, with its size if the head says it.

What begins like something is looked at more closely, but it may still be there by chance, or be damaged further on.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return r.Read(func(a *scan.Area) error {
				all, err := survey(a, blockFor(a.Size))
				if err != nil {
					return err
				}
				all.At = r.At()
				for i := range all.Stretches {
					all.Stretches[i].At += all.At
				}
				for i := range all.Found {
					all.Found[i].At += all.At
				}
				if asJSON {
					return tool.Print(c, all)
				}
				return write(c.OutOrStdout(), all, every)
			})
		},
	}, "the part to look at")
	c.Flags().BoolVar(&every, "all", false, "print each finding, also if many of a kind follow one another")
	tool.AsJSON(c, &asJSON)
	return c
}

func write(w io.Writer, all *surveyed, every bool) error {
	found := all.Found
	for _, s := range all.Stretches {
		about := fmt.Sprintf("entropy %.1f", s.Entropy)
		if s.Fill != nil {
			about = ""
			if s.Kind == filled {
				about = fmt.Sprintf("with 0x%02x", *s.Fill)
			}
		}
		if err := line(w, s.At, s.Size, s.Kind, about); err != nil {
			return err
		}
		n := 0
		for n < len(found) && found[n].At < s.end() {
			n++
		}
		if err := writeFound(w, found[:n], every); err != nil {
			return err
		}
		found = found[n:]
	}
	if all.More > 0 {
		_, err := fmt.Fprintf(w, "%d more findings are not listed\n", all.More)
		return err
	}
	return nil
}

func writeFound(w io.Writer, found []finding, every bool) error {
	for i := 0; i < len(found); {
		row := i
		for row < len(found) && found[row].Kind == found[i].Kind {
			row++
		}
		shown := row
		if !every && row-i > inARow {
			shown = i + inARow - 1
		}
		for _, f := range found[i:shown] {
			about := tool.Text(f.About)
			if f.Past {
				about = with(about, "past the end of the image")
			}
			if err := line(w, f.At, f.Size, "  "+f.Kind, about); err != nil {
				return err
			}
		}
		if shown < row {
			about := fmt.Sprintf("%d more, the last at 0x%x", row-shown, found[row-1].At)
			if err := line(w, found[shown].At, 0, "  "+found[i].Kind, about); err != nil {
				return err
			}
		}
		i = row
	}
	return nil
}

func line(w io.Writer, at, size int64, kind, about string) error {
	much := ""
	if size > 0 {
		much = fmt.Sprintf("0x%x", size)
	}
	_, err := fmt.Fprintf(w, "%-12s %-11s %s", fmt.Sprintf("0x%x", at), much, kind)
	if err == nil && about != "" {
		_, err = fmt.Fprintf(w, ": %s", about)
	}
	if err == nil {
		_, err = fmt.Fprintln(w)
	}
	return err
}

const (
	maxPattern  = 4096
	maxPatterns = 64
)

type sought struct {
	Bytes string  `json:"bytes"` // in hexadecimal digits
	Count int64   `json:"count"`
	At    []int64 `json:"at"`
}

func find() *cobra.Command {
	var r tool.Region
	var texts, hexes []string
	var most int
	var asJSON bool
	c := r.Flags(&cobra.Command{
		Use:   "find",
		Short: "Print where the image has a text, or other bytes",
		Long: `Find prints for each text, and then for each of the other bytes, how often the image has them and at which
offsets. All are looked for in one pass. They may overlap. If the image has none of them, that is an error.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			var names []string
			var patterns []scan.Pattern
			for _, t := range texts {
				names, patterns = append(names, tool.Text(t)), append(patterns, scan.Pattern{Is: []byte(t)})
			}
			for _, h := range hexes {
				b, err := hex.DecodeString(h)
				if err != nil {
					return exitcode.Usagef("--hex %q is not in hexadecimal digits, two for each byte", h)
				}
				names, patterns = append(names, h), append(patterns, scan.Pattern{Is: b})
			}
			if len(patterns) > maxPatterns {
				return exitcode.Usagef("it looks for at most %d at once", maxPatterns)
			}
			if most < 0 {
				return exitcode.Usagef("--most is at least 0")
			}
			all := make([]sought, len(patterns))
			for i := range patterns {
				p := &patterns[i]
				if len(p.Is) == 0 || len(p.Is) > maxPattern {
					return exitcode.Usagef("what is looked for has 1 to %d bytes", maxPattern)
				}
				all[i] = sought{Bytes: hex.EncodeToString(p.Is), At: []int64{}}
				p.Hit = func(at int64) {
					if all[i].Count++; len(all[i].At) < most {
						all[i].At = append(all[i].At, at+r.At())
					}
				}
			}
			return r.Read(func(a *scan.Area) error {
				if err := a.Look(patterns, nil); err != nil {
					return err
				}
				if !slices.ContainsFunc(all, func(s sought) bool { return s.Count > 0 }) {
					return errors.New("it has none of them")
				}
				if asJSON {
					return tool.Print(c, all)
				}
				return writeSought(c.OutOrStdout(), names, all)
			})
		},
	}, "the part to look at")
	c.Flags().StringArrayVar(&texts, "text", nil, "a `text` to look for, as it is. It can be given again")
	c.Flags().StringArrayVar(&hexes, "hex", nil, "bytes to look for, in `hex`. It can be given again")
	c.MarkFlagsOneRequired("text", "hex")
	c.Flags().IntVar(&most, "most", 1000, "how many offsets of each are printed. All are counted")
	tool.AsJSON(c, &asJSON)
	return c
}

func writeSought(w io.Writer, names []string, all []sought) error {
	for i, s := range all {
		if _, err := fmt.Fprintf(w, "%s: %d\n", names[i], s.Count); err != nil {
			return err
		}
		for _, at := range s.At {
			if _, err := fmt.Fprintf(w, "0x%x\n", at); err != nil {
				return err
			}
		}
		if more := s.Count - int64(len(s.At)); more > 0 {
			if _, err := fmt.Fprintf(w, "and %d more\n", more); err != nil {
				return err
			}
		}
	}
	return nil
}
