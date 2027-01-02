// SPDX-License-Identifier: BSD-3-Clause

// Package ended has the message by which a program that has ended is told of: a POST of Ended as JSON to an address that was
// given to the program, with a bearer token, answered with 204. A reader passes over members that it does not know.
package ended

import (
	"time"

	"github.com/sineferro/libhootl/clock/duration"
)

// Reason says in a word how a program ended. A reader passes over a word that it does not know.
type Reason string

// The reasons.
const (
	Done    Reason = "done"    // it returned 0: it ended by itself, or was asked to
	Failed  Reason = "failed"  // it returned another code
	Crashed Reason = "crashed" // Go ended it, with a crash text
	Killed  Reason = "killed"  // it ended without a word, as by SIGKILL
)

// The most bytes of the texts of a message. What is longer is cut at its end.
const (
	MaxID    = 32
	MaxName  = 64 // Program, Version and Reason
	MaxError = 1 << 10
	MaxStack = 32 << 10
)

// Ended is the body of the message.
type Ended struct {
	ID      string `json:"id"` // a random text for this message, as it may come twice
	Program string `json:"program"`
	Version string `json:"version"`
	Reason  Reason `json:"reason"`
	// Code is the exit code, nil for a program that was Killed.
	Code *int `json:"code,omitzero"`
	// Error is the error with which the program returned, or the first line of the crash.
	Error string `json:"error,omitzero"`
	Stack string `json:"stack,omitzero"` // the crash text
	// MemoryKills is how many processes the kernel ended for lack of memory in the cgroup of the program while it ran, 0 for none
	// or if that is not known.
	MemoryKills uint64    `json:"memoryKills,omitzero"`
	Began       time.Time `json:"began"` // by the clock of the computer of the program, as At
	At          time.Time `json:"at"`
	// Ran is how long it ran, by the monotonic clock.
	Ran duration.Duration `json:"ran"`
}
