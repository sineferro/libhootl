// SPDX-License-Identifier: BSD-3-Clause

// Package clock lets code take its time from a value, a Clock, in place of package time. A test or a simulation can then set the
// time.
//
//   - Real is the wall clock.
//   - Driven moves only when a test calls Advance.
//   - Scaled runs faster or slower than another clock, or stands still. It is for a simulation whose time somebody sets.
//   - Guarded runs the functions of timers through a function of yours, which may recover from a panic.
//   - Wait and WithTimeout use a Clock together with a context.
//
// # Advancing
//
// Advance of a Driven or a Scaled steps through time. It stops at each instant where a timer is due. There Now returns that
// instant, and all timers that are due fire, their functions in the order in which they were armed. If such a function arms a
// timer that is due before the end of the advance, that timer fires in the same advance. So one advance of an hour and sixty of a
// minute fire the same timers at the same instants. This does not hold for other goroutines that a timer wakes: they may run
// only after the advance has ended.
//
// # Tests with a Driven
//
// First wait until the code under test has armed its timer, with BlockUntil, and then advance. A test that advances too early
// passes the instant before the timer is armed, and the timer never fires. Two things to know:
//
//   - BlockUntil counts all pending timers. If others are pending too, use clocktest.Spy to wait for the one that you mean.
//   - If a goroutine arms its next timer after one fires, advance to one timer at a time, and wait before each advance.
//
// The timeout of BlockUntil is real time. It only ends a test that has already failed.
//
// If all goroutines of a test can run in a bubble of testing/synctest, the code can take Real there, and the test needs no
// Driven. The package comment of clocktest compares the clocks for tests.
//
// # What stays on the wall clock
//
// A limit that protects the program itself, such as the deadline of a socket, belongs on the wall clock: a Scaled may stand still
// for as long as somebody likes.
package clock
