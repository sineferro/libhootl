// SPDX-License-Identifier: BSD-3-Clause

package configspace

import (
	"fmt"
	"slices"
)

func refuse(format string, args ...any) { panic("configspace: " + fmt.Sprintf(format, args...)) }

func powerOf2(n uint64) bool { return n != 0 && n&(n-1) == 0 }

var widths = []int{0, 1, 2, 4, 8, 12, 16, 32}

// allows reports whether the link can run so, where 0 stands for the best.
func (d *Description) allows(speed, width int) bool {
	return speed >= 0 && speed <= d.Speed && width <= d.Width && slices.Contains(widths, width)
}

// mustAllow panics if the link cannot run so.
func (d *Description) mustAllow(speed, width int) {
	if !d.allows(speed, width) {
		refuse("the link cannot have speed %d and %d lanes: its best is speed %d and %d lanes", speed, width, d.Speed, d.Width)
	}
}

// mustFit panics if the registers cannot show the function.
func (d *Description) mustFit() {
	if d.Class >= 1<<24 {
		refuse("the class has more than 24 bits")
	}
	if d.Speed < 0 || d.Speed > 7 {
		refuse("the link has speed %d: it is a generation from 1 to 7, or 0", d.Speed)
	}
	if !slices.Contains(widths, d.Width) {
		refuse("the link has %d lanes: it can have 1, 2, 4, 8, 12, 16 or 32, or 0", d.Width)
	}
	d.barsMustFit()
	d.vectorsMustFit()
	if len(d.VPD) > maxVPD {
		refuse("the VPD is too long: at most %d bytes fit", maxVPD)
	}
	if v := d.VendorSpecific; v != nil {
		if v.Size < vendorHead || v.Size > aer-vendor {
			refuse("the vendor-specific capability has %d bytes: it can have %d to %d", v.Size, vendorHead, aer-vendor)
		}
		if v.Registers == nil {
			refuse("the vendor-specific capability has no Registers")
		}
	}
	if v := d.VFs; v != nil {
		if v.Count < 1 || v.Count >= 1<<16 {
			refuse("there are %d virtual functions: there can be 1 to 65535", v.Count)
		}
		if !powerOf2(v.BAR) || v.BAR < 4096 { // because a system maps them by pages
			refuse("the BAR of the virtual functions has %d bytes: the size is a power of 2, at least 4096", v.BAR)
		}
	}
}

func (d *Description) barsMustFit() {
	const registers = 6
	if len(d.BARs) > registers {
		refuse("there are %d BARs: at most %d fit", len(d.BARs), registers)
	}
	for i, b := range d.BARs {
		switch {
		case b.Size == 0:
		case !powerOf2(b.Size) || b.Size < 16: // because the low 4 bits of the register say something else
			refuse("BAR %d has %d bytes: the size is a power of 2, at least 16", i, b.Size)
		case b.Wide && i == registers-1:
			refuse("BAR %d is Wide: it needs two registers, and only one is left", i)
		case b.Wide && i+1 < len(d.BARs) && d.BARs[i+1].Size != 0:
			refuse("BAR %d is Wide: the entry after it must be empty", i)
		case !b.Wide && b.Size > 1<<31:
			refuse("BAR %d has %d bytes: more than 2 GiB needs a Wide BAR", i, b.Size)
		}
	}
}

func (d *Description) vectorsMustFit() {
	if d.Vectors < 0 || d.Vectors > maxVectors {
		refuse("there are %d vectors: there can be 0 to %d", d.Vectors, maxVectors)
	}
	if d.Vectors == 0 {
		return
	}
	table, pending := uint64(16*d.Vectors), uint64((d.Vectors+63)/64*8)
	d.tableMustFit("Table", d.Table, table)
	d.tableMustFit("Pending", d.Pending, pending)
	t, p := uint64(d.Table.Offset), uint64(d.Pending.Offset)
	if d.Table.BAR == d.Pending.BAR && t < p+pending && p < t+table {
		refuse("Table and Pending overlap")
	}
}

func (d *Description) tableMustFit(name string, at Place, size uint64) {
	switch {
	case at.BAR < 0 || at.BAR >= len(d.BARs) || d.BARs[at.BAR].Size == 0:
		refuse("%s is in BAR %d, which does not exist", name, at.BAR)
	case at.Offset%8 != 0:
		refuse("%s is at %#x, which is no multiple of 8", name, at.Offset)
	case uint64(at.Offset)+size > d.BARs[at.BAR].Size:
		refuse("%s goes past the end of BAR %d", name, at.BAR)
	}
}
