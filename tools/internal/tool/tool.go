// SPDX-License-Identifier: BSD-3-Clause

// Package tool is what the programs of this module share: their command line, the way they read a part of an image, and the way
// they write a file, whole or not at all.
package tool

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
)

const (
	done  = "done"
	not   = "the image does not allow it: it is damaged, does not have what was asked for, or has no room. Nothing was written"
	usage = "the command line is wrong, or a file that it names cannot be read or written"

	interrupted = "a signal ended it, as Ctrl-C does. Nothing was written"
)

// New returns the root command of a program. Its commands end with 0, 1, 2 or 130, which mean the same in every program.
func New(name, short, long string, commands ...*cobra.Command) *cobra.Command {
	for _, c := range commands {
		does := c.RunE
		c.RunE = func(c *cobra.Command, args []string) error {
			c.SetOut(until{c.Context(), c.OutOrStdout()}) // what was read when a signal came may not be all
			err := does(c, args)
			if err != nil && c.Context().Err() != nil {
				return c.Context().Err() // without a code, so that it counts as interrupted
			}
			return coded(err)
		}
		if c.Long == "" {
			c.Long = c.Short + "."
		}
		program.Exits(c, program.Exit{Code: exitcode.Done, Text: done}, program.Exit{Code: exitcode.Findings, Text: not},
			program.Exit{Code: exitcode.Usage, Text: usage}, program.Exit{Code: exitcode.Interrupted, Text: interrupted})
		c.Long = strings.Replace(c.Long, "\n  5   internal error", "", 1) // no error stays without a code
	}
	root := program.New(name, short, long, commands...)
	root.PersistentPreRunE = program.NoneEmpty
	return root
}

// coded gives an error the code of a file that the user named if the system refused one, and else that of the image.
func coded(err error) error {
	_, path := errors.AsType[*fs.PathError](err)
	_, link := errors.AsType[*os.LinkError](err)
	if path || link {
		return exitcode.Usage.Of(err)
	}
	return exitcode.Findings.Of(err)
}

// Number is the value of a flag that is a size or an offset: decimal, or hexadecimal after 0x.
type Number int64

// ParseNumber reads a size or an offset.
func ParseNumber(s string) (int64, error) {
	digits, base := s, 10
	if hex, is := strings.CutPrefix(s, "0x"); is {
		digits, base = hex, 16
	}
	// ParseInt takes a sign, which no size has.
	n, err := strconv.ParseInt(digits, base, 64)
	if err != nil || digits[0] == '+' || digits[0] == '-' {
		return 0, fmt.Errorf("%q is no size or offset: write it in decimal, or in hexadecimal after 0x", s)
	}
	return n, nil
}

// Set is of pflag.Value, as are String and Type.
func (n *Number) Set(s string) error {
	v, err := ParseNumber(s)
	*n = Number(v)
	return err
}

func (n *Number) String() string { return strconv.FormatInt(int64(*n), 10) }

// Type is the word for the value in the help.
func (n *Number) Type() string { return "number" }

// In adds the flag --in, which every command that reads an image needs.
func In(c *cobra.Command, in *string) {
	c.Flags().StringVar(in, "in", "", "the `file` with the image")
	_ = c.MarkFlagRequired("in")
}

// At adds the flag --at.
func At(c *cobra.Command, at *Number, what string) {
	c.Flags().Var(at, "at", "where "+what+" begins in the image")
}

// AsJSON adds the flag --json.
func AsJSON(c *cobra.Command, is *bool) {
	c.Flags().BoolVar(is, "json", false, "print JSON, for a script")
}

// Print writes v as JSON.
func Print(c *cobra.Command, v any) error {
	e := json.NewEncoder(c.OutOrStdout())
	e.SetIndent("", "  ")
	e.SetEscapeHTML(false)
	return e.Encode(v)
}

// Text returns s, quoted if it has something in it that a terminal would not show as it is.
func Text(s string) string {
	if strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) || r == unicode.ReplacementChar }) {
		return strconv.Quote(s)
	}
	return s
}

// Mode returns a mode as ls writes it.
func Mode(m fs.FileMode) string {
	kind := byte('?')
	for _, k := range []struct {
		mode fs.FileMode
		as   byte
	}{{0, '-'}, {fs.ModeDir, 'd'}, {fs.ModeSymlink, 'l'}, {fs.ModeNamedPipe, 'p'}, {fs.ModeSocket, 's'},
		{fs.ModeDevice, 'b'}, {fs.ModeDevice | fs.ModeCharDevice, 'c'}} {
		if m.Type() == k.mode {
			kind = k.as
		}
	}
	b := []byte(m.Perm().String())
	b[0] = kind
	for _, s := range []struct {
		mode fs.FileMode
		at   int
		as   string // with the right to execute, and without
	}{{fs.ModeSetuid, 3, "sS"}, {fs.ModeSetgid, 6, "sS"}, {fs.ModeSticky, 9, "tT"}} {
		if m&s.mode == 0 {
			continue
		}
		if b[s.at] == 'x' {
			b[s.at] = s.as[0]
		} else {
			b[s.at] = s.as[1]
		}
	}
	return string(b)
}
