// SPDX-License-Identifier: BSD-3-Clause

package clocktest_test

import (
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/clock/clocktest"
)

func TestShifted(t *testing.T) {
	const by = 1000 * time.Hour
	t.Run("Now reads the base's time, shifted", func(t *testing.T) {
		base := clock.NewDriven(epoch)
		c := clocktest.Shifted(base, by)
		base.Advance(time.Second)
		if got, want := c.Now(), epoch.Add(by+time.Second); !got.Equal(want) {
			t.Errorf("Now() = %v, want %v", got, want)
		}
	})
	// Either sign: an instant passed on unshifted, or shifted the wrong way, is due too early under one and late under the other.
	for name, by := range map[string]time.Duration{"ahead": by, "behind": -by} {
		t.Run("a timer armed at an instant of the shifted reading falls due when it comes, "+name, func(t *testing.T) {
			base := clock.NewDriven(epoch)
			c := clocktest.Shifted(base, by)
			ran := false
			c.AfterFuncAt(c.Now().Add(time.Second), func() { ran = true })
			timer := c.NewTimerAt(c.Now().Add(time.Second))
			base.Advance(time.Second - 1)
			if _, ok := fired(timer.C()); ok || ran {
				t.Fatalf("armed a second on, fired %v and ran %v before it", ok, ran)
			}
			base.Advance(1)
			if _, ok := fired(timer.C()); !ok || !ran {
				t.Errorf("a second on, fired %v and ran %v, want both", ok, ran)
			}
		})
	}
	t.Run("a wait of a duration lasts that long on the base", func(t *testing.T) {
		base := clock.NewDriven(epoch)
		c := clocktest.Shifted(base, by)
		ran := false
		c.AfterFunc(time.Second, func() { ran = true })
		after, timer := c.After(time.Second), c.NewTimer(time.Second)
		base.Advance(time.Second - 1)
		_, a := fired(after)
		_, b := fired(timer.C())
		if a || b || ran {
			t.Fatalf("armed for a second, fired %v %v and ran %v before it", a, b, ran)
		}
		base.Advance(1)
		_, a = fired(after)
		_, b = fired(timer.C())
		if !a || !b || !ran {
			t.Errorf("a second on, fired %v %v and ran %v, want all", a, b, ran)
		}
	})
}
