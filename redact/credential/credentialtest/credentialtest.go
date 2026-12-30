// SPDX-License-Identifier: BSD-3-Clause

// Package credentialtest makes package credential cheap to test with, and counts its work.
//
// The import alone has an effect, on the whole test binary: every credential.Key is made at a low cost, so that a test that makes
// many keys is not slow. Such a key is easy to guess, so a program that is not a test panics at its start if it imports this
// package. A test that only wants cheap keys imports it as _.
package credentialtest

import (
	"sync/atomic"
	"testing"

	"github.com/sineferro/libhootl/redact/credential/internal/hook"
)

var steps, keys atomic.Int64

func init() {
	if !testing.Testing() {
		panic("credentialtest makes keys that are easy to guess, and is for tests alone")
	}
	hook.N = 1 << 4
	hook.Read = func(bytes int) { steps.Add(int64(bytes)) }
	hook.Stretched = func() { keys.Add(1) }
}

// Steps returns how many bytes credential has read since the process started. It counts a byte each time that it is read. A test
// compares the counts for a short and for a long input, to show that the work grows only in step with the length.
func Steps() int64 { return steps.Load() }

// Keys returns how many keys have been made since the process started. A credential.Key is made at its first use, not by NewKey.
func Keys() int64 { return keys.Load() }
