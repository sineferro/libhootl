// SPDX-License-Identifier: BSD-3-Clause

package driven

import (
	"cmp"
	"errors"
	"math"
	"sync"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// Line is how a parent says the time: it is Site + Scale x (now - Epoch), where now is the time of the computer.
type Line struct {
	Number uint64    `json:"number" minimum:"1" doc:"Higher than that of the last line. The last line may be sent again."`
	Epoch  time.Time `json:"epoch" doc:"An instant of the computer's clock."`
	Site   time.Time `json:"site" doc:"The simulated time at that instant."`
	Scale  float64   `json:"scale" minimum:"0" maximum:"1000" doc:"How fast it goes against real time: 0, or 0.001 to 1000."`
}

// ErrLine is for a Line or a step that no clock can go by, as its scale or its time is out of range.
var ErrLine = errors.New("driven: no clock can go by this")

// at is the time of the line at the time now of the computer, and whether a clock can have it.
func (l Line) at(now time.Time) (time.Time, bool) {
	passed := now.Sub(l.Epoch)
	ran := float64(passed) * l.Scale
	if passed == math.MaxInt64 || passed == math.MinInt64 || math.Abs(ran) >= math.MaxInt64 {
		return clock.Last, false
	}
	at := l.Site.Add(time.Duration(ran))
	return at, !at.After(clock.Last)
}

func (l Line) equal(other Line) bool {
	return l.Number == other.Number && l.Epoch.Equal(other.Epoch) && l.Site.Equal(other.Site) && l.Scale == other.Scale
}

// Clock is the time of a simulator, as its parent says it by lines or by steps. The last that came counts. Until then it is the
// time of its base.
//
// The first line says where the time begins, before or after the clock. No time passes by it, so what waits has as long left as
// it had. That is so until a Step has moved the time. From there on the time never goes back. If a line is behind the clock, as
// one that slows the time down is when it comes late, the clock stands until the line has reached it, and then goes by the line.
//
// Timers fire as those of a clock.Scaled do. Their functions may read the clock, but must not call Set or Step.
type Clock struct {
	clock.Clock // is the Scaled below, without what moves it
	speed       *clock.Scaled
	base        clock.Clock

	moving sync.Mutex // held by whoever moves the clock
	wait   clock.Timer
	begun  bool   // whether the parent has said what time it is
	waits  uint64 // counts the waits for a line, so that one that was ended late does nothing

	mu    sync.Mutex // guards what a timer may read while the clock is moved
	line  Line
	scale float64
}

// NewClock returns a clock over base, by which the epochs of lines are. A nil base is the real clock.
func NewClock(base clock.Clock) *Clock {
	base = cmp.Or(base, clock.Real())
	speed := clock.NewScaled(base)
	return &Clock{Clock: speed, speed: speed, base: base, scale: 1}
}

// Scale returns the scale of the line, also while the clock stands until the line has reached it. It is 0 after a Step, and 1
// before both.
func (c *Clock) Scale() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.scale
}

// Set has the time go by a line. The last line again changes nothing. Any other has to have a higher number, or the error is a
// WrongNumber. Numbers may be left out, as a line says all by itself. ErrLine is for a line that no clock can go by. With an
// error nothing has changed.
func (c *Clock) Set(l Line) error {
	c.moving.Lock()
	defer c.moving.Unlock()
	switch {
	case l.Number > c.line.Number:
	case l.Number > 0 && l.equal(c.line):
		return nil
	default:
		return WrongNumber{c.line.Number + 1}
	}
	if _, can := l.at(c.base.Now()); !can || l.Scale != 0 && !(l.Scale >= clock.MinScale && l.Scale <= clock.MaxScale) {
		return ErrLine
	}
	c.endWait()
	c.says(l, l.Scale)
	if !c.begun {
		c.begun = true
		c.begin()
	}
	c.follow()
	return nil
}

// Step moves the time forward by d, and has it stand there until the next Step or line. d may be 0.
func (c *Clock) Step(d time.Duration) error {
	c.moving.Lock()
	defer c.moving.Unlock()
	if d < 0 || c.speed.Now().Add(d).After(clock.Last) {
		return ErrLine
	}
	c.endWait()
	c.says(c.line, 0)
	c.speed.SetScale(0) //nolint:errcheck // 0 is a scale
	if d == 0 {
		return nil
	}
	c.begun = true
	return c.speed.Advance(d)
}

// begin sets the clock to the line. It requires c.moving.
func (c *Clock) begin() {
	c.speed.SetScale(0) //nolint:errcheck // 0 is a scale
	at, _ := c.line.at(c.base.Now())
	c.speed.Begin(at) //nolint:errcheck // Set has looked at it
}

func (c *Clock) says(l Line, scale float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.line, c.scale = l, scale
}

// endWait requires c.moving.
func (c *Clock) endWait() {
	c.waits++
	if c.wait != nil {
		c.wait.Stop()
		c.wait = nil
	}
}

// follow has the clock go by the line, or stand until the line is there. It requires c.moving.
func (c *Clock) follow() {
	l := c.line
	now := c.speed.Now()
	at, _ := l.at(c.base.Now())
	if behind := now.Sub(at); behind > 0 {
		c.speed.SetScale(0) //nolint:errcheck // 0 is a scale
		if l.Scale == 0 {
			return
		}
		c.waits++
		this := c.waits
		d := min(math.Ceil(float64(behind)/l.Scale), math.MaxInt64/2)
		c.wait = c.base.AfterFunc(time.Duration(d), func() {
			c.moving.Lock()
			defer c.moving.Unlock()
			if this == c.waits {
				c.follow()
			}
		})
		return
	}
	c.speed.SetScale(l.Scale) //nolint:errcheck // Set has looked at it
	// Once more, as the time that passed since counts a thousandfold at the highest scale.
	now = c.speed.Now()
	if at, _ = l.at(c.base.Now()); at.After(now) {
		c.speed.Advance(at.Sub(now)) //nolint:errcheck // a line that has come past the last instant stays there
	}
}
