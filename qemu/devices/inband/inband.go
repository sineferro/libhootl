// SPDX-License-Identifier: BSD-3-Clause

// Package inband is either end of the IPMI between a server and its own management controller, where a QEMU emulates the other
// end. The numbers of IPMI are in the package ipmi at the top of this module, and IPMI over a network is in net/rmcp.
//
// Where QEMU emulates the controller, the program is the server. The controller's own firmware answers, as it answers a server's
// BIOS or operating system. A server reaches its controller by one of three interfaces, and this package has a type for each. KCS
// and BT work through registers of the controller, which they reach by QEMU's monitor: KCS gives each byte by itself, and BT a
// whole message. SSIF works over an SMBus, which it reaches by a socket of QEMU's device i2c-extern-controller. Fill in the
// fields and call Exchange with each Message. All of them fail with the same errors.
//
// Where QEMU emulates the server, the program is the controller. Serve answers what the software of the server asks over QEMU's
// device ipmi-bmc-extern.
//
// All of them take an ipmi.Request and give an ipmi.Answer.
package inband

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sineferro/libhootl/ipmi"
)

var (
	// ErrLength means that the message was not sent, because it is too long. A message has at most 298 bytes of data over KCS,
	// 252 over BT, and 253 over SSIF.
	ErrLength = errors.New("inband: a message of a length that cannot be sent")
	// ErrStalled means that the controller did not answer in time, or that the context ended first. In the second case the
	// error is that of the context too.
	ErrStalled = errors.New("inband: no answer in time")
	// ErrUntaken is an ErrStalled where the controller did not take even the first byte. Its firmware probably does not serve
	// this interface.
	ErrUntaken = fmt.Errorf("%w: no byte of the message was taken", ErrStalled)
	// ErrRules means that the controller broke the rules of the interface, or sent something that does not answer the message.
	ErrRules = errors.New("inband: the controller breaks the interface's rules")
	// ErrRestarted means that the controller restarted before it answered. SSIF notices that only if it has a Monitor. The
	// controller may have carried out the message before it restarted.
	ErrRestarted = errors.New("inband: the controller restarted before it answered")
	// ErrNoChannel means that the emulated controller does not have the KCS channel, or that the QEMU does not have BT.
	ErrNoChannel = errors.New("inband: the emulator has no such channel")
	// ErrNoRead means that the controller refuses to be read over SSIF, and has never taken a read. Its firmware does not serve
	// SSIF at that address.
	ErrNoRead = errors.New("inband: the controller refuses to be read")
)

// Message is a request to a controller, and how it is to be sent.
type Message struct {
	ipmi.Request
	// Patience is how long the controller may take to answer, once it has the message. Zero means the usual time: 5 seconds to
	// start the answer over KCS or to give it over BT, and 19 seconds to give it over SSIF.
	Patience time.Duration
	// Once is for a message that must not be carried out twice. The controller then gets it at most once. Without Once, a message
	// whose answer does not come is sent again, and the controller may have carried it out before.
	Once bool
}

// reset is QEMU's event for a restart of the machine that it emulates.
const reset = "RESET"

// answered is what became of a message: the answer in out, or the error that ended it. took says whether the controller took a
// byte of it.
func (m Message) answered(ctx context.Context, out []byte, err error, took bool) (ipmi.Answer, error) {
	switch {
	case errors.Is(err, ErrStalled) || ctx.Err() != nil && errors.Is(err, ctx.Err()):
		return ipmi.Answer{}, stalled(ctx, took)
	case err != nil:
		return ipmi.Answer{}, err
	}
	answer, err := m.ParseAnswer(out)
	if err != nil {
		return ipmi.Answer{}, ErrRules
	}
	return answer, nil
}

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
