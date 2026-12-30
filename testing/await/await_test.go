// SPDX-License-Identifier: BSD-3-Clause

package await_test

import (
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/testing/await"
)

// failing is a test that may fail, and says how.
type failing struct {
	testing.TB
	said string
}

func (*failing) Helper() {}
func (f *failing) Fatalf(format string, args ...any) {
	f.said = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// failure is what wait, in a bubble, fails with, and how long it took.
func failure(t *testing.T, wait func(t testing.TB)) (said string, took time.Duration) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		f, began, over := &failing{TB: t}, time.Now(), make(chan struct{})
		go func() { defer close(over); wait(f) }()
		<-over
		said, took = f.said, time.Since(began)
	})
	return said, took
}

func wantFailure(t *testing.T, want string, wait func(t testing.TB)) {
	t.Helper()
	said, took := failure(t, wait)
	first, stacks, _ := strings.Cut(said, "\n\n")
	if first != want || took != time.Minute {
		t.Errorf("after %v it says %q, want %q after a minute", took, first, want)
	}
	if !strings.Contains(stacks, "goroutine ") || !strings.Contains(stacks, "await.") {
		t.Errorf("it comes with no stacks: %q", stacks)
	}
}

func TestWithin(t *testing.T) {
	t.Run("what comes, before or after", func(t *testing.T) {
		c := make(chan int, 1)
		c <- 7
		if got := await.Within(t, c, "the first"); got != 7 {
			t.Errorf("got %d, want 7", got)
		}
		go func() { c <- 8 }()
		if got := await.Within(t, c, "the second"); got != 8 {
			t.Errorf("got %d, want 8", got)
		}
		close(c)
		if got := await.Within(t, c, "the end"); got != 0 {
			t.Errorf("got %d of a closed channel", got)
		}
	})
	t.Run("nothing", func(t *testing.T) {
		wantFailure(t, "waited 1m0s in vain for the end", func(t testing.TB) { await.Within(t, make(chan int), "the end") })
	})
}

func TestOutput(t *testing.T) {
	t.Run("a text that is there, that comes, and that comes in pieces", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var o await.Output
			_, _ = io.WriteString(&o, "one ")
			o.Await(t, "one")
			go func() {
				for _, piece := range []string{"tw", "o th", "ree"} {
					time.Sleep(time.Second)
					if n, err := io.WriteString(&o, piece); n != len(piece) || err != nil {
						t.Errorf("wrote %d of %q, %v", n, piece, err)
					}
				}
			}()
			began := time.Now()
			o.Await(t, "two")
			if took := time.Since(began); took != 2*time.Second {
				t.Errorf("two was seen after %v, want 2s", took)
			}
			o.Await(t, "three")
			if got := o.String(); got != "one two three" {
				t.Errorf("it holds %q", got)
			}
		})
	})
	t.Run("the next of texts that are the same", func(t *testing.T) {
		var o await.Output
		_, _ = io.WriteString(&o, "a> 1\na> 2\nb")
		for _, want := range []string{"a>", " 1\na>", " 2"} {
			if got := o.Next(t, want[len(want)-2:]); got != want {
				t.Errorf("the next is %q, want %q", got, want)
			}
		}
		o.Await(t, "1") // which takes nothing
		go func() { _, _ = io.WriteString(&o, "a> 3") }()
		if got, want := o.Next(t, "a>"), "\nba>"; got != want {
			t.Errorf("the next is %q, want %q", got, want)
		}
	})
	t.Run("what a function says of all of it", func(t *testing.T) {
		var o await.Output
		go func() {
			for range 10 {
				_, _ = io.WriteString(&o, "x")
			}
		}()
		o.Until(t, "ten bytes", func(all string) bool { return len(all) >= 10 })
		if got := o.String(); got != "xxxxxxxxxx" {
			t.Errorf("it holds %q", got)
		}
	})
	t.Run("nothing more, though it goes on being written to", func(t *testing.T) {
		wantFailure(t, "waited 1m0s in vain for \"b\" in\naaa", func(t testing.TB) {
			var o await.Output
			for i := range 3 {
				time.AfterFunc(time.Duration(i)*25*time.Second, func() { _, _ = io.WriteString(&o, "a") })
			}
			o.Await(t, "b")
		})
		wantFailure(t, "waited 1m0s in vain for \"a\" behind the first 1 bytes in\nab", func(t testing.TB) {
			var o await.Output
			_, _ = io.WriteString(&o, "ab")
			o.Next(t, "a")
			o.Next(t, "a")
		})
		wantFailure(t, "waited 1m0s in vain for a word in\na", func(t testing.TB) {
			var o await.Output
			_, _ = io.WriteString(&o, "a")
			o.Until(t, "a word", func(string) bool { return false })
		})
	})
	t.Run("a write wakes all that wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var o await.Output
			began := time.Now()
			var all sync.WaitGroup
			for range 2 {
				all.Go(func() {
					if o.Await(t, "a"); time.Since(began) != time.Second {
						t.Errorf("one was woken after %v", time.Since(began))
					}
				})
			}
			time.Sleep(time.Second)
			_, _ = io.WriteString(&o, "a")
			all.Wait()
		})
	})
	t.Run("many that write and wait", func(t *testing.T) {
		var o await.Output
		var all sync.WaitGroup
		for i := range 8 {
			all.Go(func() {
				for n := range 100 {
					fmt.Fprintf(&o, "<%d.%d>", i, n)
				}
			})
		}
		for i := range 8 {
			o.Await(t, fmt.Sprintf("<%d.99>", i))
		}
		all.Wait()
	})
}
