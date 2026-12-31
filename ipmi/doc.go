// SPDX-License-Identifier: BSD-3-Clause

// Package ipmi has the numbers that the IPMI v2.0 specification (revision 1.1) defines, for both ends of the protocol: network
// functions, commands and privilege levels, the parameters of the LAN configuration and of the boot options, and the units of
// serial over LAN.
//
// It has no transport and no state. Packages records and sel, below this one, read what a controller stores. A Request
// travels over a network in the sessions of net/rmcp, and between a server and its own controller in QEMU by
// qemu/devices/inband.
//
// Every refusal is one of the package's errors, in fixed words: it holds no byte and no number of what was refused.
package ipmi

import "errors"

// What is wrong with bytes read, or with a value to be written, here and in the packages below.
var (
	// ErrMalformed refuses bytes that break a rule of their format.
	ErrMalformed = errors.New("ipmi: malformed")
	// ErrUnserved refuses what the specification defines, or leaves to others to define, and the reader does not take apart.
	ErrUnserved = errors.New("ipmi: not served")
	// ErrValue refuses to write a value that its field cannot carry.
	ErrValue = errors.New("ipmi: value does not fit its field")
)
