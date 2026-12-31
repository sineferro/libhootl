// SPDX-License-Identifier: BSD-3-Clause

// Command flash hashes, copies and replaces regions of an image.
package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

func main() { os.Exit(program.Main(root(), "")) }

func root() *cobra.Command {
	return tool.New("flash", "Hash, copy and replace regions of an image",
		`Flash works on regions of an image, such as that of a flash memory, and makes an image of files. It
knows nothing of what is in them.`,
		sum(), cut(), put(), build())
}

const maxPiece = 1 << 30 // the bytes of a file that is put into an image

// region is the part of an image that a command is about.
type region struct {
	by       *cobra.Command
	in       string
	at, size tool.Number
}

func (r *region) flags(c *cobra.Command, size string) *cobra.Command {
	r.by = c
	tool.In(c, &r.in)
	tool.At(c, &r.at, "the region")
	c.Flags().Var(&r.size, "size", size)
	return c
}

func (r *region) open() (*tool.Image, *io.SectionReader, error) {
	image, err := tool.Open(r.by.Context(), r.in)
	if err != nil {
		return nil, nil, err
	}
	part, err := image.Part(int64(r.at), int64(r.size))
	if err == nil && part.Size() == 0 {
		err = fmt.Errorf("%s has %d bytes, so there is nothing at %d", r.in, image.Size, r.at)
	}
	if err != nil {
		image.Close()
		return nil, nil, err
	}
	return image, part, nil
}

const toTheEnd = "the size of the region, or 0 for all up to the end of the image"

func hash(r io.Reader) (string, error) {
	h := sha256.New()
	_, err := io.Copy(h, r)
	return hex.EncodeToString(h.Sum(nil)), err
}

func sum() *cobra.Command {
	var r region
	var asJSON bool
	c := r.flags(&cobra.Command{
		Use:   "sum",
		Short: "Print the SHA-256 of a region",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			image, part, err := r.open()
			if err != nil {
				return err
			}
			defer image.Close()
			is, err := hash(part)
			if err != nil {
				return err
			}
			if asJSON {
				return tool.Print(c, struct {
					At     int64  `json:"at"`
					Size   int64  `json:"size"`
					SHA256 string `json:"sha256"`
				}{int64(r.at), part.Size(), is})
			}
			_, err = fmt.Fprintln(c.OutOrStdout(), is)
			return err
		},
	}, toTheEnd)
	tool.AsJSON(c, &asJSON)
	return c
}

func cut() *cobra.Command {
	var r region
	var out string
	c := r.flags(&cobra.Command{
		Use:   "cut",
		Short: "Copy a region to a file",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			image, part, err := r.open()
			if err != nil {
				return err
			}
			defer image.Close()
			return tool.Create(c.Context(), out, func(w io.Writer) error { _, err := io.Copy(w, part); return err })
		},
	}, toTheEnd)
	tool.OutFile(c, &out)
	_ = c.MarkFlagRequired("out")
	return c
}

