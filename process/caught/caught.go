// SPDX-License-Identifier: BSD-3-Clause

// Package caught is for a panic that a program recovers from and lives through. Call Panic in the deferred function:
//
//	defer func() {
//		if r := recover(); r != nil {
//			caught.Panic(r)
//		}
//	}()
//
// It does nothing unless somebody has asked to be told, as package watch does for a Sentry. Of the panic its kind and its stack
// are told, and never its value.
package caught

import (
	"runtime"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/sineferro/libhootl/process/crash"
)

// maxTold is the most panics that are told in a run. One of each kind and function is among them.
const maxTold = 16

// Caught is what is told of a panic.
type Caught struct {
	Kind   crash.Kind
	Frames []crash.Frame // the innermost first, beginning where the panic was raised
}

type listener struct {
	tell func(Caught)
	mu   sync.Mutex
	told map[string]bool
}

var listening atomic.Pointer[listener]

// Tell has f told of the panics from now on, nil for nobody. f is called by the goroutine that panicked, and one call at a
// time, so it must not wait. At most 16 panics are told, one of each kind and function.
func Tell(f func(Caught)) {
	var l *listener
	if f != nil {
		l = &listener{tell: f, told: map[string]bool{}}
	}
	listening.Store(l)
}

// Panic tells of the panic whose value recover returned, nil for none. It is called in the deferred function that recovered,
// as the stack is that of the panic only there.
func Panic(value any) {
	l := listening.Load()
	if l == nil || value == nil {
		return
	}
	// Only the words of the runtime are read: another value may hold anything.
	says := "panic: "
	if err, is := value.(runtime.Error); is {
		says += err.Error()
	}
	c := Caught{Kind: crash.Parse([]byte(says + "\n")).Kind, Frames: crash.Parse(debug.Stack()).Frames}
	raised := func(f crash.Frame) bool { return f.Package == "" && f.Function == "panic" }
	if i := slices.IndexFunc(c.Frames, raised); i >= 0 {
		c.Frames = c.Frames[i+1:]
	}
	at, _ := crash.Culprit(c.Frames)
	key := string(c.Kind) + " " + at.Package + "." + at.Function
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.told[key] || len(l.told) >= maxTold {
		return
	}
	l.told[key] = true
	l.tell(c)
}
