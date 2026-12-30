// SPDX-License-Identifier: BSD-3-Clause

// Package reread holds a value that may be replaced while the program runs, such as a token or a certificate in a file. The value
// is read again at each use. If the new one is broken, the program goes on with the last good one.
package reread

import "sync"

// Value is a value that is read again at each use. While reading fails, it keeps the last good value. Several goroutines may use
// a Value at once.
type Value[T any] struct {
	read func() (T, error)
	told func(error)

	mu   sync.Mutex
	last T
	said string // the last error, until a read succeeds

	untold  error // the newest error that told has not got yet
	telling bool  // told runs
}

// New makes a Value and calls read once. If that fails, New returns the error. Later calls of Now pass their errors to told, but
// not the same error twice in a row. If told is nil, they are dropped.
//
// Read must not call Now. Told may call Now. It gets one error at a time, in the order in which they happened. While told runs,
// calls of Now in other goroutines do not wait for it. If they meet new errors, the next Now after that passes on the newest one.
func New[T any](read func() (T, error), told func(error)) (*Value[T], error) {
	first, err := read()
	if err != nil {
		return nil, err
	}
	return &Value[T]{read: read, told: told, last: first}, nil
}

// Now reads the value and returns it. If reading fails, Now returns the last good value.
func (v *Value[T]) Now() T {
	v.mu.Lock()
	defer v.mu.Unlock()
	if next, err := v.read(); err == nil {
		v.last, v.said = next, ""
	} else if err.Error() != v.said {
		v.said, v.untold = err.Error(), err
	}
	if v.told != nil && v.untold != nil && !v.telling {
		v.tell()
	}
	return v.last
}

// tell requires v.mu, and gives it up while told runs.
func (v *Value[T]) tell() {
	err := v.untold
	v.untold, v.telling = nil, true
	v.mu.Unlock()
	defer func() {
		v.mu.Lock()
		v.telling = false
	}()
	v.told(err)
}
