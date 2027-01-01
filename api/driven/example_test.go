// SPDX-License-Identifier: BSD-3-Clause

package driven_test

import (
	"fmt"
	"time"

	"github.com/sineferro/libhootl/api/driven"
	"github.com/sineferro/libhootl/clock"
)

// A tank that its parent fills step by step.
func ExampleSteps() {
	type step struct {
		Number uint64
		Litres int
	}
	var steps driven.Steps[int]
	tank := 0
	send := func(s step) {
		fmt.Println(steps.Do(s.Number, s, func() (int, error) {
			tank += s.Litres
			return tank, nil
		}))
	}
	send(step{1, 5})
	send(step{1, 5}) // the answer was lost
	send(step{2, 3})
	send(step{7, 3}) // of a parent that knows of another run
	// Output:
	// 5 <nil>
	// 5 <nil>
	// 8 <nil>
	// 0 driven: the number 3 is expected
}

func ExampleClock() {
	noon := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	base := clock.NewDriven(noon) // in a program, nil for the real one
	c := driven.NewClock(base)
	err := c.Set(driven.Line{Number: 1, Epoch: noon, Site: noon.AddDate(10, 0, 0), Scale: 60})
	base.Advance(time.Minute)
	fmt.Println(c.Now().Format(time.DateTime), err)
	// Output: 2040-01-01 13:00:00 <nil>
}
