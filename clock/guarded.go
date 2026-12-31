// SPDX-License-Identifier: BSD-3-Clause

package clock

import (
	"cmp"
	"time"
)

// Guarded returns a clock like base that runs the function of each timer through guard. A nil base is the real
// clock. guard must call the function that it is given once. It may recover from a panic there, which would otherwise end the
// process.
func Guarded(base Clock, guard func(f func())) Clock { return guarded{cmp.Or(base, Real()), guard} }

type guarded struct {
	Clock
	guard func(f func())
}

func (g guarded) AfterFunc(d time.Duration, f func()) Timer {
	return g.Clock.AfterFunc(d, func() { g.guard(f) })
}

func (g guarded) AfterFuncAt(at time.Time, f func()) Timer {
	return g.Clock.AfterFuncAt(at, func() { g.guard(f) })
}
