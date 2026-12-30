// SPDX-License-Identifier: BSD-3-Clause

package clock_test

import (
	"fmt"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// A test advances a driven clock once the code has armed its timer.
func Example() {
	c := clock.NewDriven(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	rang := make(chan time.Time)
	go func(c clock.Clock) { // the code under test, which has clock.Real() in a program
		<-c.After(time.Hour)
		rang <- c.Now()
	}(c)
	if err := c.BlockUntil(1, 10*time.Second); err != nil {
		fmt.Println(err)
		return
	}
	c.Advance(time.Hour)
	fmt.Println((<-rang).Format(time.TimeOnly))
	// Output:
	// 01:00:00
}
