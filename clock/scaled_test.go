// SPDX-License-Identifier: BSD-3-Clause

package clock_test

import (
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/clock/clocktest"
)

func scaledOn(t *testing.T) (*clock.Scaled, *clock.Driven) {
	t.Helper()
	base := clock.NewDriven(epoch)
	return clock.NewScaled(base), base
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantNow(t *testing.T, n *clock.Scaled, want time.Time) {
	t.Helper()
	if got := n.Now(); !got.Equal(want) {
		t.Fatalf("Now() = %v, want %v", got, want)
	}
}

func TestScaled(t *testing.T) {
	t.Run("at scale 1 it reads its base", func(t *testing.T) {
		n, base := scaledOn(t)
		if n.Scale() != 1 {
			t.Fatalf("Scale() = %v, want 1", n.Scale())
		}
		advance(t, base, 5*time.Second)
		wantNow(t, n, epoch.Add(5*time.Second))
	})
	t.Run("a scale runs scaled time that many times faster, from the moment it is set", func(t *testing.T) {
		n, base := scaledOn(t)
		advance(t, base, 2*time.Second)
		must(t, n.SetScale(10))
		wantNow(t, n, epoch.Add(2*time.Second))
		advance(t, base, time.Second)
		wantNow(t, n, epoch.Add(12*time.Second))
		must(t, n.SetScale(0.5))
		advance(t, base, 4*time.Second)
		wantNow(t, n, epoch.Add(14*time.Second))
		if n.Scale() != 0.5 {
			t.Errorf("Scale() = %v, want 0.5", n.Scale())
		}
	})
	t.Run("an advance steps scaled time and leaves the base alone", func(t *testing.T) {
		n, base := scaledOn(t)
		must(t, n.Advance(90*time.Second))
		wantNow(t, n, epoch.Add(90*time.Second))
		if !base.Now().Equal(epoch) {
			t.Errorf("the base moved to %v", base.Now())
		}
		advance(t, base, time.Second)
		wantNow(t, n, epoch.Add(91*time.Second))
	})
	t.Run("a timer fires when scaled time reaches it, by an advance or by its scaled base", func(t *testing.T) {
		n, base := scaledOn(t)
		stepped := n.NewTimer(60 * time.Second)
		must(t, n.Advance(59*time.Second))
		if _, ok := fired(stepped.C()); ok {
			t.Fatal("a 60 s timer fired at 59 s")
		}
		must(t, n.Advance(time.Second))
		if got, ok := fired(stepped.C()); !ok || !got.Equal(epoch.Add(60*time.Second)) {
			t.Fatalf("at 60 s by advance: fired %v at %v, want true at %v", ok, got, epoch.Add(60*time.Second))
		}
		must(t, n.SetScale(10))
		scaled := n.NewTimer(60 * time.Second)
		advance(t, base, 5999*time.Millisecond)
		if _, ok := fired(scaled.C()); ok {
			t.Fatal("a 60 s timer at scale 10 fired after 5.999 base seconds")
		}
		advance(t, base, time.Millisecond)
		if _, ok := fired(scaled.C()); !ok {
			t.Fatal("a 60 s timer at scale 10 did not fire after 6 base seconds")
		}
	})
	t.Run("a scale change retimes a waiting timer by the scaled time it still has to run", func(t *testing.T) {
		n, base := scaledOn(t)
		c := n.NewTimer(60 * time.Second)
		advance(t, base, 30*time.Second)
		must(t, n.SetScale(10))
		advance(t, base, 2999*time.Millisecond)
		if _, ok := fired(c.C()); ok {
			t.Fatal("fired with 0.01 scaled seconds still to run")
		}
		advance(t, base, time.Millisecond)
		if _, ok := fired(c.C()); !ok {
			t.Fatal("did not fire when the remaining 30 scaled seconds ran at scale 10")
		}
	})
	t.Run("at scale 0 scaled time stands, an advance still steps it, and a timer waits for either", func(t *testing.T) {
		n, base := scaledOn(t)
		before := n.NewTimer(10 * time.Second)
		advance(t, base, 4*time.Second)
		must(t, n.SetScale(0))
		during, stopped := n.NewTimer(20*time.Second), n.NewTimer(time.Second)
		advance(t, base, time.Hour)
		wantNow(t, n, epoch.Add(4*time.Second))
		if _, ok := fired(before.C()); ok {
			t.Fatal("a timer armed before the pause fired in it")
		}
		if !stopped.Stop() {
			t.Error("a timer armed in the pause could not be stopped")
		}
		must(t, n.Advance(6*time.Second))
		wantNow(t, n, epoch.Add(10*time.Second))
		if got, ok := fired(before.C()); !ok || !got.Equal(epoch.Add(10*time.Second)) {
			t.Fatalf("an advance to the timer's due time in the pause: fired %v at %v", ok, got)
		}
		must(t, n.SetScale(2))
		advance(t, base, 6999*time.Millisecond)
		if _, ok := fired(during.C()); ok {
			t.Fatal("a timer armed in the pause fired with 2 scaled milliseconds to run")
		}
		advance(t, base, time.Millisecond)
		if _, ok := fired(during.C()); !ok {
			t.Fatal("a timer armed in the pause did not fire once its time had run")
		}
		if _, ok := fired(stopped.C()); ok {
			t.Error("the stopped timer fired")
		}
	})
	t.Run("a negative zero scale stands the clock as 0 does and reads 0", func(t *testing.T) {
		base := &armCount{Driven: clock.NewDriven(epoch)}
		n := clock.NewScaled(base)
		n.NewTimer(time.Second)
		must(t, n.SetScale(math.Copysign(0, -1)))
		if s := n.Scale(); s != 0 || math.Signbit(s) {
			t.Errorf("Scale() = %v, want 0", s)
		}
		armed := base.armed
		base.Advance(time.Microsecond)
		if base.armed != armed {
			t.Errorf("the standing clock armed %d base timers in a base microsecond, want none", base.armed-armed)
		}
	})
	t.Run("an AfterFunc runs once, inside the advance that reaches it, unless stopped", func(t *testing.T) {
		n, _ := scaledOn(t)
		var ran, stoppedRan int
		n.AfterFunc(10*time.Second, func() { ran++ })
		stop := n.AfterFunc(10*time.Second, func() { stoppedRan++ })
		if !stop.Stop() {
			t.Fatal("Stop of a waiting AfterFunc = false")
		}
		for range 3 {
			must(t, n.Advance(10*time.Second))
		}
		if ran != 1 || stoppedRan != 0 {
			t.Errorf("the AfterFunc ran %d times and the stopped one %d, want once and never", ran, stoppedRan)
		}
	})
	due, _ := scaledOn(t)
	dueNow(t, due)
	armsAt(t, func() (clock.Clock, func(time.Duration)) {
		n, _ := scaledOn(t)
		return n, func(d time.Duration) { must(t, n.Advance(d)) }
	})
	t.Run("an advance of the base made as a timer is armed does not put it off", func(t *testing.T) {
		base := &steppedAsArmed{Driven: clock.NewDriven(epoch)}
		n := clock.NewScaled(base)
		base.step = time.Second
		tm := n.NewTimer(3 * time.Second)
		base.Advance(2 * time.Second)
		if _, ok := fired(tm.C()); !ok {
			t.Error("3s of base time after a 3s timer was armed, it has not fired")
		}
	})
	t.Run("an advance of the base between its reading of the time and the arming does not put a timer off",
		func(t *testing.T) {
			base := &steppedAfterRead{Driven: clock.NewDriven(epoch)}
			n := clock.NewScaled(base)
			base.next(3 * time.Second)
			tm := n.NewTimer(3 * time.Second)
			within(t, "the timer the base reached as it was armed", func() { <-tm.C() })
		})
	t.Run("an advance stops at each due time on its way", func(t *testing.T) {
		steps(t, func() (clock.Clock, func(time.Duration)) {
			n, _ := scaledOn(t)
			return n, func(d time.Duration) { must(t, n.Advance(d)) }
		})
	})
	t.Run("a timer the base clock brings due while an advance steps fires in that advance", func(t *testing.T) {
		n, base := scaledOn(t)
		n.AfterFunc(time.Second, func() { base.Advance(4 * time.Second) })
		at := n.NewTimer(5 * time.Second)
		must(t, n.Advance(2*time.Second))
		if v, ok := fired(at.C()); !ok || !v.Equal(epoch.Add(5*time.Second)) {
			t.Errorf("the timer due at 5s, which the base reached in the advance: fired %v carrying %v", ok,
				v.Sub(epoch))
		}
	})
	t.Run("timers due together fire in the order they were armed", func(t *testing.T) {
		n, _ := scaledOn(t)
		var ran, want []int
		for i := range 16 {
			want = append(want, i)
			n.AfterFunc(time.Second, func() { ran = append(ran, i) })
		}
		must(t, n.Advance(time.Second))
		if !slices.Equal(ran, want) {
			t.Errorf("ran %v, want them in the order armed", ran)
		}
	})
	t.Run("a scale or advance that is not a forward finite step is refused and changes nothing", func(t *testing.T) {
		n, base := scaledOn(t)
		must(t, n.SetScale(4))
		for _, s := range []float64{-1, math.NaN(), math.Inf(1), clock.MinScale * 0.9, clock.MaxScale * 1.1} {
			if err := n.SetScale(s); err == nil {
				t.Errorf("SetScale(%v) succeeded", s)
			}
		}
		for _, d := range []time.Duration{0, -time.Nanosecond, math.MinInt64} {
			if err := n.Advance(d); err == nil {
				t.Errorf("Advance(%v) succeeded", d)
			}
		}
		advance(t, base, time.Second)
		wantNow(t, n, epoch.Add(4*time.Second))
		if n.Scale() != 4 {
			t.Errorf("Scale() = %v after refusals, want 4", n.Scale())
		}
	})
	t.Run("advances that would overflow never move the clock backwards", func(t *testing.T) {
		n, _ := scaledOn(t)
		before := n.Now()
		for range 4 {
			_ = n.Advance(math.MaxInt64)
			if now := n.Now(); now.Before(before) {
				t.Fatalf("Now() went from %v to %v", before, now)
			}
			before = n.Now()
		}
	})
	t.Run("the scale's bounds are accepted", func(t *testing.T) {
		n, _ := scaledOn(t)
		for _, s := range []float64{clock.MinScale, clock.MaxScale, 1} {
			if err := n.SetScale(s); err != nil || n.Scale() != s {
				t.Errorf("SetScale(%v) = %v, Scale() %v", s, err, n.Scale())
			}
		}
	})
	t.Run("a timer far beyond what the base can wait does not fire early", func(t *testing.T) {
		n, base := scaledOn(t)
		must(t, n.SetScale(clock.MinScale))
		long := n.NewTimer(math.MaxInt64)
		advance(t, base, 1000*time.Hour)
		if _, ok := fired(long.C()); ok {
			t.Error("a timer due in 292 years fired after 1000 base hours at the slowest scale")
		}
	})
	t.Run("After, Stop and the value a timer carries follow scaled time", func(t *testing.T) {
		n, base := scaledOn(t)
		must(t, n.SetScale(3))
		after := n.After(10 * time.Second)
		stopped := n.NewTimer(10 * time.Second)
		if !stopped.Stop() || stopped.Stop() {
			t.Fatal("Stop of a waiting timer is not true once, then false")
		}
		advance(t, base, 3333333333*time.Nanosecond)
		if _, ok := fired(after); ok {
			t.Fatal("a 10 s After at scale 3 fired 1 ns early in base time")
		}
		advance(t, base, time.Nanosecond)
		got, ok := fired(after)
		if !ok || !got.Equal(epoch.Add(10*time.Second)) {
			t.Fatalf("After(10s) at scale 3: fired %v carrying %v, want %v", ok, got, epoch.Add(10*time.Second))
		}
		if _, ok := fired(stopped.C()); ok {
			t.Error("a stopped timer fired")
		}
	})
	t.Run("a timer armed at another scale fires on an advance at its due time in scaled time", func(t *testing.T) {
		n, _ := scaledOn(t)
		must(t, n.SetScale(10))
		c := n.NewTimer(60 * time.Second)
		must(t, n.Advance(59*time.Second))
		if _, ok := fired(c.C()); ok {
			t.Fatal("fired at 59 scaled seconds")
		}
		must(t, n.Advance(2*time.Second))
		if got, ok := fired(c.C()); !ok || !got.Equal(epoch.Add(60*time.Second)) {
			t.Fatalf("after 61 scaled seconds: fired %v carrying %v, want its due time %v", ok, got,
				epoch.Add(60*time.Second))
		}
	})
	t.Run("a Scaled over a shifted one has its timers fall due as the base runs", func(t *testing.T) {
		base := clock.NewDriven(epoch)
		n := clock.NewScaled(clocktest.Shifted(base, 1000*time.Hour))
		timer := n.NewTimer(time.Second)
		advance(t, base, time.Second)
		if _, ok := fired(timer.C()); !ok {
			t.Error("a scaled timer of a second was not due a second on")
		}
	})
	t.Run("the clock is safe to read while it is driven", func(t *testing.T) {
		n, base := scaledOn(t)
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				for range 200 {
					_ = n.Now()
					_ = n.Scale()
					n.NewTimer(time.Second).Stop()
				}
			})
		}
		for i := range 200 {
			_ = n.SetScale(float64(1 + i%3))
			_ = n.Advance(time.Millisecond)
			base.Advance(time.Millisecond)
		}
		wg.Wait()
		if !n.Now().After(epoch) {
			t.Error("the Scaled did not move")
		}
	})
}

