// SPDX-License-Identifier: BSD-3-Clause

package listen

import (
	"context"
	"errors"
	"slices"
	"syscall"
	"time"

	"github.com/sineferro/libhootl/clock"
)

// While the system is short of descriptors or memory, Accept tries again after a wait. The wait doubles from the first of these
// to the second.
const (
	firstWait = 5 * time.Millisecond
	lastWait  = time.Second
)

// Accept waits for the next connection. accept is the method of a listener, as l.Accept or l.AcceptUnix. While the system has
// too few descriptors or too little memory for another connection, Accept tries again, so a server outlasts the shortage. Any
// other error is returned.
//
// say is called before each wait, for a log. It may be nil. When ctx ends, a wait ends too, but accept has to be ended by closing
// its listener. Servers of net/http do all this by themselves.
func Accept[C any](ctx context.Context, accept func() (C, error), say func(why error, wait time.Duration)) (C, error) {
	for wait := firstWait; ; wait = min(2*wait, lastWait) {
		c, err := accept()
		if err == nil || !short(err) || ctx.Err() != nil {
			return c, err
		}
		if say != nil {
			say(err, wait)
		}
		_ = clock.Wait(ctx, clock.Real(), wait) // If ctx has ended, the next try is the last one.
	}
}

// short tells whether an error is a shortage that can end by itself.
func short(err error) bool {
	return slices.ContainsFunc([]error{syscall.EMFILE, syscall.ENFILE, syscall.ENOBUFS, syscall.ENOMEM},
		func(shortage error) bool { return errors.Is(err, shortage) })
}
