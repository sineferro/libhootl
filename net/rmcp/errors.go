// SPDX-License-Identifier: BSD-3-Clause

package rmcp

import (
	"errors"
	"fmt"
)

// The errors of this package. Every error it returns wraps one of these.
var (
	// ErrMalformed means that the bytes read break a rule of their format.
	ErrMalformed = errors.New("rmcp: malformed")
	// ErrUnserved means that the bytes may be right, but this package does not support what they ask for: an RMCP class or
	// acknowledgement, an ASF message, an IPMI 1.5 session, a payload type or an algorithm.
	ErrUnserved = errors.New("rmcp: not served")
	// ErrValue means that a value cannot be written: it is too large for its field or for a datagram, it is missing, or it
	// does not belong there.
	ErrValue = errors.New("rmcp: value does not fit its field")
	// ErrNameLength means that a user name is longer than 16 bytes, or does not have the length that the message states.
	ErrNameLength = errors.New("rmcp: user name length")
	// ErrKeyLength means that a password or BMC key is longer than 20 bytes.
	ErrKeyLength = errors.New("rmcp: key too long")
	// ErrNoKey means that a user's key was never set: it is the zero Key, which NewKey does not return without an error.
	ErrNoKey = errors.New("rmcp: no key for the user")
	// ErrProtection means that a packet is not encrypted and authenticated exactly as the cipher suite of its session says.
	ErrProtection = errors.New("rmcp: packet not protected as its session")
	// ErrIntegrity means that an authentication code is wrong. In a session setup the usual reason is a wrong password.
	ErrIntegrity = errors.New("rmcp: authentication code does not match")
	// ErrSequence means that a session sequence number is zero, was received before, or is outside the window, or that there
	// is no window.
	ErrSequence = errors.New("rmcp: sequence number refused")
)

// The text given to malformed and unserved must be a constant: an error never contains input, which may hold a credential.
func malformed(rule string) error { return fmt.Errorf("%w: %s", ErrMalformed, rule) }

func unserved(what string) error { return fmt.Errorf("%w: %s", ErrUnserved, what) }
