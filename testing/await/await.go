// SPDX-License-Identifier: BSD-3-Clause

// Package await lets a test wait for an event: for a value from a channel, or for a text that a program writes.
//
// Each wait fails the test after a minute, and then prints the stacks of all goroutines, to show where a rare hang is. The minute
// only ends a test that hangs. No test may rely on it. Call the functions from the goroutine of the test, because they may end
// it.
//
// Try testing/synctest first. In a bubble a wait needs no time limit, and synctest.Wait returns when all goroutines are blocked.
// This package is for tests with real sockets, files or processes. It works in a bubble too, and there fails at once when nothing
// more can happen.
package await

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const limit = time.Minute

// Within returns the next value from c, or the zero value if c is closed. It fails the test if neither happens. The failure says
// that it waited for what.
func Within[T any](t testing.TB, c <-chan T, what string) T {
	t.Helper()
	over := time.NewTimer(limit)
	defer over.Stop()
	select {
	case v := <-c:
		return v
	case <-over.C:
		fails(t, "waited %v in vain for %s", limit, what)
		panic("unreachable")
	}
}

func fails(t testing.TB, format string, args ...any) {
	t.Helper()
	stacks := make([]byte, 1<<20)
	t.Fatalf("%s\n\n%s", fmt.Sprintf(format, args...), stacks[:runtime.Stack(stacks, true)])
}

// Output is an io.Writer for a log or for the output of a program. A test can wait until a text has been written, no matter how
// the writes split it. The zero value is ready to use. Output is safe for concurrent use, but only one goroutine may call Next.
type Output struct {
	mu   sync.Mutex
	text strings.Builder
	more chan struct{} // closed by the next write, where somebody waits for one
	read int           // the end of what Next gave
}

// Write appends b. It never fails.
func (o *Output) Write(b []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.more != nil {
		close(o.more)
		o.more = nil
	}
	return o.text.Write(b)
}

// String returns all that was written so far.
func (o *Output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.String()
}

// Await waits until text has been written. It also finds a text that was written before the call.
func (o *Output) Await(t testing.TB, text string) {
	t.Helper()
	o.Until(t, fmt.Sprintf("%q", text), func(all string) bool { return strings.Contains(all, text) })
}

// Next waits until text has been written after the end of what the last Next returned. It returns everything from there to the
// end of text. Use it to follow a dialogue in which the same words come again.
func (o *Output) Next(t testing.TB, text string) string {
	t.Helper()
	o.mu.Lock()
	from := o.read
	o.mu.Unlock()
	end := 0
	all := o.until(t, fmt.Sprintf("%q behind the first %d bytes", text, from), func(all string) bool {
		at := strings.Index(all[from:], text)
		end = from + at + len(text)
		return at >= 0
	})
	o.mu.Lock()
	defer o.mu.Unlock()
	o.read = end
	return all[from:end]
}

// Until waits until holds returns true for all that was written. It calls holds again after each write. what is the name of the
// event in the failure.
func (o *Output) Until(t testing.TB, what string, holds func(all string) bool) {
	t.Helper()
	o.until(t, what, holds)
}

func (o *Output) until(t testing.TB, what string, holds func(all string) bool) string {
	t.Helper()
	over := time.NewTimer(limit)
	defer over.Stop()
	for {
		o.mu.Lock()
		if o.more == nil {
			o.more = make(chan struct{})
		}
		all, more := o.text.String(), o.more
		o.mu.Unlock()
		if holds(all) {
			return all
		}
		select {
		case <-more:
		case <-over.C:
			fails(t, "waited %v in vain for %s in\n%s", limit, what, all)
		}
	}
}
