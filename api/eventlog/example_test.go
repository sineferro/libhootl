// SPDX-License-Identifier: BSD-3-Clause

package eventlog_test

import (
	"context"
	"fmt"

	"github.com/sineferro/libhootl/api/eventlog"
)

func Example() {
	type change struct {
		Seq  uint64
		What string
	}
	log := eventlog.New(1000, func(c *change, seq uint64) { c.Seq = seq })
	log.Append(change{What: "fan 1 stopped"}, change{What: "fan 1 runs"})
	go log.Append(change{What: "power off"})

	for seq := uint64(0); seq < 3; {
		is := log.Follow(context.Background(), seq, 1)
		if !is.Whole {
			fmt.Println("read all anew")
		}
		for _, c := range is.Events {
			fmt.Println(c.Seq, c.What)
		}
		seq = is.Next
	}
	// Output:
	// 1 fan 1 stopped
	// 2 fan 1 runs
	// 3 power off
}
