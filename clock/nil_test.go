// SPDX-License-Identifier: BSD-3-Clause

package clock_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// A nil clock is the real one, which a bubble advances.
func TestNilClock(t *testing.T) {
	for name, wait := range map[string]func(t *testing.T){
		"Wait": func(t *testing.T) {
			if err := clock.Wait(t.Context(), nil, time.Minute); err != nil {
				t.Error(err)
			}
		},
		"WithTimeout": func(t *testing.T) {
			ctx, cancel := clock.WithTimeout(t.Context(), nil, time.Minute)
			defer cancel()
			if <-ctx.Done(); !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Error(ctx.Err())
			}
		},
		"NewScaled": func(*testing.T) { <-clock.NewScaled(nil).After(time.Minute) },
		"Guarded":   func(*testing.T) { <-clock.Guarded(nil, func(f func()) { f() }).After(time.Minute) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				began := time.Now()
				wait(t)
				if took := time.Since(began); took != time.Minute {
					t.Errorf("it took %v", took)
				}
			})
		})
	}
}
