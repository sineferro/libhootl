// SPDX-License-Identifier: BSD-3-Clause

package hwid_test

import (
	"fmt"

	"github.com/sineferro/libhootl/hwid"
)

// Two tools show one address, each in its own way.
func ExampleRead() {
	here, there := hwid.Read("00:00:5E:00:53:0A"), hwid.Read("0000.5e00.530a")
	fmt.Println(here, here != "" && here == there)
	// Output:
	// 00005e00530a true
}

// A card's InfiniBand port has a GUID that is made from its MAC address, by one of three rules.
func ExampleDigits_GUIDs() {
	for _, guid := range hwid.Read("00:00:5e:00:53:0a").GUIDs() {
		fmt.Println(guid.WriteAs("0x0000:0000:0000:0000"), guid.MAC())
	}
	// Output:
	// 0x0000:5eff:fe00:530a 00005e00530a
	// 0x0200:5eff:fe00:530a 00005e00530a
	// 0x0000:5e03:0000:530a 00005e00530a
}

// The second port of a card often has the address after that of the first.
func ExampleCardAddress_Moved() {
	const first = "00:00:5E:00:53:0F"
	a, ok := hwid.Read(first).Address()
	if !ok {
		fmt.Println("no address")
		return
	}
	next := a.Moved(hwid.Move{Maker: a.Maker, By: 1})
	fmt.Println(next.Digits().WriteAs(first))
	// Output:
	// 00:00:5E:00:53:10
}