func put() *cobra.Command {
	var r region
	var out tool.Out
	var wantHash, wantBytes string
	c := r.flags(&cobra.Command{
		Use:   "put FILE",
		Short: "Write a file into a region",
		Long: `Put writes a file into a region of an image, whose size stays. It can demand first that the region has what you
think it has. A file that is shorter than --size leaves the rest of the region as it is.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			wantHash, err := hexadecimal(c, "expect-sha256", wantHash)
			if err != nil || wantHash != nil && len(wantHash) != sha256.Size {
				return exitcode.Usagef("--expect-sha256 is no SHA-256, which has 64 hexadecimal digits")
			}
			wantBytes, err := hexadecimal(c, "expect-bytes", wantBytes)
			if err != nil {
				return exitcode.Usagef("--expect-bytes is not in hexadecimal digits, two for each byte")
			}
			piece, err := tool.File(c.Context(), args[0], maxPiece)
			if err != nil {
				return err
			}
			if len(piece) == 0 {
				return exitcode.Usagef("%s is empty", args[0])
			}
			if r.size == 0 {
				r.size = tool.Number(len(piece))
			}
			if len(piece) > int(r.size) {
				return fmt.Errorf("%s has %d bytes, and the region %d", args[0], len(piece), r.size)
			}
			image, part, err := r.open()
			if err != nil {
				return err
			}
			defer image.Close()
			if err := expect(image, part, int64(r.at), wantHash, wantBytes); err != nil {
				return err
			}
			return out.Change(image, tool.Patch{At: int64(r.at), Data: piece})
		},
	}, "the size of the region, which FILE must fit in. Without it, it is that of FILE")
	c.Flags().StringVar(&wantHash, "expect-sha256", "", "write only if the region has this `hash` now")
	c.Flags().StringVar(&wantBytes, "expect-bytes", "", "write only if the region begins with these bytes now, in `hex`")
	out.Flags(c)
	out.Backup(c)
	return c
}

func hexadecimal(c *cobra.Command, flag, s string) ([]byte, error) {
	if !c.Flags().Changed(flag) {
		return nil, nil
	}
	return hex.DecodeString(s)
}

func expect(image *tool.Image, part *io.SectionReader, at int64, sum, begins []byte) error {
	if sum != nil {
		is, err := hash(part)
		if err != nil {
			return err
		}
		if want := hex.EncodeToString(sum); is != want {
			return fmt.Errorf("%s: the region has the SHA-256 %s, and not %s", image.Name(), is, want)
		}
	}
	if begins != nil {
		if int64(len(begins)) > part.Size() {
			return exitcode.Usagef("--expect-bytes has more bytes than the region")
		}
		is, err := image.Bytes(at, int64(len(begins)), part.Size())
		if err != nil {
			return err
		}
		if !bytes.Equal(is, begins) {
			return fmt.Errorf("%s: the region does not begin with the bytes of --expect-bytes", image.Name())
		}
	}
	return nil
}

// piece is a file for a place in a new image.
type piece struct {
	at, size int64
	file     string
}

func build() *cobra.Command {
	var out string
	var size, fill tool.Number
	fill = 0xff
	c := &cobra.Command{
		Use:   "build AT=FILE...",
		Short: "Make an image of a size from files at offsets",
		Long: `Build makes an image as large as a flash memory, with each file at its offset, and as erased memory is where
there is none. Files that overlap or go past the end are refused.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if size <= 0 || fill > 0xff {
				return exitcode.Usagef("--size has to be more than 0, and --fill a byte")
			}
			blank := byte(fill) //nolint:gosec // it is one
			pieces, err := parse(c.Context(), args)
			if err != nil {
				return err
			}
			end := int64(0)
			for i, p := range pieces {
				if p.at < end {
					return fmt.Errorf("%s at %d begins before the end of %s, which is at %d", p.file, p.at, pieces[i-1].file, end)
				}
				if end = p.at + p.size; p.size > int64(size)-p.at {
					return fmt.Errorf("%s at %d has %d bytes, and goes past the end at %d", p.file, p.at, p.size, size)
				}
			}
			return tool.Create(c.Context(), out, func(w io.Writer) error {
				at := int64(0)
				for _, p := range pieces {
					if err := repeat(w, blank, p.at-at); err != nil {
						return err
					}
					if err := p.copy(c.Context(), w); err != nil {
						return err
					}
					at = p.at + p.size
				}
				return repeat(w, blank, int64(size)-at)
			})
		},
	}
	tool.OutFile(c, &out)
	_ = c.MarkFlagRequired("out")
	c.Flags().Var(&size, "size", "the size of the image")
	_ = c.MarkFlagRequired("size")
	c.Flags().Var(&fill, "fill", "the byte where there is no file")
	return c
}

// parse returns the pieces in the order of their places.
func parse(ctx context.Context, args []string) ([]piece, error) {
	var pieces []piece
	for _, arg := range args {
		at, file, ok := strings.Cut(arg, "=")
		if !ok || file == "" {
			return nil, exitcode.Usagef("%q is not AT=FILE", arg)
		}
		p := piece{file: file}
		var err error
		if p.at, err = tool.ParseNumber(at); err != nil {
			return nil, exitcode.Usage.Of(err)
		}
		f, err := tool.Open(ctx, file)
		if err != nil {
			return nil, err
		}
		p.size = f.Size
		f.Close()
		pieces = append(pieces, p)
	}
	slices.SortStableFunc(pieces, func(a, b piece) int { return cmp.Compare(a.at, b.at) })
	return pieces, nil
}

func (p piece) copy(ctx context.Context, w io.Writer) error {
	f, err := tool.Open(ctx, p.file)
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := io.Copy(w, io.LimitReader(f, p.size))
	if err == nil && n != p.size {
		err = fmt.Errorf("%s became shorter while it was read", p.file)
	}
	return err
}

func repeat(w io.Writer, b byte, n int64) error {
	some := bytes.Repeat([]byte{b}, int(min(n, 1<<16)))
	for ; n > 0; n -= int64(len(some)) {
		some = some[:min(n, int64(len(some)))]
		if _, err := w.Write(some); err != nil {
			return err
		}
	}
	return nil
}
