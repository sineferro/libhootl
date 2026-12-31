// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/diskfs/go-diskfs/partition/gpt"

	"github.com/sineferro/libhootl/tools/internal/tool"
)

// partition is a part of an image that has a name.
type partition struct {
	Number int    `json:"number"`
	Name   string `json:"name"`
	At     int64  `json:"at"`
	Size   int64  `json:"size"`
}

const maxPartitions = 256

// parse reads a list in the form of the kernel's parameter blkdevparts, for a device of a size:
//
//	device:size[@offset](name)[ro][lk],...;device:...
//
// The device may be left out if there is only one. The parameter tells nothing of the device's size, so a partition may go past
// the end, as when only a piece of the memory was read.
func parse(list, device string, size int64) ([]partition, error) {
	list = strings.TrimPrefix(strings.TrimSpace(list), "blkdevparts=")
	defs := strings.Split(strings.TrimSuffix(list, ";"), ";")
	var names []string
	for _, def := range defs {
		name, parts, ok := strings.Cut(def, ":")
		if !ok || name == "" {
			return nil, fmt.Errorf("%s: a device and a colon have to be before the partitions", tool.Text(def))
		}
		names = append(names, tool.Text(name))
		if name == device || device == "" && len(defs) == 1 {
			return partitions(parts, size)
		}
	}
	if device == "" {
		return nil, fmt.Errorf("the list has several devices, so --device has to name one of %s", strings.Join(names, ", "))
	}
	return nil, fmt.Errorf("the list has no device %s, but %s", device, strings.Join(names, ", "))
}

func partitions(list string, size int64) ([]partition, error) {
	var all []partition
	next := int64(0) // where a partition begins that does not say it
	for i, def := range strings.Split(list, ",") {
		wrong := func(what string) error { return fmt.Errorf("the partition %s: %s", tool.Text(def), what) }
		if i == maxPartitions {
			return nil, fmt.Errorf("there are more than %d partitions", maxPartitions)
		}
		p := partition{Number: i + 1, At: next}
		rest, remaining := strings.CutPrefix(def, "-")
		if !remaining {
			var ok bool
			if p.Size, rest, ok = amount(def); !ok || p.Size == 0 {
				return nil, wrong("it does not begin with a size, as 4M, or with - for all that is left")
			}
		}
		if at, is := strings.CutPrefix(rest, "@"); is {
			var ok bool
			if p.At, rest, ok = amount(at); !ok {
				return nil, wrong("there is no offset behind the @")
			}
		}
		if name, is := strings.CutPrefix(rest, "("); is {
			if p.Name, rest, is = strings.Cut(name, ")"); !is {
				return nil, wrong("the name has no end")
			}
		}
		rest = strings.TrimPrefix(strings.TrimPrefix(rest, "ro"), "lk")
		if rest != "" {
			return nil, wrong("there is something behind it")
		}
		if remaining {
			if p.Size = size - p.At; p.Size <= 0 {
				return nil, wrong(fmt.Sprintf("nothing is left for it at %d", p.At))
			}
		}
		if p.Size > math.MaxInt64-p.At {
			return nil, wrong("its end is too large a number")
		}
		next = p.At + p.Size
		all = append(all, p)
	}
	return all, nil
}

// amount reads a number as the kernel does: hexadecimal after 0x, octal after 0, with a letter for a power of 1024.
func amount(s string) (n int64, rest string, ok bool) {
	base, digits := 10, "0123456789"
	if hex := strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X"); hex != s {
		s, base, digits = hex, 16, "0123456789abcdefABCDEF"
	} else if len(s) > 1 && s[0] == '0' {
		base, digits = 8, "01234567"
	}
	end := len(s) - len(strings.TrimLeft(s, digits))
	n, err := strconv.ParseInt(s[:end], base, 64)
	if err != nil {
		return 0, "", false
	}
	rest = s[end:]
	if rest != "" {
		if power := strings.IndexByte("kmgtpe", rest[0]|0x20); power >= 0 {
			shift := 10 * (power + 1)
			if n > math.MaxInt64>>shift {
				return 0, "", false
			}
			n, rest = n<<shift, rest[1:]
		}
	}
	return n, rest, true
}

// readGPT reads the partition table in an image. Which of the usual sizes a sector has shows in where the table is, at the
// beginning or, if that was erased, at the end.
func readGPT(image *io.SectionReader) (all []partition, backup bool, err error) {
	sector := 0
	last := func(size int64) int64 { return (image.Size()/size - 1) * size }
	for _, one := range []struct {
		sector int
		at     int64
	}{{512, 512}, {4096, 4096}, {512, last(512)}, {4096, last(4096)}} {
		var b [8]byte
		if _, err := image.ReadAt(b[:], one.at); err == nil && string(b[:]) == "EFI PART" {
			sector = one.sector
			break
		}
	}
	if sector == 0 {
		return nil, false, errors.New("there is no GPT")
	}
	err = guard(func() error {
		t, err := gpt.Read(disk{image}, sector, sector)
		if err != nil {
			return err
		}
		backup = t.RecoveredFromBackup
		for _, p := range t.Partitions {
			if p == nil || p.Type == gpt.Unused {
				continue
			}
			if p.Start > p.End || p.End >= math.MaxInt64/uint64(sector) { //nolint:gosec // it is one of two
				return fmt.Errorf("the partition %s begins at sector %d and ends at %d", tool.Text(p.Name), p.Start, p.End)
			}
			all = append(all, partition{p.Index, p.Name, int64(p.Start) * int64(sector), //nolint:gosec // see above
				int64(p.End-p.Start+1) * int64(sector)}) //nolint:gosec // see above
		}
		return nil
	})
	return all, backup, err
}

// find returns the partition of a name or, if none has it, of a number.
func find(all []partition, name string) (partition, error) {
	var found []partition
	for _, p := range all {
		if p.Name == name {
			found = append(found, p)
		}
	}
	if len(found) == 0 {
		for _, p := range all {
			if strconv.Itoa(p.Number) == name {
				found = append(found, p)
			}
		}
	}
	switch len(found) {
	case 0:
		return partition{}, fmt.Errorf("there is no partition %s", tool.Text(name))
	case 1:
		return found[0], nil
	default:
		return partition{}, fmt.Errorf("%d partitions have the name %s, so take the number of one", len(found), tool.Text(name))
	}
}
