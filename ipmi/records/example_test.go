// SPDX-License-Identifier: BSD-3-Clause

package records_test

import (
	"encoding/hex"
	"fmt"

	"github.com/sineferro/libhootl/ipmi/records"
)

// A tool has read the record of a sensor, and then the raw value 0x79 by Get Sensor Reading.
func Example() {
	b, err := hex.DecodeString("010051012e200030070100000201000000000000000400000a00" +
		"000000e00000000000000000000000000000000000c3313256")
	if err != nil {
		fmt.Println(err)
		return
	}
	_, r, err := records.Decode(b)
	if err != nil {
		fmt.Println(err)
		return
	}
	full, ok := r.(*records.Full)
	if !ok {
		fmt.Println("no full record, so no factors to convert by")
		return
	}
	volts, err := full.Reading(0x79)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Printf("%s: %.2f\n", full.IDString, volts)
	// Output:
	// 12V: 12.10
}

// What a board says of itself is encoded as its EEPROM holds it, and read again.
func ExampleDecodeFRU() {
	b, err := records.EncodeFRU(records.FRU{
		Board: &records.Board{Manufacturer: "Example", ProductName: "Riser", SerialNumber: "EX-0001", PartNumber: "100-0001"},
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	fru, err := records.DecodeFRU(b)
	if err != nil {
		fmt.Println(err)
		return
	}
	if fru.Board != nil {
		fmt.Println(fru.Board.Manufacturer, fru.Board.ProductName, fru.Board.SerialNumber)
	}
	// Output:
	// Example Riser EX-0001
}
