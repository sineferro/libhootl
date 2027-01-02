// SPDX-License-Identifier: BSD-3-Clause

// Package tap takes a tap interface that somebody has made beforehand, for a program that carries its frames or that gives it
// to a QEMU. It never makes one. Taps are for Linux: elsewhere every call fails with ErrNoTaps.
//
// An error names the tap and says what is wrong with it, for the person who chose it. By errors.Is a program can tell which of
// ErrNone, ErrDown, ErrBusy and ErrOther it is.
package tap

import "errors"

var (
	// ErrNone means that there is no interface of that name.
	ErrNone = errors.New("no such tap")
	// ErrDown means that the tap is down, and so carries no frame.
	ErrDown = errors.New("tap down")
	// ErrBusy means that another process has the tap.
	ErrBusy = errors.New("tap taken")
	// ErrOther means that the tap cannot be had for another reason: it is not this user's, or the interface is no tap.
	ErrOther = errors.New("tap refused")
	// ErrNoTaps means that the system has none.
	ErrNoTaps = errors.New("a tap is for Linux only")
)

// refusal is a text for people that is one of the errors above without saying its words.
type refusal struct {
	text string
	of   []error
}

func (r *refusal) Error() string   { return r.text }
func (r *refusal) Unwrap() []error { return r.of }
