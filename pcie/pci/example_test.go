// SPDX-License-Identifier: BSD-3-Clause

package pci_test

import (
	"fmt"
	"strings"

	"github.com/sineferro/libhootl/pcie/pci"
)

// A computer is listed twice, and in between a card was changed for another.
func ExampleCompare() {
	const (
		paths = `/sys/devices/pci0000:00/0000:00:01.0
/sys/devices/pci0000:00/0000:00:01.0/0000:01:00.0
`
		port   = "0000:00:01.0 vendor=0xaaaa device=0x0001 class=0x060400\n"
		before = port + "0000:01:00.0 vendor=0xbbbb device=0x0002 class=0x020000\n"
		after  = port + "0000:01:00.0 vendor=0xbbbb device=0x0003 class=0x020000\n"
	)
	read := func(functions string) ([]pci.Function, error) {
		var listings []*pci.Listing
		for _, text := range []string{functions, paths} {
			l, err := pci.Read(strings.NewReader(text))
			if err != nil {
				return nil, err
			}
			listings = append(listings, l)
		}
		return pci.Join(listings...)
	}
	was, err := read(before)
	if err != nil {
		fmt.Println(err)
		return
	}
	is, err := read(after)
	if err != nil {
		fmt.Println(err)
		return
	}
	c, err := pci.Compare(was, is)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(c.Found, "found")
	for _, d := range c.Differences {
		fmt.Println(d)
	}
	// Output:
	// 2 found
	// id 0000:01:00.0 at 0000:01:00.0: bbbb:0002 is bbbb:0003
}