func TestNodeYearBound(t *testing.T) {
	last := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	const step = 200 * 365 * 24 * time.Hour
	n, _ := scaledOn(t)
	for n.Now().Add(step).Before(last) {
		if err := n.Advance(step); err != nil {
			t.Fatalf("Advance(%v) at %v = %v", step, n.Now(), err)
		}
	}
	if err := n.Advance(last.Sub(n.Now())); err != nil {
		t.Fatalf("Advance to %v = %v", last, err)
	}
	wantNow(t, n, last)
	if err := n.Advance(time.Nanosecond); err == nil {
		t.Errorf("Advance(1ns) took scaled time past 9999, to %v", n.Now())
	}
	wantNow(t, n, last)
}

type armCount struct {
	*clock.Driven
	armed int
}

func (a *armCount) AfterFunc(d time.Duration, f func()) clock.Timer {
	a.armed++
	return a.Driven.AfterFunc(d, f)
}

func (a *armCount) AfterFuncAt(at time.Time, f func()) clock.Timer {
	a.armed++
	return a.Driven.AfterFuncAt(at, f)
}

// steppedAsArmed is a driven clock advanced by step just before the next timer is armed on it.
type steppedAsArmed struct {
	*clock.Driven
	step time.Duration
}

func (c *steppedAsArmed) stepped() {
	d := c.step
	c.step = 0
	c.Advance(d)
}

