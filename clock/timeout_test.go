// SPDX-License-Identifier: BSD-3-Clause

package clock_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/testing/await"
)

// noTimer waits for the timer to be gone, as one that is stopped by a parent's end is stopped by another goroutine.
func noTimer(t *testing.T, s *stops, d *clock.Driven) {
	t.Helper()
	within(t, "the stop of the timer", func() { <-s.stopped })
	if n := d.Waiters(); n != 0 {
		t.Errorf("%d timers are left", n)
	}
}

// stops is a clock that tells when a timer of its was stopped, once.
type stops struct {
	clock.Clock
	stopped chan struct{}
}

type stopTimer struct {
	clock.Timer
	stopped chan struct{}
}

func (s *stops) AfterFunc(d time.Duration, f func()) clock.Timer {
	return stopTimer{s.Clock.AfterFunc(d, f), s.stopped}
}

func (s stopTimer) Stop() bool {
	is := s.Timer.Stop()
	select {
	case s.stopped <- struct{}{}:
	default:
	}
	return is
}

func TestWithTimeout(t *testing.T) {
	broken := errors.New("broken")
	d := clock.NewDriven(epoch)
	for _, c := range []struct {
		name string
		ends func(parent context.CancelCauseFunc, cancel context.CancelFunc)
		want error // and the cause
	}{
		{"its time", func(context.CancelCauseFunc, context.CancelFunc) { d.Advance(time.Second) }, context.DeadlineExceeded},
		{"cancelled", func(_ context.CancelCauseFunc, cancel context.CancelFunc) { cancel() }, context.Canceled},
		{"the parent's end", func(parent context.CancelCauseFunc, _ context.CancelFunc) { parent(broken) }, broken},
		{"its time, and cancelled later", func(_ context.CancelCauseFunc, cancel context.CancelFunc) {
			d.Advance(time.Second)
			cancel()
		}, context.DeadlineExceeded},
		{"cancelled, and its time later", func(_ context.CancelCauseFunc, cancel context.CancelFunc) {
			cancel()
			d.Advance(time.Second)
		}, context.Canceled},
	} {
		t.Run(c.name, func(t *testing.T) {
			parent, end := context.WithCancelCause(t.Context())
			defer end(nil)
			s := &stops{d, make(chan struct{}, 1)}
			ctx, cancel := clock.WithTimeout(parent, s, time.Second)
			defer cancel()
			var children []context.Context
			for from := ctx; len(children) < 3; {
				child, stop := context.WithCancel(from)
				defer stop()
				if len(children) == 1 {
					child, stop = clock.WithTimeout(from, clock.NewDriven(epoch), time.Hour)
					defer stop()
				}
				children, from = append(children, child), child
			}
			if d.Advance(time.Second - 1); ctx.Err() != nil {
				t.Fatalf("it ended before its time: %v", context.Cause(ctx))
			}
			if _, has := ctx.Deadline(); has {
				t.Error("it tells a time by the wall clock")
			}
			c.ends(end, cancel)
			err := context.Canceled
			if c.want == context.DeadlineExceeded {
				err = c.want
			}
			if ctx.Err() != err || context.Cause(ctx) != c.want {
				t.Errorf("it ended with %v for %v, want %v for %v", ctx.Err(), context.Cause(ctx), err, c.want)
			}
			await.Within(t, ctx.Done(), "the end of the context")
			for i, child := range children {
				await.Within(t, child.Done(), "the end of a child")
				if child.Err() != err || context.Cause(child) != c.want {
					t.Errorf("child %d ended with %v for %v, want %v for %v", i, child.Err(), context.Cause(child), err, c.want)
				}
			}
			noTimer(t, s, d)
		})
	}
}

func TestWithTimeoutCancelStopsTheTimerAtOnce(t *testing.T) {
	d := clock.NewDriven(epoch)
	_, cancel := clock.WithTimeout(t.Context(), d, time.Second)
	if cancel(); d.Waiters() != 0 {
		t.Error("the timer is left")
	}
}

func TestWithTimeoutThatIsOver(t *testing.T) {
	d := clock.NewDriven(epoch)
	for _, left := range []time.Duration{0, -time.Second} {
		ctx, cancel := clock.WithTimeout(t.Context(), d, left)
		defer cancel()
		if err := ctx.Err(); err != context.DeadlineExceeded {
			t.Errorf("with %v left it is ended by %v", left, err)
		}
	}
	parent, end := context.WithCancel(t.Context())
	end()
	ctx, cancel := clock.WithTimeout(parent, d, 0)
	defer cancel()
	if err := ctx.Err(); err != context.Canceled {
		t.Errorf("of a parent that has ended it is ended by %v", err)
	}
}

type key struct{}

