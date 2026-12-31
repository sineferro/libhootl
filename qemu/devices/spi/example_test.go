// SPDX-License-Identifier: BSD-3-Clause

package spi_test

import (
	"fmt"

	"github.com/sineferro/libhootl/qemu/devices/spi"
)

// A part with three registers: an identity, a lamp that the firmware switches, and whether the power is good. In a program,
// spi.Serve gives it what QEMU sends. Here the example is the controller.
func Example() {
	const identity, lamp, power = 0x00, 0x01, 0x02
	part, err := spi.NewRegisters(
		spi.Layout{Read: 0x52, Write: 0x57, Address: 1, Dummy: 1, Idle: 0xff},
		map[uint32]spi.Register{identity: {Value: 0x2a}, lamp: {Writable: 0x01}, power: {}},
		func(address uint32, value byte) {
			fmt.Printf("the firmware wrote %#x to register %d\n", value, address)
		})
	if err != nil {
		fmt.Println(err)
		return
	}
	part.Set(power, 1) // each time that the power changes

	transaction := func(sent ...byte) {
		part.Select()
		for i, b := range sent {
			sent[i] = part.Exchange(b)
		}
		part.Deselect()
		fmt.Printf("% x\n", sent)
	}
	transaction(0x57, lamp, 0x01)
	transaction(0x52, identity, 0, 0, 0, 0)
	// Output:
	// the firmware wrote 0x1 to register 1
	// ff ff ff
	// ff ff ff 2a 01 01
}
