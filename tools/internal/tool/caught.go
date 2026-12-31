// SPDX-License-Identifier: BSD-3-Clause

package tool

import "errors"

// ErrPanic is what a panic of a library over a damaged image becomes.
var ErrPanic = errors.New("it is damaged in a way that the program does not understand")

// Caught is to be deferred around a call of a library that may panic over a damaged image. It makes that an error.
func Caught(err *error) {
	if recover() != nil {
		*err = ErrPanic
	}
}
