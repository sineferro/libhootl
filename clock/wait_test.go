// SPDX-License-Identifier: BSD-3-Clause

package clock_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
)

func TestWait(t *testing.T) {
	c := clock.NewDriven(epoch)
	ctx, cancel := context.WithCancel(t.Context())
	got := make(chan error)
	wait := func() {
		go func() { got <- clock.Wait(ctx, c, time.Second) }()
		if err := c.BlockUntil(1, 2*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	wait()
	c.Advance(time.Second)
	if err := <-got; err != nil {
		t.Errorf("a wait that passed: %v", err)
	}
	wait()
	cancel()
	if err := <-got; !errors.Is(err, context.Canceled) || c.Waiters() != 0 {
		t.Errorf("a wait cut short: %v, with %d timers left", err, c.Waiters())
	}
}

func TestWaitOfAContextThatHasEnded(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, c := range []clock.Clock{clock.NewDriven(epoch), clock.Real()} {
		for range 100 {
			if err := clock.Wait(ctx, c, 0); err != context.Canceled {
				t.Fatalf("Wait = %v, want the error of the context", err)
			}
		}
		if err := clock.Wait(t.Context(), c, 0); err != nil {
			t.Errorf("a wait for nothing: %v", err)
		}
	}
}
