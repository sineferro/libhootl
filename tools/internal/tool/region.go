// SPDX-License-Identifier: BSD-3-Clause

package tool

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/tools/internal/scan"
)

// Region is the part of an image that a command looks at, by the flags --in, --at and --size.
type Region struct {
	by       *cobra.Command
	in       string
	at, size Number
}

// Flags adds the flags. what is what begins at --at, or the part to look in.
func (r *Region) Flags(c *cobra.Command, what string) *cobra.Command {
	r.by = c
	In(c, &r.in)
	At(c, &r.at, what)
	c.Flags().Var(&r.size, "size", "the size of that part, or 0 for all up to the end of the image")
	return c
}

// At is where the region begins in the image. What do of Read finds is at offsets from there.
func (r *Region) At() int64 { return int64(r.at) }

// Read opens the image for do, whose error it tells with the name of the image.
func (r *Region) Read(do func(*scan.Area) error) error {
	image, err := Open(r.by.Context(), r.in)
	if err != nil {
		return err
	}
	defer image.Close()
	part, err := image.Part(int64(r.at), int64(r.size))
	if err != nil {
		return err
	}
	if part.Size() == 0 {
		return fmt.Errorf("%s: there is nothing in it", r.in)
	}
	if err := do(&scan.Area{R: part, Size: part.Size(), Context: r.by.Context()}); err != nil {
		return fmt.Errorf("%s: %w", r.in, err)
	}
	return nil
}