func (c *steppedAsArmed) AfterFunc(d time.Duration, f func()) clock.Timer {
	c.stepped()
	return c.Driven.AfterFunc(d, f)
}

func (c *steppedAsArmed) AfterFuncAt(at time.Time, f func()) clock.Timer {
	c.stepped()
	return c.Driven.AfterFuncAt(at, f)
}

// steppedAfterRead is a driven clock that next has advance by step at the first use of it after its time is read.
type steppedAfterRead struct {
	*clock.Driven
	step time.Duration
	read bool
}

func (c *steppedAfterRead) next(d time.Duration) { c.step, c.read = d, false }

func (c *steppedAfterRead) stepped() {
	if c.read && c.step > 0 {
		d := c.step
		c.step = 0
		c.Advance(d)
	}
}

func (c *steppedAfterRead) Now() time.Time {
	c.stepped()
	c.read = true
	return c.Driven.Now()
}

func (c *steppedAfterRead) AfterFuncAt(at time.Time, f func()) clock.Timer {
	c.stepped()
	return c.Driven.AfterFuncAt(at, f)
}

// Scaled time runs on past what a Duration holds, about 292 years.
func TestScaledRunsForCenturies(t *testing.T) {
	const day = 24 * time.Hour
	n, base := scaledOn(t)
	must(t, n.SetScale(1000))
	due := epoch.AddDate(1000, 0, 0)
	timer := n.NewTimerAt(due)
	for i := range 3 {
		advance(t, base, 120*day)
		if got := n.Now().Sub(epoch.AddDate(0, 0, (i+1)*120*1000)).Abs(); got > time.Millisecond {
			t.Fatalf("after %d days it is %v off", (i+1)*120, got)
		}
	}
	if _, ok := fired(timer.C()); ok {
		t.Fatal("a timer fired before its time")
	}
	advance(t, base, 10*day)
	if at, ok := fired(timer.C()); !ok || !at.Equal(due) {
		t.Errorf("a timer a thousand years ahead: fired %v at %v", ok, at)
	}
}

