// SPDX-License-Identifier: BSD-3-Clause

package clocktest

import (
	"sync/atomic"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// Stepping is a clock.Driven that can advance at the moment when the code under test arms a timer, just before the timer is
// armed. It tests code that reads the time and then arms a timer: the time moves between the two.
//
// The advance runs on the goroutine that arms the timer, which may hold locks. If another timer falls due in it whose function
// needs one of those locks, the test hangs. So choose a step in which no such timer falls due.
type Stepping struct {
	*clock.Driven
	next atomic.Int64
}

var _ clock.Clock = (*Stepping)(nil)

// NewStepping returns a Stepping whose time is at.
func NewStepping(at time.Time) *Stepping { return &Stepping{Driven: clock.NewDriven(at)} }

// Next makes the clock advance by d, once, when the next timer is armed.
func (c *Stepping) Next(d time.Duration) { c.next.Store(int64(d)) }

// Left returns the advance that Next asked for, or zero if it has been made.
func (c *Stepping) Left() time.Duration { return time.Duration(c.next.Load()) }

func (c *Stepping) step() {
	if d := c.next.Swap(0); d > 0 {
		c.Advance(time.Duration(d))
	}
}

// After returns NewTimer(d).C().
func (c *Stepping) After(d time.Duration) <-chan time.Time { return c.NewTimer(d).C() }

// NewTimer makes the advance of Next, and then arms the timer on the Driven.
func (c *Stepping) NewTimer(d time.Duration) clock.Timer {
	c.step()
	return c.Driven.NewTimer(d)
}

// AfterFunc makes the advance of Next, and then arms the timer on the Driven.
func (c *Stepping) AfterFunc(d time.Duration, f func()) clock.Timer {
	c.step()
	return c.Driven.AfterFunc(d, f)
}

// NewTimerAt makes the advance of Next, and then arms the timer on the Driven.
func (c *Stepping) NewTimerAt(at time.Time) clock.Timer {
	c.step()
	return c.Driven.NewTimerAt(at)
}

// AfterFuncAt makes the advance of Next, and then arms the timer on the Driven.
func (c *Stepping) AfterFuncAt(at time.Time, f func()) clock.Timer {
	c.step()
	return c.Driven.AfterFuncAt(at, f)
}
