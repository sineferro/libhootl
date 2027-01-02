// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/internal/timings"
	"github.com/sineferro/libhootl/net/sentry"
)

// The switch, named as those of the programs that package watch reads. A bare SENTRY_DSN may be for somebody else.
const dsnSwitch = "TIMINGS_SENTRY_DSN"

const sendWithin = 30 * time.Second // for all events together

var clocked = clock.Real // a test of a silent Sentry drives it

type testRun struct{ program, commit string }

// tell tells the Sentry of the switch of the failed tests, and does nothing without one.
func tell(ctx context.Context, failed []timings.Failure, run testRun) error {
	dsn := os.Getenv(dsnSwitch)
	if dsn == "" || len(failed) == 0 {
		return nil
	}
	// The time at which an event is sent is in the local time, which says where the computer is.
	time.Local = time.UTC
	ctx, cancel := clock.WithTimeout(ctx, clocked(), sendWithin)
	defer cancel()
	event := sentry.Event{Program: run.program, Version: run.commit, Environment: "test", Kind: sentry.TestFailed}
	send := func(e sentry.Event) error {
		// The library's error would quote the DSN.
		if sentry.Send(ctx, dsn, e) != nil {
			return exitcode.Usage.Of(errors.New(dsnSwitch + " is no DSN"))
		}
		return nil
	}
	for _, f := range failed[:min(timings.MaxTold, len(failed))] {
		event.Package, event.Test, event.At = f.Package, f.Test, f.At
		if err := send(event); err != nil {
			return err
		}
	}
	if more := len(failed) - timings.MaxTold; more > 0 {
		event.Package, event.Test, event.More = "", "", more
		return send(event)
	}
	return nil
}
