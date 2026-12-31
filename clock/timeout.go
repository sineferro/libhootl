// SPDX-License-Identifier: BSD-3-Clause

package clock

import (
	"cmp"
	"context"
	"errors"
	"sync"
	"time"
)

// WithTimeout is like context.WithTimeout, but measures d on the clock c, nil for the real one. When the time is up, ctx.Err() is
// context.DeadlineExceeded, also for the contexts made from ctx.
//
// ctx.Deadline() does not tell the end of d, because other code would compare it with the wall clock.
//
// Always call cancel, which frees the timer. If c stands still, the time is never up. So for a wait on a real device or program,
// pass a clock that runs.
func WithTimeout(parent context.Context, c Clock, d time.Duration) (ctx context.Context, cancel context.CancelFunc) {
	inner, endInner := context.WithCancelCause(parent)
	t := &timeout{Context: parent, inner: inner, ends: map[*func()]struct{}{}}
	release := context.AfterFunc(inner, t.tell) // for the end of the parent
	end := func(why error) {
		release()
		endInner(why)
		t.tell()
	}
	if d <= 0 { // or it would end a little later, on another goroutine
		end(errTimeUp)
		return t, func() {}
	}
	timer := cmp.Or(c, Real()).AfterFunc(d, func() { end(errTimeUp) })
	context.AfterFunc(inner, func() { timer.Stop() }) // a parent may end long before cancel is called
	return t, func() {
		timer.Stop()
		end(nil)
	}
}

// errTimeUp marks a context that its timer ended.
var errTimeUp = errors.New("clock: the time is up")

// timeout is the context of a WithTimeout. inner ends when it ends, but with context.Canceled, because package context lets
// nobody else end a context with another error.
//
// If Value led to inner, package context would end the children together with inner, and with its error. So Value is that of the
// parent, and the children come to AfterFunc. Without that method, each would cost a goroutine.
type timeout struct {
	context.Context // the parent
	inner           context.Context

	mu   sync.Mutex
	ends map[*func()]struct{} // the functions that end the children; nil once they were called
}

func (t *timeout) Done() <-chan struct{} { return t.inner.Done() }

func (t *timeout) Err() error {
	if context.Cause(t.inner) == errTimeUp { //nolint:errorlint // no other error is meant
		return context.DeadlineExceeded
	}
	return t.inner.Err()
}

// AfterFunc is what package context calls to have f end a child.
func (t *timeout) AfterFunc(f func()) (stop func() bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ends == nil {
		go f() // the caller may hold what f needs
		return func() bool { return false }
	}
	t.ends[&f] = struct{}{}
	return func() bool {
		t.mu.Lock()
		defer t.mu.Unlock()
		_, waits := t.ends[&f]
		delete(t.ends, &f)
		return waits
	}
}

// tell ends the children.
func (t *timeout) tell() {
	t.mu.Lock()
	ends := t.ends
	t.ends = nil
	t.mu.Unlock()
	for f := range ends {
		(*f)()
	}
}
