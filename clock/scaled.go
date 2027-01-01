// SPDX-License-Identifier: BSD-3-Clause

package clock

import (
	"cmp"
	"errors"
	"math"
	"sync"
	"time"
)

var _ Clock = (*Scaled)(nil)

// Scaled is a clock that runs at a multiple of the speed of its base clock, or stands still. Advance also moves it forward by a
// step. Its timers count in scaled time.
//
// A timer that an Advance reaches fires before that Advance returns, on the goroutine that called it. Any other timer fires when
// the base clock wakes the Scaled. Timers that become due together in one Advance or SetScale fire in the order in which they
// were armed.
//
// Each pending timer holds one timer of the base clock. A Driven that is the base counts it in Waiters. A Scaled is safe for
// concurrent use, also by the functions of its timers.
type Scaled struct {
	base Clock

	mu       sync.Mutex
	scale    float64
	from     time.Time // scaled time when the scale was last set or the clock last advanced
	baseFrom time.Time // base time then
	pending  map[*scaledTimer]struct{}
	armed    uint64 // timers armed so far, which orders those due together
}

type scaledTimer struct {
	n    *Scaled
	due  time.Time
	ch   chan time.Time
	fn   func()
	seq  uint64 // its place in the order timers were armed
	wait Timer  // the base timer that wakes it to look again
}

// NewScaled returns a clock that starts at the time of base, in UTC, and runs at the same speed. A nil base is the real clock.
func NewScaled(base Clock) *Scaled {
	base = cmp.Or(base, Real())
	now := base.Now().UTC()
	return &Scaled{base: base, scale: 1, from: now, baseFrom: now, pending: map[*scaledTimer]struct{}{}}
}

// MinScale and MaxScale are the slowest and the fastest speed of a Scaled. The scale 0, at which it stands still, is allowed too.
const (
	MinScale = 1e-3
	MaxScale = 1e3
)

// Last is the latest time that Advance can reach: the last second that a timestamp with a four-digit year can hold.
var Last = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)

var (
	errScale   = errors.New("clock: a scale out of range")
	errBegin   = errors.New("clock: a time to begin at that is past year 9999")
	errAdvance = errors.New("clock: an advance that is not a forward step within year 9999")
)

// longest is about 292 years. Scaled time may run longer than that between two settings of from.
const longest = time.Duration(math.MaxInt64)

func saturated(f float64) time.Duration {
	if f >= math.MaxInt64 {
		return longest
	}
	return time.Duration(f)
}

// now needs n.mu held.
func (n *Scaled) now() time.Time { return n.at(n.base.Now()) }

// at returns the scaled time for the time b of the base clock. It needs n.mu held.
func (n *Scaled) at(b time.Time) time.Time {
	t, ran := n.from, float64(b.Sub(n.baseFrom))*n.scale
	for ; ran >= math.MaxInt64; ran -= math.MaxInt64 {
		t = t.Add(longest)
	}
	return t.Add(time.Duration(ran))
}

// anchor makes the present the point that scaled time is counted from. It needs n.mu held.
func (n *Scaled) anchor() {
	b := n.base.Now()
	n.from, n.baseFrom = n.at(b), b
}

// Now returns the scaled time.
func (n *Scaled) Now() time.Time {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.now()
}

// Scale returns how many scaled seconds pass in one second of the base clock.
func (n *Scaled) Scale() float64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.scale
}

// SetScale sets how many scaled seconds pass in one second of the base clock from now on. The time itself does not jump. At 0 the
// clock stands still, and only Advance moves it. For any other value outside of MinScale to MaxScale, SetScale returns an error
// and changes nothing.
func (n *Scaled) SetScale(f float64) error {
	if f != 0 && !(f >= MinScale && f <= MaxScale) {
		return errScale
	}
	if f == 0 {
		f = 0 // a negative zero would wait on the base for -Inf, which re-arms every nanosecond
	}
	n.mu.Lock()
	n.anchor()
	n.scale = f
	due := n.rearm()
	n.mu.Unlock()
	fire(due)
	return nil
}

// Advance moves the clock forward by d and fires the timers that are due on the way, as the package comment describes. It returns
// an error and changes nothing if d is not positive, or if the clock would pass Last.
func (n *Scaled) Advance(d time.Duration) error {
	if d <= 0 {
		return errAdvance
	}
	n.mu.Lock()
	n.anchor()
	target := n.from.Add(d)
	if !target.After(n.from) || target.After(Last) {
		n.mu.Unlock()
		return errAdvance
	}
	for {
		var next *scaledTimer
		for t := range n.pending {
			if !t.due.After(target) && (next == nil || t.due.Before(next.due)) {
				next = t
			}
		}
		if next == nil {
			break
		}
		n.anchor()
		if next.due.After(n.from) {
			n.from = next.due
		}
		var due []*scaledTimer
		now := n.now()
		for t := range n.pending {
			if !t.due.After(now) {
				t.wait.Stop()
				delete(n.pending, t)
				due = append(due, t)
			}
		}
		n.mu.Unlock()
		fire(due)
		n.mu.Lock()
	}
	n.anchor()
	if target.After(n.from) {
		n.from = target
	}
	due := n.rearm()
	n.mu.Unlock()
	fire(due)
	return nil
}

