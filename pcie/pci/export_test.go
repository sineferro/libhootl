// SPDX-License-Identifier: BSD-3-Clause

package pci

// The refusals that no program tells from others.
var (
	ErrText      = errText
	ErrUnplaced  = errUnplaced
	ErrRoots     = errRoots
	ErrForm      = errForm
	ErrMalformed = errMalformed
	ErrNumbers   = errNumbers
	ErrDetail    = errDetail
	ErrTooLarge  = errTooLarge
	ErrTwice     = errTwice
	ErrParent    = errParent
	ErrBridge    = errBridge
	ErrOrder     = errOrder
	ErrBuses     = errBuses
	ErrRooted    = errRooted
	ErrLink      = errLink
	ErrNothing   = errNothing
	ErrMany      = errMany
)

// SetBounds sets the bounds on a listing, and returns what puts them back.
func SetBounds(bytes, line, functions int) func() {
	b, l, f := maxBytes, maxLine, maxFunctions
	maxBytes, maxLine, maxFunctions = bytes, line, functions
	return func() { maxBytes, maxLine, maxFunctions = b, l, f }
}
