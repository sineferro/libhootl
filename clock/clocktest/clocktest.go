// SPDX-License-Identifier: BSD-3-Clause

// Package clocktest has clocks for tests of code that takes a clock.Clock.
//
// Which one to take:
//
//   - None of them, if all goroutines of the test can run in a bubble of testing/synctest. The code then gets clock.Real, whose
//     time is that of the bubble. A bubble does not work with real sockets, files that block, or other processes.
//   - clock.Driven, if the code arms one timer at a time. The test waits with BlockUntil until the timer is armed, and advances.
//   - Spy, if the code arms several timers. A Spy is a Driven that also counts the timers by their duration, so that the test can
//     wait for the one that it means.
//   - ByHand, if a goroutine waits for a timer in a loop or among other things, and the test has to know that it got the timer.
//     On a Driven, a timer that fired lies in its channel until the goroutine looks. Ring returns only when the goroutine has it.
//   - Stepping, if the code reads the time and then arms a timer. The clock moves between the two, where a bug would hide.
//   - Shifted, if the code must run at another date, on a clock that goes on as before.
package clocktest
