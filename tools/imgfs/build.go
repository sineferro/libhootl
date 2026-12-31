// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/diskfs/go-diskfs/partition/gpt"
	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/tools/internal/tool"
)

const (
	sector = 512
	// aside is what a GPT takes at the beginning, after the sector for older systems, and at the end.
	aside = 33 * sector
	// maxName is how many units of UTF-16 a name in a GPT has room for.
	maxName = 36
)

func build() *cobra.Command {
	var t table
	var out string
	var size tool.Number
	var withGPT bool
	c := &cobra.Command{
		Use:   "build [PARTITION=FILE...]",
		Short: "Make an image with partitions",
		Long: `Build makes an image of zero bytes that has files in its partitions. With --gpt it also has a table of them.
Without that a kernel has to be given the list. The same list gives the same table, with the same identifiers.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if size <= 0 || withGPT && size%sector != 0 {
				return exitcode.Usagef("--size has to be more than 0, and with --gpt a multiple of %d", sector)
			}
			all, err := parse(t.list, t.device, int64(size))
			if err != nil {
				return exitcode.Usage.Of(err)
			}
			if err := check(all, int64(size), withGPT); err != nil {
				return err
			}
			var images []*tool.Image
			var to []partition
			for _, arg := range args {
				name, file, ok := strings.Cut(arg, "=")
				if !ok {
					return exitcode.Usagef("%q is not PARTITION=FILE", arg)
				}
				p, err := find(all, name)
				if err != nil {
					return err
				}
				if slices.Contains(to, p) {
					return exitcode.Usagef("the partition %s is given twice", name)
				}
				f, err := tool.Open(c.Context(), file)
				if err != nil {
					return err
				}
				defer f.Close()
				if f.Size > p.Size {
					return fmt.Errorf("%s has %d bytes, and the partition %s has %d", file, f.Size, name, p.Size)
				}
				images, to = append(images, f), append(to, p)
			}
			return tool.CreateFile(c.Context(), out, func(f *os.File) error {
				if err := f.Truncate(int64(size)); err != nil {
					return err
				}
				for i, from := range images {
					if n, err := io.Copy(io.NewOffsetWriter(f, to[i].At), io.LimitReader(from, from.Size)); err != nil {
						return err
					} else if n != from.Size {
						return errors.New(from.Name() + " became shorter while it was read")
					}
				}
				if !withGPT {
					return nil
				}
				return writeGPT(f, all, int64(size), t.list)
			})
		},
	}
	t.flags(c)
	_ = c.MarkFlagRequired("blkdevparts")
	c.Flags().Var(&size, "size", "the size of the image")
	_ = c.MarkFlagRequired("size")
	c.Flags().BoolVar(&withGPT, "gpt", false, "write a partition table")
	tool.OutFile(c, &out)
	_ = c.MarkFlagRequired("out")
	return c
}

// check returns an error if the partitions do not fit into the image, beside the table if there is one, or overlap.
func check(all []partition, size int64, withGPT bool) error {
	from, to := int64(0), size
	if withGPT {
		from, to = sector+aside, size-aside
		if len(all) > 128 {
			return errors.New("a GPT has room for 128 partitions")
		}
	}
	sorted := slices.SortedFunc(slices.Values(all), func(a, b partition) int { return cmp.Compare(a.At, b.At) })
	for _, p := range sorted {
		if p.At < from || p.At+p.Size > to {
			return fmt.Errorf("the partition %s is from %d to %d, and there is room from %d to %d", tool.Text(p.Name), p.At,
				p.At+p.Size, from, to)
		}
		from = p.At + p.Size
		if withGPT && (p.At%sector != 0 || p.Size%sector != 0) {
			return fmt.Errorf("the partition %s is not at multiples of %d", tool.Text(p.Name), sector)
		}
		if withGPT && len(utf16.Encode([]rune(p.Name))) > maxName {
			return fmt.Errorf("the name %s is too long for a GPT", tool.Text(p.Name))
		}
	}
	return nil
}

func writeGPT(f *os.File, all []partition, size int64, list string) error {
	id := func(of string) string {
		sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%s", list, size, of))
		return uuid.Must(uuid.NewRandomFromReader(strings.NewReader(string(sum[:])))).String()
	}
	t := &gpt.Table{LogicalSectorSize: sector, PhysicalSectorSize: sector, GUID: id(""), ProtectiveMBR: true}
	for _, p := range all {
		t.Partitions = append(t.Partitions, &gpt.Partition{Index: p.Number, Name: p.Name, Type: gpt.LinuxFilesystem,
			Start: uint64(p.At / sector), Size: uint64(p.Size), GUID: id(fmt.Sprint(p.Number))}) //nolint:gosec // see check
	}
	return guard(func() error { return t.Write(f, size) })
}