// ahead is a base that has run on by some time without having fired its timers yet, as the real clock may have.
type ahead struct {
	*clock.Driven
	by time.Duration
}

func (a *ahead) Now() time.Time { return a.Driven.Now().Add(a.by) }

// An advance does not turn the clock back to the due time of a timer that the running base has passed meanwhile.
func TestScaledAdvanceNeverTurnsBack(t *testing.T) {
	base := &ahead{Driven: clock.NewDriven(epoch)}
	n := clock.NewScaled(base)
	n.AfterFunc(time.Second, func() { base.by = time.Minute })
	var at time.Duration
	n.AfterFunc(2*time.Second, func() { at = n.Now().Sub(epoch) })
	if must(t, n.Advance(3*time.Second)); at != time.Minute+time.Second {
		t.Errorf("the second timer fired at %v, want the time that the clock had reached", at)
	}
}

// By rounding, 90 ns at a speed of 0.7 are 62 ns, though a timer for 63 ns is to wait for 90. It fires a nanosecond later, and is
// not woken over and over while the base stands still.
func TestScaledRounding(t *testing.T) {
	base := &armCount{Driven: clock.NewDriven(epoch)}
	n := clock.NewScaled(base)
	must(t, n.SetScale(0.7))
	timer := n.NewTimer(63)
	advance(t, base.Driven, 90)
	wantNow(t, n, epoch.Add(62))
	if _, ok := fired(timer.C()); ok || base.armed != 2 {
		t.Fatalf("it fired: %v, and is armed %d times, want 2", ok, base.armed)
	}
	advance(t, base.Driven, 1)
	if _, ok := fired(timer.C()); !ok {
		t.Error("it did not fire a nanosecond later")
	}
}

