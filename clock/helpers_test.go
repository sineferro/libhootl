// SPDX-License-Identifier: BSD-3-Clause

package clock_test

import (
	"slices"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/testing/await"
)

// epoch is what the clocks under test read at first.
var epoch = time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)

// fired is what a timer's channel holds, and whether it holds anything.
func fired(c <-chan time.Time) (time.Time, bool) {
	select {
	case t := <-c:
		return t, true
	default:
		return time.Time{}, false
	}
}

// within fails the test instead of hanging it when f blocks.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	await.Within(t, done, what+" to return")
}

// advance advances d by dt, and fails the test where that blocks.
func advance(t *testing.T, d *clock.Driven, dt time.Duration) {
	t.Helper()
	within(t, "Advance", func() { d.Advance(dt) })
}

// steps checks that an advance of the clock made stops at each due time it reaches: a timer's function reads its
// own due time and may arm another, which fires in the same advance where it falls due within it, and not where it
// falls past it.
func steps(t *testing.T, made func() (clock.Clock, func(time.Duration))) {
	t.Helper()
	type seen struct {
		name string
		at   time.Duration
	}
	t.Run("timers fire in due order, each reading its own due time, and the advance ends at its target", func(t *testing.T) {
		c, adv := made()
		var got []seen
		for _, name := range []string{"late", "early"} {
			dt := map[string]time.Duration{"early": time.Second, "late": 2 * time.Second}[name]
			c.AfterFunc(dt, func() { got = append(got, seen{name, c.Now().Sub(epoch)}) })
		}
		adv(3 * time.Second)
		if want := []seen{{"early", time.Second}, {"late", 2 * time.Second}}; !slices.Equal(got, want) {
			t.Errorf("fired %v, want %v", got, want)
		}
		if now := c.Now(); !now.Equal(epoch.Add(3 * time.Second)) {
			t.Errorf("Now() = %v after the advance, want its target", now.Sub(epoch))
		}
	})
	t.Run("a timer a function arms within the advance fires in it, at its own due time", func(t *testing.T) {
		c, adv := made()
		var at time.Duration
		var next <-chan time.Time
		c.AfterFunc(time.Second, func() {
			next = c.After(time.Second)
			c.AfterFunc(time.Second, func() { at = c.Now().Sub(epoch) })
		})
		adv(3 * time.Second)
		if v, ok := fired(next); !ok || !v.Equal(epoch.Add(2*time.Second)) || at != 2*time.Second {
			t.Errorf("the timers armed at 1s fired %v carrying %v and ran at %v, want both at 2s", ok, v.Sub(epoch), at)
		}
	})
	t.Run("a timer a function arms past the advance waits for the next", func(t *testing.T) {
		c, adv := made()
		var at time.Duration
		c.AfterFunc(time.Second, func() { c.AfterFunc(5*time.Second, func() { at = c.Now().Sub(epoch) }) })
		adv(3 * time.Second)
		if at != 0 {
			t.Fatalf("a timer due at 6s ran at %v in an advance to 3s", at)
		}
		adv(3 * time.Second)
		if at != 6*time.Second {
			t.Errorf("the timer due at 6s ran at %v", at)
		}
	})
}

// dueNow checks that c runs a function already due outside the call that arms it, whose caller may hold what the function
// takes.
func dueNow(t *testing.T, c clock.Clock) {
	t.Helper()
	t.Run("a function already due as it is armed runs outside the call", func(t *testing.T) {
		for _, d := range []time.Duration{0, -time.Second} {
			held, ran := make(chan struct{}), make(chan struct{})
			within(t, "AfterFunc", func() { c.AfterFunc(d, func() { <-held; close(ran) }) })
			close(held)
			within(t, "the function", func() { <-ran })
		}
	})
}

// armsAt checks the timers armed at an instant: made gives a clock reading epoch and the advance that drives it.
func armsAt(t *testing.T, made func() (clock.Clock, func(time.Duration))) {
	t.Helper()
	t.Run("a timer armed at an instant is due there, however late it is armed", func(t *testing.T) {
		c, adv := made()
		adv(time.Second)
		tm := c.NewTimerAt(epoch.Add(3 * time.Second))
		var ran []time.Duration
		c.AfterFuncAt(epoch.Add(3*time.Second), func() { ran = append(ran, c.Now().Sub(epoch)) })
		adv(2*time.Second - 1)
		if _, ok := fired(tm.C()); ok || len(ran) != 0 {
			t.Fatalf("armed for 3s, fired %v and ran %v before it", ok, ran)
		}
		adv(1)
		if v, ok := fired(tm.C()); !ok || !v.Equal(epoch.Add(3*time.Second)) {
			t.Errorf("at 3s: fired %v carrying %v", ok, v.Sub(epoch))
		}
		if want := []time.Duration{3 * time.Second}; !slices.Equal(ran, want) {
			t.Errorf("the function ran at %v, want %v", ran, want)
		}
	})
	t.Run("at an instant already reached a timer is due at once, and a function runs outside the call", func(t *testing.T) {
		c, adv := made()
		adv(time.Second)
		for _, at := range []time.Time{c.Now(), epoch} {
			tm := c.NewTimerAt(at)
			if _, ok := fired(tm.C()); !ok || tm.Stop() {
				t.Errorf("a timer at %v, armed at 1s, is not due at once", at.Sub(epoch))
			}
			held, ran := make(chan struct{}), make(chan struct{})
			within(t, "AfterFuncAt", func() { c.AfterFuncAt(at, func() { <-held; close(ran) }) })
			close(held)
			within(t, "the function", func() { <-ran })
		}
	})
}
