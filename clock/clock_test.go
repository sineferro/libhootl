// SPDX-License-Identifier: BSD-3-Clause

package clock_test

import (
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/clock"
)

const failsafe = 2 * time.Second

func blockUntil(t *testing.T, d *clock.Driven, n int, timeout time.Duration) (err error) {
	t.Helper()
	within(t, "BlockUntil", func() { err = d.BlockUntil(n, timeout) })
	return err
}

func TestDriven(t *testing.T) {
	armsAt(t, func() (clock.Clock, func(time.Duration)) {
		d := clock.NewDriven(epoch)
		return d, d.Advance
	})
	t.Run("Now starts at the epoch and moves exactly by Advance", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		if got := d.Now(); !got.Equal(epoch) {
			t.Fatalf("Now() = %v, want %v", got, epoch)
		}
		advance(t, d, 90*time.Second)
		advance(t, d, 1500*time.Millisecond)
		if got, want := d.Now(), epoch.Add(91500*time.Millisecond); !got.Equal(want) {
			t.Fatalf("Now() = %v, want %v", got, want)
		}
	})

	t.Run("a timer is due relative to Now when it is created", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		advance(t, d, 10*time.Second)
		c := d.After(5 * time.Second)
		advance(t, d, 4*time.Second)
		if _, ok := fired(c); ok {
			t.Fatal("After(5s) created at +10s fired at +14s")
		}
		advance(t, d, time.Second)
		if got, ok := fired(c); !ok || !got.Equal(epoch.Add(15*time.Second)) {
			t.Fatalf("at +15s: fired %v with %v, want true with +15s", ok, got)
		}
	})

	t.Run("a zero or negative duration fires at once and never waits", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		for _, dt := range []time.Duration{0, -time.Second} {
			if got, ok := fired(d.After(dt)); !ok || !got.Equal(epoch) {
				t.Fatalf("After(%v): fired %v with %v, want true with the epoch", dt, ok, got)
			}
		}
		if n := d.Waiters(); n != 0 {
			t.Fatalf("Waiters() = %d, want 0", n)
		}
	})

	t.Run("timers due in one Advance each fire with their own due time", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		late := d.NewTimer(20 * time.Second)
		early := d.NewTimer(10 * time.Second)
		advance(t, d, 25*time.Second)
		te, ok1 := fired(early.C())
		tl, ok2 := fired(late.C())
		if !ok1 || !ok2 || !te.Equal(epoch.Add(10*time.Second)) || !tl.Equal(epoch.Add(20*time.Second)) {
			t.Fatalf("early %v %v, late %v %v; want both, at +10s and +20s", ok1, te, ok2, tl)
		}
	})

	t.Run("a due timer fires though a later one was armed first", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		late := d.NewTimer(20 * time.Second)
		early := d.NewTimer(10 * time.Second)
		advance(t, d, 15*time.Second)
		if _, ok := fired(early.C()); !ok {
			t.Fatal("timer due at +10s did not fire at +15s")
		}
		if _, ok := fired(late.C()); ok {
			t.Fatal("timer due at +20s fired at +15s")
		}
	})

	t.Run("Advance(0) fires what is due now and nothing else", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		later := d.After(time.Nanosecond)
		advance(t, d, 0)
		if _, ok := fired(later); ok || !d.Now().Equal(epoch) {
			t.Fatalf("Advance(0) fired a future timer or moved Now to %v", d.Now())
		}
	})

	t.Run("a negative Advance panics", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		defer func() {
			if recover() == nil {
				t.Fatal("Advance(-1s) did not panic")
			}
			if !d.Now().Equal(epoch) {
				t.Fatalf("Now() = %v after the refused Advance, want the epoch", d.Now())
			}
		}()
		d.Advance(-time.Second)
	})

	t.Run("a timer fires once", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		c := d.After(time.Second)
		advance(t, d, time.Second)
		if _, ok := fired(c); !ok {
			t.Fatal("did not fire")
		}
		advance(t, d, time.Hour)
		if _, ok := fired(c); ok {
			t.Fatal("fired a second time")
		}
	})

	t.Run("Stop prevents a pending timer and reports a fired one", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		pending := d.NewTimer(5 * time.Second)
		if !pending.Stop() {
			t.Fatal("Stop() on a pending timer = false")
		}
		done := d.NewTimer(time.Second)
		advance(t, d, time.Minute)
		if _, ok := fired(pending.C()); ok {
			t.Fatal("stopped timer fired")
		}
		if done.Stop() {
			t.Fatal("Stop() on a fired timer = true")
		}
	})

	t.Run("Waiters counts armed timers only", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		d.After(time.Second)
		stopped := d.NewTimer(time.Minute)
		d.NewTimer(time.Hour)
		if got := d.Waiters(); got != 3 {
			t.Fatalf("Waiters() = %d after three timers, want 3", got)
		}
		stopped.Stop()
		advance(t, d, time.Second)
		if got := d.Waiters(); got != 1 {
			t.Fatalf("Waiters() = %d after one stop and one fire, want 1", got)
		}
	})

	t.Run("BlockUntil returns promptly once the timer is armed", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		arm := make(chan struct{})
		var once sync.Once
		release := func() { once.Do(func() { close(arm) }) }
		t.Cleanup(release)
		go func() {
			<-arm
			d.After(time.Second)
		}()
		returned := make(chan error, 1)
		// A minute's timeout, so an implementation that only wakes at its timeout misses failsafe.
		go func() { returned <- d.BlockUntil(1, time.Minute) }()
		select {
		case err := <-returned:
			t.Fatalf("BlockUntil(1) returned (%v) before any timer was armed", err)
		case <-time.After(50 * time.Millisecond): // a slow runner can only hide a bug here, never fail a correct clock
		}
		release()
		select {
		case err := <-returned:
			if err != nil {
				t.Fatalf("BlockUntil(1) = %v after a timer was armed", err)
			}
		case <-time.After(failsafe):
			t.Fatal("BlockUntil(1) did not return promptly after a timer was armed")
		}
	})

	t.Run("BlockUntil times out short of n pending timers", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		d.After(time.Second)
		d.NewTimer(time.Second).Stop()
		if err := blockUntil(t, d, 1, failsafe); err != nil {
			t.Fatalf("BlockUntil(1) with one pending = %v", err)
		}
		if err := blockUntil(t, d, 2, 100*time.Millisecond); err == nil {
			t.Fatal("BlockUntil(2) with one pending (one stopped) = nil")
		}
		d.After(time.Second)
		if err := blockUntil(t, d, 1, failsafe); err != nil {
			t.Fatalf("BlockUntil(1) with two pending = %v; it waits for at least n", err)
		}
		advance(t, d, time.Second)
		if err := blockUntil(t, d, 1, 100*time.Millisecond); err == nil {
			t.Fatal("BlockUntil(1) with every timer fired = nil")
		}
	})

	t.Run("AfterFunc runs its function inside the Advance that reaches it", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		var ran []string
		d.AfterFunc(20*time.Second, func() { ran = append(ran, "late") })
		d.AfterFunc(10*time.Second, func() { ran = append(ran, "early") })
		if d.Waiters() != 2 {
			t.Fatalf("Waiters() = %d, want 2", d.Waiters())
		}
		advance(t, d, 9*time.Second)
		if len(ran) != 0 {
			t.Fatalf("ran %v before either was due", ran)
		}
		advance(t, d, 15*time.Second)
		if strings.Join(ran, ",") != "early,late" {
			t.Fatalf("ran %v, want early,late by the time Advance returned", ran)
		}
	})

	t.Run("an Advance stops at each due time on its way", func(t *testing.T) {
		steps(t, func() (clock.Clock, func(time.Duration)) {
			d := clock.NewDriven(epoch)
			return d, func(dt time.Duration) { advance(t, d, dt) }
		})
	})

	dueNow(t, clock.NewDriven(epoch))

	t.Run("an AfterFunc due now leaves nothing pending", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		d.AfterFunc(0, func() {})
		if n := d.Waiters(); n != 0 {
			t.Fatalf("Waiters() = %d", n)
		}
	})

	t.Run("AfterFuncs due together run in the order they were armed", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		var ran []string
		for _, name := range []string{"first", "second", "third"} {
			d.AfterFunc(time.Second, func() { ran = append(ran, name) })
		}
		advance(t, d, time.Second)
		if strings.Join(ran, ",") != "first,second,third" {
			t.Fatalf("ran %v", ran)
		}
	})

	t.Run("arming an AfterFunc wakes BlockUntil", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := clock.NewDriven(epoch)
			returned := make(chan error, 1)
			go func() { returned <- d.BlockUntil(1, time.Minute) }()
			synctest.Wait() // BlockUntil is now parked on its wake-up, not on its timeout
			d.AfterFunc(time.Second, func() {})
			select {
			case err := <-returned:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(failsafe):
				t.Fatal("BlockUntil did not return when an AfterFunc was armed")
			}
		})
	})

	t.Run("a stopped AfterFunc never runs", func(t *testing.T) {
		d := clock.NewDriven(epoch)
		ran := false
		tm := d.AfterFunc(time.Second, func() { ran = true })
		if tm.C() != nil {
			t.Fatal("an AfterFunc timer has a channel, want nil as with time.AfterFunc")
		}
		if !tm.Stop() {
			t.Fatal("Stop() on a pending AfterFunc = false")
		}
		advance(t, d, time.Hour)
		if ran || d.Waiters() != 0 {
			t.Fatalf("ran = %v, Waiters() = %d after Stop", ran, d.Waiters())
		}
		done := d.AfterFunc(time.Second, func() {})
		advance(t, d, time.Second)
		if done.Stop() {
			t.Fatal("Stop() after the function ran = true")
		}
	})

	t.Run("safe for concurrent use", func(t *testing.T) {
		// Only the race detector sees what this checks, so make race names this package.
		d := clock.NewDriven(epoch)
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for j := range 50 {
					_ = d.Now()
					d.After(time.Duration(j) * time.Millisecond)
					d.NewTimer(time.Hour).Stop()
					_ = d.Waiters()
				}
			})
		}
		for range 50 {
			advance(t, d, time.Millisecond)
		}
		within(t, "the arming goroutines", wg.Wait)
		if got, want := d.Now(), epoch.Add(50*time.Millisecond); !got.Equal(want) {
			t.Fatalf("Now() = %v, want %v", got, want)
		}
	})
}

func TestRealAfterFunc(t *testing.T) {
	dueNow(t, clock.Real())
	ran := make(chan struct{})
	clock.Real().AfterFunc(time.Millisecond, func() { close(ran) })
	select {
	case <-ran:
	case <-time.After(failsafe):
		t.Fatal("the function never ran")
	}

	stopped := make(chan struct{})
	if !clock.Real().AfterFunc(time.Hour, func() { close(stopped) }).Stop() {
		t.Fatal("Stop() before the function ran = false")
	}
}

func TestRealAt(t *testing.T) {
	c := clock.Real()
	for _, past := range []time.Time{c.Now(), c.Now().Add(-time.Hour)} {
		ran := make(chan struct{})
		c.AfterFuncAt(past, func() { close(ran) })
		within(t, "the function", func() { <-ran })
		within(t, "the timer", func() { <-c.NewTimerAt(past).C() })
	}
	later := c.Now().Add(time.Hour)
	if tm, fn := c.NewTimerAt(later), c.AfterFuncAt(later, func() {}); !tm.Stop() || !fn.Stop() {
		t.Error("a timer an hour ahead was due already")
	}
}
