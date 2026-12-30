// SPDX-License-Identifier: BSD-3-Clause

package clock

import (
	"errors"
	"slices"
	"sync"
	"time"
)

// Clock tells the time and arms timers. It is safe for concurrent use. A timer fires once and cannot be reset. A timer with a
// duration of zero or less fires at once.
//
// A type that embeds a Clock and changes Now must change NewTimerAt and AfterFuncAt too, which compare with the time.
type Clock interface {
	Now() time.Time
	// After returns the channel of NewTimer(d). Nothing can stop that timer.
	After(d time.Duration) <-chan time.Time
	NewTimer(d time.Duration) Timer
	// AfterFunc runs f when d has passed. It never runs f before it returns, because the caller may hold a lock that f needs. The
	// C of the Timer is nil.
	AfterFunc(d time.Duration, f func()) Timer
	// NewTimerAt returns a timer that fires when the clock reaches at. Prefer it to NewTimer(at.Sub(c.Now())), which fires too
	// late if the clock is advanced between the two calls.
	NewTimerAt(at time.Time) Timer
	// AfterFuncAt runs f when the clock reaches at. The rest is as for AfterFunc and NewTimerAt.
	AfterFuncAt(at time.Time, f func()) Timer
}

// Timer is a timer of a Clock.
type Timer interface {
	// C returns the channel that receives the time when the timer fires. It has a buffer of one, so the clock never waits for a
	// reader.
	C() <-chan time.Time
	// Stop stops the timer. It returns false if the timer has already fired or been stopped.
	Stop() bool
}

// Real returns the wall clock.
func Real() Clock { return realClock{} }

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
func (realClock) NewTimer(d time.Duration) Timer         { return realTimer{time.NewTimer(d)} }

func (realClock) AfterFunc(d time.Duration, f func()) Timer {
	return realTimer{time.AfterFunc(d, f)}
}

func (realClock) NewTimerAt(at time.Time) Timer { return realTimer{time.NewTimer(time.Until(at))} }

func (realClock) AfterFuncAt(at time.Time, f func()) Timer {
	return realTimer{time.AfterFunc(time.Until(at), f)}
}

type realTimer struct{ t *time.Timer }

func (r realTimer) C() <-chan time.Time { return r.t.C }
func (r realTimer) Stop() bool          { return r.t.Stop() }

var _ Clock = (*Driven)(nil)

// Driven is a clock that moves only when Advance is called. The value on the channel of a timer is the instant at which it was
// due.
type Driven struct {
	mu      sync.Mutex
	now     time.Time
	pending []*drivenTimer
	armed   chan struct{} // closed and replaced when a timer is armed; BlockUntil waits on it
}

type drivenTimer struct {
	d   *Driven
	due time.Time
	ch  chan time.Time
	fn  func() // set for AfterFunc timers, which have no channel
}

// NewDriven returns a Driven whose time is epoch.
func NewDriven(epoch time.Time) *Driven {
	return &Driven{now: epoch, armed: make(chan struct{})}
}

// Now returns the time that the clock was last advanced to.
func (d *Driven) Now() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.now
}

// After returns NewTimer(dt).C().
func (d *Driven) After(dt time.Duration) <-chan time.Time { return d.NewTimer(dt).C() }

// NewTimer arms a timer. An Advance that reaches Now()+dt fires it. Until then it is counted by Waiters.
func (d *Driven) NewTimer(dt time.Duration) Timer { return d.newTimer(in(dt)) }

// NewTimerAt arms a timer. An Advance that reaches at fires it.
func (d *Driven) NewTimerAt(at time.Time) Timer { return d.newTimer(on(at)) }

func (d *Driven) newTimer(due func(now time.Time) time.Time) Timer {
	t := &drivenTimer{d: d, ch: make(chan time.Time, 1)}
	d.arm(t, due)
	return t
}

// AfterFunc runs f inside the Advance that reaches Now()+dt, on the goroutine that called Advance. So f has returned when Advance
// returns. f may use the clock. If dt is zero or less, f runs at once on a goroutine of its own.
func (d *Driven) AfterFunc(dt time.Duration, f func()) Timer { return d.afterFunc(in(dt), f) }

// AfterFuncAt runs f inside the Advance that reaches at, as AfterFunc does.
func (d *Driven) AfterFuncAt(at time.Time, f func()) Timer { return d.afterFunc(on(at), f) }

func (d *Driven) afterFunc(due func(now time.Time) time.Time, f func()) Timer {
	t := &drivenTimer{d: d, fn: f}
	if !d.arm(t, due) {
		go f()
	}
	return t
}

// in and on give when a timer is due, of the time as it is armed.
func in(dt time.Duration) func(time.Time) time.Time {
	return func(now time.Time) time.Time { return now.Add(dt) }
}

func on(at time.Time) func(time.Time) time.Time { return func(time.Time) time.Time { return at } }

// arm holds t until it is due, and says whether it does: one due already has its channel, if any, filled instead.
func (d *Driven) arm(t *drivenTimer, due func(now time.Time) time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t.due = due(d.now); !t.due.After(d.now) {
		if t.ch != nil {
			t.ch <- d.now
		}
		return false
	}
	d.pending = append(d.pending, t)
	close(d.armed)
	d.armed = make(chan struct{})
	return true
}

func (t *drivenTimer) C() <-chan time.Time { return t.ch }

func (t *drivenTimer) Stop() bool {
	t.d.mu.Lock()
	defer t.d.mu.Unlock()
	i := slices.Index(t.d.pending, t)
	if i < 0 {
		return false
	}
	t.d.pending = slices.Delete(t.d.pending, i, i+1)
	return true
}

// Advance moves the clock to Now()+dt and fires the timers that are due on the way, as the package comment describes. It returns
// after their functions, and does not wait for readers of channels. A negative dt panics.
func (d *Driven) Advance(dt time.Duration) {
	if dt < 0 {
		panic("clock: Advance with a negative duration")
	}
	d.mu.Lock()
	target := d.now.Add(dt)
	for {
		next := -1
		for i, t := range d.pending {
			if !t.due.After(target) && (next < 0 || t.due.Before(d.pending[next].due)) {
				next = i
			}
		}
		if next < 0 {
			break
		}
		d.now = later(d.now, d.pending[next].due)
		var calls []*drivenTimer
		d.pending = slices.DeleteFunc(d.pending, func(t *drivenTimer) bool {
			due := !t.due.After(d.now)
			switch {
			case !due:
			case t.fn != nil:
				calls = append(calls, t)
			default:
				t.ch <- t.due
			}
			return due
		})
		d.mu.Unlock()
		for _, t := range calls {
			t.fn()
		}
		d.mu.Lock()
	}
	d.now = later(d.now, target)
	d.mu.Unlock()
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// Waiters returns the number of pending timers: those that have neither fired nor been stopped.
func (d *Driven) Waiters() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.pending)
}

// BlockUntil waits until at least n timers are pending. A test calls it before Advance, so that the code under test has armed its
// timer. All pending timers count, also those of a Scaled that runs on this clock. After timeout, in real time, BlockUntil
// returns an error: the code has not armed its timer.
func (d *Driven) BlockUntil(n int, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		d.mu.Lock()
		have, armed := len(d.pending), d.armed
		d.mu.Unlock()
		if have >= n {
			return nil
		}
		select {
		case <-armed:
		case <-deadline.C:
			return errors.New("clock: timed out waiting for pending timers")
		}
	}
}
