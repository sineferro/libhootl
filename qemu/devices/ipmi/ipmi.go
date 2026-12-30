// SPDX-License-Identifier: BSD-3-Clause

// Package ipmi sends IPMI messages to the management controller that a QEMU emulates, from the side of the server that the
// controller manages. The controller's own firmware answers them, as it answers a server's BIOS or operating system.
//
// A server reaches its controller by one of two interfaces, and this package has a type for each. KCS works through three
// registers of the controller, which it reaches by QEMU's monitor. SSIF works over an SMBus, which it reaches by a socket of
// QEMU's device i2c-extern-controller. Fill in the fields and call Exchange with each Message. Both types fail with the same
// errors.
//
// The bytes of a message are those that IPMI 2.0 defines: the network function and LUN in one byte, then the command, then the
// data. An answer has the network function and LUN, the command, the completion code, and the data.
package ipmi

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	// ErrLength means that the message was not sent, because its length is wrong. A message has at least 2 bytes, and at most
	// 300 over KCS or 255 over SSIF.
	ErrLength = errors.New("ipmi: a message of a length that cannot be sent")
	// ErrStalled means that the controller did not answer in time, or that the context ended first. In the second case the
	// error is that of the context too.
	ErrStalled = errors.New("ipmi: no answer in time")
	// ErrUntaken is an ErrStalled where the controller did not take even the first byte. Its firmware probably does not serve
	// this interface.
	ErrUntaken = fmt.Errorf("%w: no byte of the message was taken", ErrStalled)
	// ErrRules means that the controller broke the rules of the interface, or sent something that does not answer the message.
	ErrRules = errors.New("ipmi: the controller breaks the interface's rules")
	// ErrRestarted means that the controller restarted before it answered. SSIF notices that only if it has a Monitor. The
	// controller may have carried out the message before it restarted.
	ErrRestarted = errors.New("ipmi: the controller restarted before it answered")
	// ErrNoChannel means that the emulated controller does not have the KCS channel.
	ErrNoChannel = errors.New("ipmi: the emulator has no such channel")
	// ErrNoRead means that the controller refuses to be read over SSIF, and has never taken a read. Its firmware does not serve
	// SSIF at that address.
	ErrNoRead = errors.New("ipmi: the controller refuses to be read")
)

// Message is one message to a controller. Only Bytes is required.
type Message struct {
	Bytes []byte
	// Patience is how long the controller may take to answer, once it has the message. Zero means the usual time: 5 seconds to
	// start the answer over KCS, and 19 seconds to give it over SSIF.
	Patience time.Duration
	// Once is for a message that must not be carried out twice. The controller then gets it at most once. Without Once, a message
	// whose answer does not come is sent again, and the controller may have carried it out before.
	Once bool
}

// reset is QEMU's event for a restart of the machine that it emulates.
const reset = "RESET"

// stalled is the error of a message that got no answer. took says whether the controller took a byte of it.
func stalled(ctx context.Context, took bool) error {
	err := ErrStalled
	if !took {
		err = ErrUntaken
	}
	if ctx.Err() != nil {
		err = fmt.Errorf("%w: %w", err, ctx.Err())
	}
	return err
}

// answers says whether got is an answer to message: an answer's network function is the message's plus 1.
func answers(got, message []byte) bool {
	return len(got) >= 3 && got[0]>>2 == message[0]>>2+1 && got[1] == message[1]
}
