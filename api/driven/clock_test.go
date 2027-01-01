// SPDX-License-Identifier: BSD-3-Clause

package driven

import (
	"math"
	"sync"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
)

var (
	epoch = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	site  = time.Date(2040, 1, 1, 0, 0, 0, 0, time.UTC)
)

func at(seconds float64) time.Time { return site.Add(time.Duration(seconds * float64(time.Second))) }

func set(t *testing.T, c *Clock, l Line) {
	t.Helper()
	if err := c.Set(l); err != nil {
		t.Fatal(err)
	}
}

func is(t *testing.T, what string, c *Clock, now time.Time, scale float64) {
	t.Helper()
	if !c.Now().Equal(now) || c.Scale() != scale {
		t.Errorf("%s: %v at a scale of %v, want %v at %v", what, c.Now(), c.Scale(), now, scale)
	}
}

func fired(c <-chan time.Time) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func TestTheTimeGoesByTheLine(t *testing.T) {
	base := clock.NewDriven(epoch)
	c := NewClock(base)
	base.Advance(3 * time.Second)
	is(t, "before a line", c, epoch.Add(3*time.Second), 1)
	set(t, c, Line{Number: 1, Epoch: epoch, Site: site, Scale: 2})
	is(t, "3 s after its epoch", c, at(6), 2)
	later := c.After(10 * time.Second)
	base.Advance(5*time.Second - 1)
	if fired(later) {
		t.Error("a timer fires early")
	}
	base.Advance(1)
	if !fired(later) {
		t.Error("10 s at a scale of 2 are 5")
	}
	passed := c.After(time.Minute)
	set(t, c, Line{Number: 2, Epoch: epoch, Site: at(100), Scale: 0})
	if !fired(passed) {
		t.Error("a timer that the line passes fires")
	}
	base.Advance(time.Hour)
	is(t, "at 0", c, at(100), 0)
}

// A parent slowed the time down, and its line came late. By then the clock is ahead of it.
func TestAClockThatIsAheadStandsUntilTheLineIsThere(t *testing.T) {
	base := clock.NewDriven(epoch)
	c := NewClock(base)
	set(t, c, Line{Number: 1, Epoch: epoch, Site: site, Scale: 10})
	base.Advance(3 * time.Second)
	slower := Line{Number: 2, Epoch: epoch.Add(2 * time.Second), Site: at(20), Scale: 2} // is at 22 s by now
	timer := c.After(2 * time.Second)
	set(t, c, slower)
	is(t, "as the line comes", c, at(30), 2)
	base.Advance(4*time.Second - 1)
	is(t, "just before it is there", c, at(30), 2)
	base.Advance(1)
	is(t, "as it is there", c, at(30), 2)
	base.Advance(time.Second - 1)
	if fired(timer) {
		t.Error("a timer fires early")
	}
	base.Advance(1)
	is(t, "after that", c, at(32), 2)
	if !fired(timer) {
		t.Error("a timer does not fire after the clock stood")
	}
}

// Another line, or a step, ends the wait for the one before.
func TestAWaitForALineEnds(t *testing.T) {
	for name, x := range map[string]struct {
		next func(*Clock) error
		want time.Time
	}{
		"by a line": {func(c *Clock) error {
			return c.Set(Line{Number: 2, Epoch: epoch, Site: at(200), Scale: 0})
		}, at(200)},
		"by a step": {func(c *Clock) error { return c.Step(time.Second) }, at(101)},
	} {
		base := clock.NewDriven(epoch)
		c := NewClock(base)
		if err := c.Step(site.Sub(epoch) + 100*time.Second); err != nil {
			t.Fatal(err)
		}
		set(t, c, Line{Number: 1, Epoch: epoch, Site: site, Scale: 1})
		if err := x.next(c); err != nil {
			t.Fatal(err)
		}
		base.Advance(time.Hour)
		is(t, name, c, x.want, 0)
	}
}

func TestALineThatStandsBehind(t *testing.T) {
	base := clock.NewDriven(epoch)
	c := NewClock(base)
	set(t, c, Line{Number: 1, Epoch: epoch, Site: at(5), Scale: 0})
	set(t, c, Line{Number: 2, Epoch: epoch, Site: site, Scale: 0})
	base.Advance(time.Hour)
	is(t, "the line will never be there", c, at(5), 0)
}

// A simulator begins with the time of the computer, which its parent may be years away from.
func TestTheFirstLineIsWhereTheTimeBegins(t *testing.T) {
	for _, begins := range []time.Time{epoch.AddDate(-5, 0, 0), site} {
		base := clock.NewDriven(epoch)
		c := NewClock(base)
		if err := c.Step(0); err != nil {
			t.Fatal(err)
		}
		waits := c.After(2 * time.Second)
		set(t, c, Line{Number: 1, Epoch: epoch, Site: begins, Scale: 2})
		is(t, "at once", c, begins, 2)
		until := c.NewTimerAt(begins.Add(4 * time.Second)).C()
		base.Advance(time.Second - 1)
		if fired(waits) || fired(until) {
			t.Error("a timer fires early")
		}
		base.Advance(1)
		if !fired(waits) {
			t.Error("what waited has as long left as it had")
		}
		base.Advance(time.Second)
		if !fired(until) {
			t.Error("a timer for an instant of the line does not fire")
		}
		set(t, c, Line{Number: 2, Epoch: epoch, Site: begins, Scale: 0})
		is(t, "the second line is not the first", c, begins.Add(4*time.Second), 0)
	}
}

