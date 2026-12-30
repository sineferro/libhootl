// SPDX-License-Identifier: BSD-3-Clause

package configspace_test

import (
	"encoding/binary"
	"fmt"

	"github.com/sineferro/libhootl/pcie/configspace"
)

func Example() {
	s := configspace.New(configspace.Description{
		Vendor: 0x1b36, Device: 0x0001, Class: 0x020000, BARs: []configspace.BAR{{Size: 1 << 20}}, Speed: 4, Width: 8,
	})
	read := func(at uint64) uint32 {
		var b [4]byte
		s.Read(at, b[:])
		return binary.LittleEndian.Uint32(b[:])
	}
	fmt.Printf("%#08x\n", read(0))
	// A machine writes all ones to a BAR and reads back how large it is.
	s.Write(0x10, []byte{0xff, 0xff, 0xff, 0xff})
	fmt.Printf("%#08x\n", read(0x10))
	// Output:
	// 0x00011b36
	// 0xfff00000
}