func TestScaledBegins(t *testing.T) {
	start := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{start.AddDate(-400, 0, 0), start.AddDate(0, 0, 1), start.AddDate(400, 0, 0)} {
		base := clock.NewDriven(start)
		n := clock.NewScaled(base)
		base.Advance(time.Second)
		waits, until := n.After(2*time.Second), n.NewTimerAt(start.Add(4*time.Second)).C()
		if err := n.Begin(at); err != nil {
			t.Fatal(err)
		}
		if !n.Now().Equal(at) {
			t.Errorf("begins at %v, want %v", n.Now(), at)
		}
		for _, x := range []struct {
			c    <-chan time.Time
			want time.Time
		}{{waits, at.Add(2 * time.Second)}, {until, at.Add(3 * time.Second)}} {
			base.Advance(x.want.Sub(n.Now()) - 1)
			select {
			case <-x.c:
				t.Error("fires early")
			default:
			}
			base.Advance(1)
			select {
			case due := <-x.c:
				if !due.Equal(x.want) {
					t.Errorf("fires at %v, want %v", due, x.want)
				}
			default:
				t.Error("does not fire after as long as it had left")
			}
		}
		if now := n.Now(); n.Begin(clock.Last.Add(1)) == nil || !n.Now().Equal(now) {
			t.Errorf("begins past the last instant, at %v", n.Now())
		}
	}
}
