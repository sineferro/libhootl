// SPDX-License-Identifier: BSD-3-Clause

package clocktest

import (
	"cmp"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// Shifted returns a clock that is ahead of base by the duration by, or behind it if by is negative. NewTimerAt and AfterFuncAt
// take the shifted time. But the value on the channel of a timer is the time of base.
func Shifted(base clock.Clock, by time.Duration) clock.Clock {
	return shifted{cmp.Or(base, clock.Real()), by}
}

// base is not embedded. Otherwise a method that is added to Clock later would work here without being shifted.
type shifted struct {
	base clock.Clock
	by   time.Duration
}

func (s shifted) Now() time.Time                                  { return s.base.Now().Add(s.by) }
func (s shifted) After(d time.Duration) <-chan time.Time          { return s.base.After(d) }
func (s shifted) NewTimer(d time.Duration) clock.Timer            { return s.base.NewTimer(d) }
func (s shifted) AfterFunc(d time.Duration, f func()) clock.Timer { return s.base.AfterFunc(d, f) }
func (s shifted) NewTimerAt(at time.Time) clock.Timer             { return s.base.NewTimerAt(at.Add(-s.by)) }
func (s shifted) AfterFuncAt(at time.Time, f func()) clock.Timer {
	return s.base.AfterFuncAt(at.Add(-s.by), f)
}
