// SPDX-License-Identifier: BSD-3-Clause

package clocktest_test

import (
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock/clocktest"
)

func TestSpy(t *testing.T) {
	s := clocktest.NewSpy(epoch)
	at := s.Now().Add(time.Second)
	s.NewTimer(time.Second)
	s.After(time.Second)
	s.NewTimerAt(at)
	s.AfterFunc(time.Second, func() {})
	s.AfterFuncAt(at, func() {})
	if one, two := s.Armed(time.Second), s.Armed(2*time.Second); one != 5 || two != 0 {
		t.Errorf("%d timers of a second and %d of two were armed, want 5 and none", one, two)
	}
	_, next := s.Seen(time.Second)
	go s.NewTimer(2 * time.Second)
	s.AwaitArms(t, 2*time.Second, 1)
	<-next
	s.Advance(time.Second)
	if n := s.Waiters(); n != 1 {
		t.Errorf("%d timers wait after a second, want that of two alone", n)
	}
}
