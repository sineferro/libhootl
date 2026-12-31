// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

// descriptor is the first block of a flash memory behind a chipset of Intel: which region is where, and who may read and write
// it.
type descriptor struct {
	Regions []flashRegion `json:"regions"`
	Masters []master      `json:"masters"`
}

type flashRegion struct {
	Number int    `json:"number"`
	Name   string `json:"name"`
	At     int64  `json:"at"` // from the descriptor on
	Size   int64  `json:"size"`
	Past   bool   `json:"past,omitempty"` // it goes past the end of the image
}

// master is one that reads and writes the flash memory. A right is the number of a region.
type master struct {
	Name  string `json:"name"`
	Read  []int  `json:"read"`
	Write []int  `json:"write"`
}

const descriptorSize = 4096

var (
	// The three that are not there are reserved.
	regionNames = map[int]string{0: "descriptor", 1: "BIOS", 2: "ME", 3: "GbE", 4: "platform data", 5: "device expansion 1",
		6: "secondary BIOS", 8: "EC", 9: "device expansion 2", 10: "IE", 11: "10GbE 0", 12: "10GbE 1", 15: "PTT"}
	masterNames = []string{"BIOS", "ME", "GbE", "master 4", "EC"}
)

func regionName(i int) string {
	if name := regionNames[i]; name != "" {
		return name
	}
	return fmt.Sprintf("region %d", i)
}

var errDescriptor = errors.New("there is no flash descriptor at this place")

// parseDescriptor reads a descriptor. size is that of the image from its beginning on.
func parseDescriptor(b []byte, size int64) (*descriptor, error) {
	if len(b) < descriptorSize || string(b[16:20]) != "\x5a\xa5\xf0\x0f" {
		return nil, errDescriptor
	}
	first, second := le.Uint32(b[20:]), le.Uint32(b[24:])
	parts, regions, masters := int(first&0xff)<<4, int(first>>16&0xff)<<4, int(second&0xff)<<4
	if parts+4 > descriptorSize || regions+64 > descriptorSize || masters+20 > descriptorSize {
		return nil, errors.New("the flash descriptor is damaged: a part of it is outside of it")
	}
	// The older form has 5 regions, and 8 bits for the rights to them. It is told from the newer, which has 16 regions and 12
	// bits, by the clock, for which the newer has no such value.
	older := le.Uint32(b[parts:])>>17&7 == 0
	d := &descriptor{Regions: []flashRegion{}, Masters: []master{}}
	slots, rights, read, write, bits := 16, 5, 8, 20, 12
	if older {
		slots, rights, read, write, bits = 5, 3, 16, 24, 8
	}
	for i := range slots {
		word := le.Uint32(b[regions+4*i:])
		from, to := int64(word&0x7fff), int64(word>>16&0x7fff)
		if to < from || word == 0xffffffff || word == 0 && i > 0 {
			continue
		}
		at, end := from<<12, (to+1)<<12
		d.Regions = append(d.Regions, flashRegion{i, regionName(i), at, end - at, end > size})
	}
	for i := range rights {
		word := le.Uint32(b[masters+4*i:])
		if word == 0 || word == 0xffffffff {
			continue
		}
		m := master{Name: masterNames[i], Read: []int{}, Write: []int{}}
		for n := range bits {
			if word>>(read+n)&1 == 1 {
				m.Read = append(m.Read, n)
			}
			if word>>(write+n)&1 == 1 {
				m.Write = append(m.Write, n)
			}
		}
		d.Masters = append(d.Masters, m)
	}
	return d, nil
}

func (d *descriptor) write(w io.Writer) error {
	there := map[int]bool{}
	for _, r := range d.Regions {
		there[r.Number] = true
		past := ""
		if r.Past {
			past = ", past the end of the image"
		}
		if _, err := fmt.Fprintf(w, "0x%-10x 0x%-9x %s%s\n", r.At, r.Size, r.Name, past); err != nil {
			return err
		}
	}
	// Rights to regions that this flash memory does not have say nothing.
	names := func(numbers []int) string {
		var all []string
		for _, i := range numbers {
			if there[i] {
				all = append(all, regionName(i))
			}
		}
		if all == nil {
			return "nothing"
		}
		return strings.Join(all, ", ")
	}
	for _, m := range d.Masters {
		if _, err := fmt.Fprintf(w, "%s reads %s\n%s writes %s\n", m.Name, names(m.Read), m.Name, names(m.Write)); err != nil {
			return err
		}
	}
	return nil
}