func TestStep(t *testing.T) {
	base := clock.NewDriven(epoch)
	c := NewClock(base)
	if err := c.Step(0); err != nil {
		t.Fatal(err)
	}
	base.Advance(time.Hour)
	is(t, "a step of 0 has it stand", c, epoch, 0)
	timer := c.After(time.Second)
	if err := c.Step(time.Second); err != nil || !fired(timer) {
		t.Errorf("a step fires what it reaches: %v", err)
	}
	is(t, "after a step of a second", c, epoch.Add(time.Second), 0)
	for _, d := range []time.Duration{-1, math.MaxInt64} {
		for range 40 { // some 292 years each
			if c.Step(d) != nil {
				break
			}
		}
		if c.Step(d) != ErrLine {
			t.Errorf("a step of %v is taken", d)
		}
	}
	set(t, c, Line{Number: 1, Epoch: base.Now(), Site: clock.Last, Scale: 0})
	is(t, "a line after steps", c, clock.Last, 0)
}

func TestTheNumbersOfLines(t *testing.T) {
	base := clock.NewDriven(epoch)
	c := NewClock(base)
	third := Line{Number: 3, Epoch: epoch, Site: site, Scale: 1}
	for _, x := range []struct {
		name string
		line Line
		want error
	}{
		{"0 is no number", Line{}, WrongNumber{1}},
		{"any may be the first", third, nil},
		{"the last again", third, nil},
		{"the last again, in another zone", Line{3, epoch.In(time.FixedZone("", 3600)), site.Local(), 1}, nil},
		{"the last with another epoch", Line{3, epoch.Add(1), site, 1}, WrongNumber{4}},
		{"the last with another time", Line{3, epoch, site.Add(1), 1}, WrongNumber{4}},
		{"the last with another scale", Line{3, epoch, site, 2}, WrongNumber{4}},
		{"an older one", Line{2, epoch, site.Add(time.Hour), 0}, WrongNumber{4}},
		{"a later one, with a gap", Line{9, epoch, site, 1}, nil},
	} {
		if err := c.Set(x.line); err != x.want { //nolint:errorlint // they are values
			t.Errorf("%s: %v, want %v", x.name, err, x.want)
		}
	}
	is(t, "the refused ones did nothing", c, site, 1)
}

func TestLinesThatNoClockCanGoBy(t *testing.T) {
	base := clock.NewDriven(epoch)
	c := NewClock(base)
	set(t, c, Line{Number: 1, Epoch: epoch, Site: site, Scale: 1})
	for name, l := range map[string]Line{
		"back":             {2, epoch, site, -1},
		"too fast":         {2, epoch, site, 1001},
		"too slow":         {2, epoch, site, 0.0001},
		"no number":        {2, epoch, site, math.NaN()},
		"past year 9999":   {2, epoch, clock.Last.Add(1), 1},
		"no epoch":         {2, time.Time{}, site, 1},
		"far too long ago": {2, epoch.AddDate(-200, 0, 0), site, 1000},
	} {
		if err := c.Set(l); err != ErrLine { //nolint:errorlint // as it is
			t.Errorf("%s: %v", name, err)
		}
	}
	is(t, "after the refused ones", c, site, 1)
	set(t, c, Line{Number: 2, Epoch: epoch, Site: site, Scale: 1000}) // none of them took the number
}

// The functions of timers may look at the clock, whatever moves it.
func TestATimerThatLooksAtTheClock(t *testing.T) {
	base := clock.NewDriven(epoch)
	c := NewClock(base)
	var scale float64
	set(t, c, Line{Number: 1, Epoch: epoch, Site: epoch, Scale: 1})
	c.AfterFunc(time.Hour, func() { c.Now(); scale = c.Scale() })
	set(t, c, Line{Number: 2, Epoch: epoch, Site: site, Scale: 7})
	if scale != 7 {
		t.Errorf("it saw a scale of %v", scale)
	}
}

// Whoever reads the time while lines come never sees it go back.
func TestTheTimeNeverGoesBack(t *testing.T) {
	c := NewClock(clock.Real())
	from := clock.Real().Now()
	set(t, c, Line{Number: 1, Epoch: from, Site: from, Scale: 1}) // the first may be before
	var readers sync.WaitGroup
	over := make(chan struct{})
	for range 4 {
		readers.Go(func() {
			for last := c.Now(); ; {
				now := c.Now()
				if now.Before(last) {
					t.Errorf("from %v to %v", last, now)
				}
				last = now
				select {
				case <-over:
					return
				default:
				}
			}
		})
	}
	for n := range uint64(300) {
		at := from.Add(time.Duration(n%7) * time.Millisecond)
		set(t, c, Line{Number: n + 2, Epoch: from, Site: at, Scale: float64(n % 3 * 100)})
	}
	close(over)
	readers.Wait()
}
