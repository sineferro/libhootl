// SPDX-License-Identifier: BSD-3-Clause

package sel_test

import (
	"fmt"
	"time"

	"github.com/sineferro/libhootl/ipmi/sel"
)

// A record as Get SEL Entry gives it says that a temperature has risen above a threshold.
func Example() {
	r := sel.Record{0x07, 0x00, 0x02, 0xa5, 0x21, 0xfc, 0x6e, 0x20, 0x00, 0x04, 0x01, 0x30, 0x01, 0x59, 0x5a, 0x55}
	if !r.OfEvent() {
		fmt.Println("a record of the maker's own")
		return
	}
	at, _ := r.Time()
	e := r.Event()
	kind, _ := sel.SensorTypeName(e.SensorType)
	fmt.Println(r.ID(), at.Format(time.DateTime))
	fmt.Printf("%s %#x: %s\n", kind, e.SensorNumber, e.EntryCode())
	// Output:
	// 7 2029-01-02 03:04:05
	// Temperature 0x30: Upper Critical - going high
}