// Begin sets the clock to at, before or after its time, for when what it has shown so far counts for nobody. No time passes by
// it: a pending timer has as long left as it had, also one that was armed for an instant. It returns an error and changes nothing
// if at is after Last.
func (n *Scaled) Begin(at time.Time) error {
	if at.After(Last) {
		return errBegin
	}
	n.mu.Lock()
	n.anchor()
	was := n.from
	n.from = at.UTC()
	for t := range n.pending {
		t.due = n.from.Add(t.due.Sub(was))
	}
	due := n.rearm()
	n.mu.Unlock()
	fire(due)
	return nil
}

// rearm takes out every timer now due and waits afresh on the rest. It requires n.mu held.
func (n *Scaled) rearm() []*scaledTimer {
	var due []*scaledTimer
	b := n.base.Now()
	now := n.at(b)
	for t := range n.pending {
		t.wait.Stop()
		if !t.due.After(now) {
			delete(n.pending, t)
			due = append(due, t)
			continue
		}
		n.wait(t, b)
	}
	return due
}

// wait asks the base clock to wake t when scaled time should have reached its due time. If that is farther away than the longest
// Duration, or if scaled time stands still, the base clock wakes t earlier, and woken waits again. b is the base's time at which
// t was found not to be due yet. It needs n.mu held.
func (n *Scaled) wait(t *scaledTimer, b time.Time) {
	from, baseFrom := n.from, n.baseFrom
	if t.due.Sub(from) == longest { // it may be nearer to the present
		from, baseFrom = n.at(b), b
	}
	at := baseFrom.Add(saturated(math.Ceil(float64(t.due.Sub(from)) / n.scale)))
	// Rounding can leave scaled time just short of the due time. Without a wait of at least a nanosecond after b, t would then be
	// woken over and over while the base stands still. b must be the time that the caller has read: a base that has been advanced
	// since may have reached the due time, and stand still there.
	if least := b.Add(1); at.Before(least) {
		at = least
	}
	t.wait = n.base.AfterFuncAt(at, func() { n.woken(t) })
}

func (n *Scaled) woken(t *scaledTimer) {
	n.mu.Lock()
	if _, ok := n.pending[t]; !ok {
		n.mu.Unlock()
		return
	}
	b := n.base.Now()
	if t.due.After(n.at(b)) {
		n.wait(t, b)
		n.mu.Unlock()
		return
	}
	delete(n.pending, t)
	n.mu.Unlock()
	fire([]*scaledTimer{t})
}

// fire runs each timer in the order they fall due, those due together in the order they were armed, outside the lock,
// so a function may use the clock.
func fire(ts []*scaledTimer) {
	for len(ts) > 0 {
		first := 0
		for i, t := range ts {
			if t.due.Before(ts[first].due) || t.due.Equal(ts[first].due) && t.seq < ts[first].seq {
				first = i
			}
		}
		t := ts[first]
		ts = append(ts[:first], ts[first+1:]...)
		if t.fn != nil {
			t.fn()
		} else {
			t.ch <- t.due
		}
	}
}

// arm adds a timer due at what due gives of the scaled time it is armed at, with no step between the two. One due at once
// has its channel filled inside the call, or runs its function on a goroutine of its own.
func (n *Scaled) arm(due func(now time.Time) time.Time, fn func()) *scaledTimer {
	n.mu.Lock()
	b := n.base.Now()
	now := n.at(b)
	n.armed++
	t := &scaledTimer{n: n, due: due(now), fn: fn, seq: n.armed}
	if fn == nil {
		t.ch = make(chan time.Time, 1)
	}
	if !t.due.After(now) {
		n.mu.Unlock()
		if fn != nil {
			go fn()
		} else {
			t.ch <- t.due
		}
		return t
	}
	n.pending[t] = struct{}{}
	n.wait(t, b)
	n.mu.Unlock()
	return t
}

// After returns NewTimer(d).C().
func (n *Scaled) After(d time.Duration) <-chan time.Time { return n.NewTimer(d).C() }

// NewTimer arms a timer that fires after d of scaled time.
func (n *Scaled) NewTimer(d time.Duration) Timer { return n.arm(after(d), nil) }

// NewTimerAt arms a timer that fires when scaled time reaches at.
func (n *Scaled) NewTimerAt(at time.Time) Timer { return n.arm(instant(at), nil) }

// AfterFunc runs f after d of scaled time: inside the Advance that reaches it, or on a goroutine of its own.
func (n *Scaled) AfterFunc(d time.Duration, f func()) Timer { return n.arm(after(d), f) }

// AfterFuncAt runs f when scaled time reaches at, as AfterFunc does.
func (n *Scaled) AfterFuncAt(at time.Time, f func()) Timer { return n.arm(instant(at), f) }

func instant(at time.Time) func(time.Time) time.Time {
	return func(time.Time) time.Time { return at }
}

// after is the instant d past now.
func after(d time.Duration) func(time.Time) time.Time {
	return func(now time.Time) time.Time { return now.Add(d) }
}

func (t *scaledTimer) C() <-chan time.Time { return t.ch }

func (t *scaledTimer) Stop() bool {
	t.n.mu.Lock()
	defer t.n.mu.Unlock()
	if _, ok := t.n.pending[t]; !ok {
		return false
	}
	delete(t.n.pending, t)
	t.wait.Stop()
	return true
}
