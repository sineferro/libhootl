// SPDX-License-Identifier: BSD-3-Clause

package clock

import (
	"cmp"
	"context"
	"time"
)

// Wait returns nil when d has passed on c, or on the real clock if c is nil. If ctx ends first, or has already ended,
// Wait returns the error of ctx.
func Wait(ctx context.Context, c Clock, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	t := cmp.Or(c, Real()).NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
