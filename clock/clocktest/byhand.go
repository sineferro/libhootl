// SPDX-License-Identifier: BSD-3-Clause

package clocktest

import (
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// ByHand is a clock whose timers fire only when the test calls Ring. Advance moves the time and fires nothing. Ring returns when
// the code under test has received the timer, so the test knows that its goroutine is awake. A timer of zero or less duration
// fires at once, without Ring.
type ByHand struct {
	spy     *Spy
	ring    sync.Mutex    // held during Ring
	stops   chan stopping // Stop asks here while an offer is on
	mu      sync.Mutex
	pending []*handTimer
	settled chan struct{} // closed when the current offer ends. Nil if there is no offer
}

var _ clock.Clock = (*ByHand)(nil)

// NewByHand returns a ByHand whose time is at.
func NewByHand(at time.Time) *ByHand { return &ByHand{spy: NewSpy(at), stops: make(chan stopping)} }

// Now returns the time that the clock was last advanced to.
func (c *ByHand) Now() time.Time { return c.spy.Now() }

// Advance moves the time by d. It fires no timer.
func (c *ByHand) Advance(d time.Duration) { c.spy.Advance(d) }

// AwaitArms waits until n timers of duration d have been armed since the clock was made.
func (c *ByHand) AwaitArms(t testing.TB, d time.Duration, n int) {
	t.Helper()
	c.spy.AwaitArms(t, d, n)
}

// Ring waits until a timer of duration d is armed, and fires it. It returns when the code under test has received from the
// channel of the timer. For a timer of AfterFunc, Ring runs the function and returns after it.
//
// If several timers have this duration, Ring fires one that somebody is receiving from. A timer that the code has abandoned does
// no harm. If a loop arms the timer again after each round, the second Ring returns only after the work of the first round.
//
// Ring fails the test if nobody receives within a minute.
func (c *ByHand) Ring(t testing.TB, d time.Duration) {
	t.Helper()
	c.ring.Lock()
	defer c.ring.Unlock()
	over := time.NewTimer(armSafe)
	defer over.Stop()
	for {
		// Before the look at what is pending, so that none armed since is missed.
		_, armed := c.spy.Seen(d)
		offered, does := c.offer(d)
		if does != nil {
			does()
			return
		}
		cases := []reflect.SelectCase{{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(armed)},
			{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(over.C)}, {Dir: reflect.SelectRecv, Chan: reflect.ValueOf(c.stops)}}
		for _, h := range offered {
			cases = append(cases, reflect.SelectCase{Dir: reflect.SelectSend, Chan: reflect.ValueOf(h.c),
				Send: reflect.ValueOf(c.Now())})
		}
		i, got, _ := reflect.Select(cases)
		if i > 2 {
			c.settle(offered[i-3])
			return
		}
		if i == 2 {
			s := got.Interface().(stopping)
			s.was <- c.settle(s.timer)
			continue
		}
		c.settle(nil)
		if i == 1 {
			t.Fatalf("nobody took the fire of a timer of %v, of which %d are armed", d, len(offered))
		}
	}
}

// offer returns the timers of duration d to send to, until settle is called. If one of them has a function, it returns only that.
func (c *ByHand) offer(d time.Duration) (offered []*handTimer, does func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, h := range c.pending {
		if h.d != d {
			continue
		}
		if h.f != nil {
			c.pending = slices.Delete(c.pending, i, i+1)
			return nil, h.f
		}
		offered = append(offered, h)
	}
	c.settled = make(chan struct{})
	return offered, nil
}

// settle ends an offer. done is the timer that was received or stopped, or nil. settle reports whether it was pending.
func (c *ByHand) settle(done *handTimer) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	close(c.settled)
	c.settled = nil
	i := slices.Index(c.pending, done)
	if i < 0 {
		return false
	}
	c.pending = slices.Delete(c.pending, i, i+1)
	return true
}

// stopping asks Ring to stop a timer. Ring does it itself: it would make its next offer before Stop could take the timer away.
type stopping struct {
	timer *handTimer
	was   chan bool // receives whether the timer was pending
}

type handTimer struct {
	of *ByHand
	d  time.Duration
	c  chan time.Time // without a buffer. Nil for a timer with a function
	f  func()
}

func (h *handTimer) C() <-chan time.Time { return h.c }

// Stop asks the Ring that is offering the timer, if there is one, because only that knows whether the timer has fired.
func (h *handTimer) Stop() bool {
	ask := stopping{h, make(chan bool, 1)}
	for {
		h.of.mu.Lock()
		i, settled := slices.Index(h.of.pending, h), h.of.settled
		if i >= 0 && settled == nil {
			h.of.pending = slices.Delete(h.of.pending, i, i+1)
		}
		h.of.mu.Unlock()
		if i < 0 || settled == nil {
			return i >= 0
		}
		select {
		case h.of.stops <- ask:
			return <-ask.was
		case <-settled:
		}
	}
}

// After returns NewTimer(d).C().
func (c *ByHand) After(d time.Duration) <-chan time.Time { return c.NewTimer(d).C() }

// NewTimer arms a timer that Ring(d) fires.
func (c *ByHand) NewTimer(d time.Duration) clock.Timer {
	h := &handTimer{of: c, d: d, c: make(chan time.Time)}
	if d <= 0 {
		h.c = make(chan time.Time, 1)
		h.c <- c.Now()
	}
	return c.arm(h)
}

// AfterFunc arms a timer. Ring(d) runs f.
func (c *ByHand) AfterFunc(d time.Duration, f func()) clock.Timer {
	if d <= 0 {
		go f()
	}
	return c.arm(&handTimer{of: c, d: d, f: f})
}

// NewTimerAt arms a timer whose duration, for Ring, is the time from Now until at.
func (c *ByHand) NewTimerAt(at time.Time) clock.Timer { return c.NewTimer(at.Sub(c.Now())) }

// AfterFuncAt arms f for the time from Now until at, as NewTimerAt does.
func (c *ByHand) AfterFuncAt(at time.Time, f func()) clock.Timer {
	return c.AfterFunc(at.Sub(c.Now()), f)
}

func (c *ByHand) arm(h *handTimer) clock.Timer {
	if h.d > 0 {
		c.mu.Lock()
		c.pending = append(c.pending, h)
		c.mu.Unlock()
	}
	c.spy.note(h.d)
	return h
}
