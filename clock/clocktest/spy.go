// SPDX-License-Identifier: BSD-3-Clause

package clocktest

import (
	"sync"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// armSafe is real time. It ends a test that would otherwise hang.
const armSafe = time.Minute

// Spy is a clock.Driven that counts the timers that are armed, by their duration. A test calls AwaitArms to wait until the code
// under test has armed the timer that the test means, and then calls Advance. A timer is counted only when an Advance would fire
// it.
type Spy struct {
	*clock.Driven
	mu   sync.Mutex
	arms map[time.Duration]int
	sig  chan struct{}
}

// NewSpy returns a Spy whose time is at.
func NewSpy(at time.Time) *Spy {
	return &Spy{Driven: clock.NewDriven(at), arms: map[time.Duration]int{}, sig: make(chan struct{})}
}

func (s *Spy) note(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.arms[d]++
	close(s.sig)
	s.sig = make(chan struct{})
}

// After returns NewTimer(d).C().
func (s *Spy) After(d time.Duration) <-chan time.Time { return s.NewTimer(d).C() }

// NewTimer arms a timer on the Driven and counts it.
func (s *Spy) NewTimer(d time.Duration) clock.Timer {
	t := s.Driven.NewTimer(d)
	s.note(d)
	return t
}

// AfterFunc arms a timer on the Driven and counts it.
func (s *Spy) AfterFunc(d time.Duration, f func()) clock.Timer {
	t := s.Driven.AfterFunc(d, f)
	s.note(d)
	return t
}

// NewTimerAt counts the timer with the duration from Now until at.
func (s *Spy) NewTimerAt(at time.Time) clock.Timer {
	d := at.Sub(s.Now())
	t := s.Driven.NewTimerAt(at)
	s.note(d)
	return t
}

// AfterFuncAt counts the timer with the duration from Now until at.
func (s *Spy) AfterFuncAt(at time.Time, f func()) clock.Timer {
	d := at.Sub(s.Now())
	t := s.Driven.AfterFuncAt(at, f)
	s.note(d)
	return t
}

// Seen returns how many timers of duration d have been armed, and a channel that is closed when the next timer of any duration is
// armed.
func (s *Spy) Seen(d time.Duration) (int, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.arms[d], s.sig
}

// Armed returns how many timers of duration d have been armed since the clock was made.
func (s *Spy) Armed(d time.Duration) int {
	n, _ := s.Seen(d)
	return n
}

// AwaitArms waits until n timers of duration d have been armed since the clock was made. It fails the test after a minute.
func (s *Spy) AwaitArms(t testing.TB, d time.Duration, n int) {
	t.Helper()
	for {
		have, sig := s.Seen(d)
		if have >= n {
			return
		}
		select {
		case <-sig:
		case <-time.After(armSafe):
			t.Fatalf("%d timers of %v were armed, not %d", have, d, n)
		}
	}
}
