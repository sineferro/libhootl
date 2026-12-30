// SPDX-License-Identifier: BSD-3-Clause

package clocktest_test

import (
	"fmt"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/clock/clocktest"
	"github.com/sineferro/libhootl/testing/await"
)

var epoch = time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)

// fired returns what is in the channel of a timer, and whether anything is.
func fired(c <-chan time.Time) (time.Time, bool) {
	select {
	case at := <-c:
		return at, true
	default:
		return time.Time{}, false
	}
}

// failing is a test that may fail, and says how.
type failing struct {
	testing.TB
	said string
}

func (*failing) Helper() {}
func (f *failing) Fatalf(format string, args ...any) {
	f.said = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func TestByHand(t *testing.T) {
	const tick, alarm = time.Second, time.Hour
	t.Run("a worker has done the work of a ring by the next", func(t *testing.T) {
		c := clocktest.NewByHand(epoch)
		c.Advance(time.Minute)
		end, done, work := make(chan struct{}), make(chan struct{}), 0
		go func() {
			defer close(done)
			next := c.After(tick)
			for {
				select {
				case at := <-next:
					if want := epoch.Add(time.Minute); !at.Equal(want) {
						t.Errorf("the fire says %v, want %v", at, want)
					}
					next = c.After(tick)
					work++
				case <-c.After(alarm): // which it leaves behind each time
					work += 100
				case <-end:
					return
				}
			}
		}()
		for range 3 {
			c.Ring(t, tick)
		}
		c.Ring(t, alarm)
		close(end)
		if <-done; work != 103 {
			t.Errorf("the work is %d, want 103", work)
		}
	})
	t.Run("time alone fires nothing, and a ring leaves the time", func(t *testing.T) {
		c, ran := clocktest.NewByHand(epoch), 0
		timer := c.NewTimer(tick)
		c.AfterFuncAt(epoch.Add(alarm), func() { ran++ })
		c.Advance(2 * alarm)
		if _, fired := fired(timer.C()); fired || ran != 0 {
			t.Errorf("the timer fired: %v, the function ran %d times", fired, ran)
		}
		c.Ring(t, alarm)
		if now := c.Now(); ran != 1 || !now.Equal(epoch.Add(2*alarm)) {
			t.Errorf("the function ran %d times, and the time is %v", ran, now)
		}
	})
	t.Run("a timer stops once, and not after it was rung", func(t *testing.T) {
		c := clocktest.NewByHand(epoch)
		rung, left := c.NewTimerAt(epoch.Add(tick)), c.NewTimer(alarm)
		var all sync.WaitGroup
		all.Go(func() { <-rung.C() })
		c.Ring(t, tick)
		all.Wait()
		f := c.AfterFunc(tick, func() {})
		c.Ring(t, tick)
		for name, got := range map[string][2]bool{"rung": {rung.Stop(), false}, "left": {left.Stop(), true},
			"left, again": {left.Stop(), false}, "of a function": {f.Stop(), false}} {
			if got[0] != got[1] {
				t.Errorf("%s: Stop is %t", name, got[0])
			}
		}
	})
	t.Run("of two alike the one that is read is the one that fired", func(t *testing.T) {
		c := clocktest.NewByHand(epoch)
		left, read := c.NewTimer(tick), c.NewTimer(tick)
		go func() { <-read.C() }()
		c.Ring(t, tick)
		if read.Stop() || !left.Stop() {
			t.Error("the ring took the timer that nobody read")
		}
	})
	t.Run("a stop beside a ring says whether the timer fired", func(t *testing.T) {
		c, fires := clocktest.NewByHand(epoch), make(chan bool)
		for range 100 {
			go func() {
				timer := c.NewTimer(tick)
				<-timer.C()
				fires <- timer.Stop()
			}()
			c.Ring(t, tick)
			if <-fires {
				t.Fatal("a timer that has fired was stopped")
			}
			go func() {
				first := c.NewTimer(tick)
				second := c.NewTimer(tick)
				stopped := first.Stop()
				<-second.C()
				fires <- stopped
			}()
			c.Ring(t, tick)
			if !<-fires {
				t.Fatal("a timer that nobody read was not stopped")
			}
		}
	})
	t.Run("of two stops beside a ring one stops the timer", func(t *testing.T) {
		c, stopped := clocktest.NewByHand(epoch), make(chan bool)
		for range 10_000 { // the two rarely meet in one offer
			go func() {
				first := c.NewTimer(tick)
				second := c.NewTimer(tick)
				var both sync.WaitGroup
				for range 2 {
					both.Go(func() { stopped <- first.Stop() })
				}
				both.Wait()
				<-second.C()
			}()
			rung := make(chan struct{})
			go func() { c.Ring(t, tick); close(rung) }()
			if a, b := <-stopped, <-stopped; a == b {
				t.Fatalf("both stops said %v", a)
			}
			await.Within(t, rung, "the ring")
		}
	})
	t.Run("one that is due already needs no ring", func(t *testing.T) {
		c := clocktest.NewByHand(epoch)
		for _, d := range []time.Duration{0, -tick} {
			timer := c.NewTimer(d)
			if at, has := fired(timer.C()); !has || !at.Equal(epoch) || timer.Stop() {
				t.Errorf("a timer of %v fired: %v, at %v", d, has, at)
			}
			// The caller may hold a lock that the function takes, so the function runs outside of the call.
			var held sync.Mutex
			ran := make(chan struct{})
			held.Lock()
			c.AfterFunc(d, func() { held.Lock(); close(ran); held.Unlock() })
			held.Unlock()
			await.Within(t, ran, "the function")
		}
	})
	t.Run("the arming is counted, by any method", func(t *testing.T) {
		c := clocktest.NewByHand(epoch)
		at := c.Now().Add(tick)
		go func() {
			c.After(tick)
			c.NewTimer(tick)
			c.NewTimerAt(at)
			c.AfterFunc(tick, func() {})
			c.AfterFuncAt(at, func() {})
		}()
		c.AwaitArms(t, tick, 5)
	})
	t.Run("a ring that nobody hears fails after a minute", func(t *testing.T) {
		for want, arm := range map[string]func(c *clocktest.ByHand){
			"nobody took the fire of a timer of 1s, of which 0 are armed": func(c *clocktest.ByHand) {
				c.After(alarm)
				c.NewTimer(tick).Stop()
			},
			"nobody took the fire of a timer of 1s, of which 2 are armed": func(c *clocktest.ByHand) {
				c.After(tick)
				time.AfterFunc(40*time.Second, func() { c.After(tick) })
			},
		} {
			synctest.Test(t, func(t *testing.T) {
				c, f, over, began := clocktest.NewByHand(epoch), &failing{TB: t}, make(chan struct{}), time.Now()
				arm(c)
				go func() { defer close(over); c.Ring(f, tick) }()
				if <-over; f.said != want || time.Since(began) != time.Minute {
					t.Errorf("after %v it says %q, want %q", time.Since(began), f.said, want)
				}
			})
		}
	})
}

func ExampleByHand() {
	c := clocktest.NewByHand(epoch)
	looks := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 2 {
			<-c.After(time.Second)
			looks++
		}
	}()
	t := new(testing.T) // a test has its own
	c.Ring(t, time.Second)
	c.Ring(t, time.Second)
	<-done
	fmt.Println(looks)
	// Output: 2
}
