// SPDX-License-Identifier: BSD-3-Clause

package clocktest_test

import (
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock/clocktest"
	"github.com/sineferro/libhootl/testing/await"
)

// A test waits until the code has armed the timer that it means to fire, whatever others there are.
func Example() {
	_ = func(t *testing.T) {
		c := clocktest.NewSpy(time.Unix(0, 0))
		done := make(chan struct{})
		go func() { // the code under test
			<-c.After(time.Minute)
			close(done)
		}()
		c.AwaitArms(t, time.Minute, 1)
		c.Advance(time.Minute)
		await.Within(t, done, "the end of the wait")
	}
}