// The contexts that are made from it have ended when the Advance or the cancel that ends it returns, and none of them costs a
// goroutine meanwhile.
func TestWithTimeoutEndsItsChildrenAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := clock.NewDriven(epoch)
		type way struct {
			name string
			end  func(cancel func())
		}
		for _, w := range []way{
			{"its time", func(func()) { d.Advance(time.Second) }},
			{"cancelled", func(cancel func()) { cancel() }},
		} {
			name, end := w.name, w.end
			synctest.Wait()
			before := runtime.NumGoroutine()
			ctx, cancel := clock.WithTimeout(context.WithValue(t.Context(), key{}, "v"), d, time.Second)
			defer cancel()
			var children []context.Context
			for i := range 20 {
				child, stop := context.WithCancel(ctx)
				if i%2 == 0 {
					stop()
					continue
				}
				defer stop()
				children = append(children, child)
			}
			synctest.Wait()
			if n := runtime.NumGoroutine(); n > before {
				t.Errorf("%s: it runs %d goroutines", name, n-before)
			}
			end(cancel)
			for _, child := range children {
				if child.Err() == nil || child.Value(key{}) != "v" {
					t.Fatalf("%s: a child has the error %v and the value %v", name, child.Err(), child.Value(key{}))
				}
			}
			late, stop := context.WithCancel(ctx)
			defer stop()
			if late.Err() != ctx.Err() {
				t.Errorf("%s: a child made after its end has the error %v", name, late.Err())
			}
		}
	})
}

// context.AfterFunc works on it: it runs its function once, or never if it is stopped first.
func TestWithTimeoutAfterFunc(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := clock.NewDriven(epoch)
		ctx, cancel := clock.WithTimeout(t.Context(), d, time.Second)
		defer cancel()
		var ran, stopped int
		after := context.AfterFunc(ctx, func() { ran++ })
		if !context.AfterFunc(ctx, func() { stopped++ })() {
			t.Error("a function that did not run could not be stopped")
		}
		d.Advance(time.Second)
		cancel()
		synctest.Wait()
		if ran != 1 || stopped != 0 || after() {
			t.Errorf("the function ran %d times, and the stopped one %d", ran, stopped)
		}
	})
}

// Package context has a function of its own end each child, which it takes back if the child ends first.
func TestWithTimeoutTellsItsChildren(t *testing.T) {
	ctx, cancel := clock.WithTimeout(t.Context(), clock.NewDriven(epoch), time.Second)
	defer cancel()
	of, ok := ctx.(interface{ AfterFunc(f func()) func() bool })
	if !ok {
		t.Fatal("package context cannot give it a function")
	}
	var ran, taken int
	stopRan, take := of.AfterFunc(func() { ran++ }), of.AfterFunc(func() { taken++ })
	if !take() || take() {
		t.Error("a function is not taken back once")
	}
	if cancel(); ran != 1 || taken != 0 || stopRan() {
		t.Errorf("the function ran %d times, and the one taken back %d", ran, taken)
	}
	late := make(chan struct{})
	if of.AfterFunc(func() { close(late) })() {
		t.Error("a function that came after the end could be taken back")
	}
	await.Within(t, late, "a function that came after the end")
}

// pausing is a parent that lets every other goroutine run while a child is ended.
type pausing struct {
	context.Context
	done chan struct{}
}

func (p pausing) Done() <-chan struct{} { return p.done }

func (p pausing) AfterFunc(func()) (stop func() bool) {
	return func() bool { synctest.Wait(); return true }
}

// No other goroutine may take over the children: cancel would return before they have ended.
func TestWithTimeoutCancelWaitsForItsChildren(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := clock.WithTimeout(pausing{t.Context(), make(chan struct{})}, clock.NewDriven(epoch), time.Second)
		ended := false
		ctx.(interface{ AfterFunc(f func()) func() bool }).AfterFunc(func() {
			time.Sleep(time.Second)
			ended = true
		})
		if cancel(); !ended {
			t.Error("cancel returned while a child was still to end")
		}
	})
}

func TestWithTimeoutFollowsItsClock(t *testing.T) {
	base := clock.NewDriven(epoch)
	c := clock.NewScaled(base)
	scale := func(by float64) {
		if err := c.SetScale(by); err != nil {
			t.Fatal(err)
		}
	}
	scale(0)
	ctx, cancel := clock.WithTimeout(t.Context(), c, 10*time.Second)
	defer cancel()
	if base.Advance(time.Hour); ctx.Err() != nil {
		t.Fatal("it ended while its clock stood still")
	}
	scale(10)
	if base.Advance(time.Second - 1); ctx.Err() != nil {
		t.Fatal("it ended before its time")
	}
	if base.Advance(1); ctx.Err() != context.DeadlineExceeded {
		t.Errorf("after ten seconds of its clock it has %v", ctx.Err())
	}
}

func TestWithTimeoutOfAClockThatStands(t *testing.T) {
	base := clock.NewDriven(epoch)
	c := clock.NewScaled(base)
	if err := c.SetScale(0); err != nil {
		t.Fatal(err)
	}
	_, cancel := clock.WithTimeout(t.Context(), c, time.Second)
	if cancel(); base.Waiters() != 0 {
		t.Error("the timer is left")
	}
}

func ExampleWithTimeout() {
	c := clock.NewDriven(time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC))
	ctx, cancel := clock.WithTimeout(context.Background(), c, time.Minute)
	defer cancel()
	c.Advance(time.Minute)
	<-ctx.Done()
	fmt.Println(ctx.Err())
	// Output: context deadline exceeded
}
