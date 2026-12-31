// SPDX-License-Identifier: BSD-3-Clause

package inband

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/qemu/qmp"
)

const (
	maxKCS = 300 // bytes of a message or an answer
	// mostKCS is how many bytes of an answer that is too long are read, to have the channel idle for the next message. A
	// controller that sends more never ends.
	mostKCS = 4 * maxKCS
)

// errState is an ErrRules after which the message is sent again.
var errState = fmt.Errorf("%w: the channel is not in the state of the step", ErrRules)

// The limits are those of Linux's KCS driver. A controller that is busy with a change of power can take seconds.
const (
	stepTime = 5 * time.Second // for the controller to take or give one byte, or to start its answer
	aborts   = 2               // how often a message is started again
	kcsPoll  = 10 * time.Millisecond
)

// The control codes, written to the command register.
const (
	getStatusAbort = 0x60
	writeStart     = 0x61
	writeEnd       = 0x62
	readNext       = 0x68
)

// The bits of the status register. obf and ibf say that the output and the input register hold a byte that was not read yet.
// cd says that the last byte written was a control code. The two highest bits are the state.
const (
	obf        = 1 << 0
	ibf        = 1 << 1
	cd         = 1 << 3
	stateShift = 6

	stateIdle  = 0
	stateRead  = 1
	stateWrite = 2
)

type register int

// The registers of a channel, by their names in QEMU.
const (
	idr register = iota // what the server writes
	odr                 // what the controller writes
	str                 // the status
)

// registers are the three registers of one channel. Any error ends the message.
type registers interface {
	get(ctx context.Context, r register) (uint32, error)
	// set writes a register. The server writes str first, to say whether a control code follows, and then idr.
	set(ctx context.Context, r register, v uint32) error
}

// KCS is a KCS channel of an emulated Aspeed controller. Monitor and Channel are required. A channel carries one message at a
// time, so do not use it from several goroutines at once.
type KCS struct {
	Monitor *qmp.Client // of the QEMU that emulates the controller
	Channel int         // the number of the channel, from 1

	Clock clock.Clock // measures the timeouts; nil means the real clock
}

// kcsMessage is one message on its way over a channel.
type kcsMessage struct {
	regs     registers
	clk      clock.Clock
	patience time.Duration
	began    bool // the message was started
	took     bool // the controller took a byte
}

// Exchange sends a message and returns the answer. A message that fails is aborted and sent again up to twice, as Linux does,
// unless Once is set. If ctx ends first, it stops at once and writes nothing more. The next
// message recovers a channel that a failed one left in the middle.
//
// If the controller restarts before the whole answer was read, Exchange fails with ErrRestarted and does not send the message
// again. Nobody can tell whether the controller carried the message out before it restarted.
func (k *KCS) Exchange(ctx context.Context, m Message) (ipmi.Answer, error) {
	return k.over(ctx, &qom{k.Monitor, strconv.Itoa(k.Channel), k.Monitor.Seen(reset)}, m)
}

func (k *KCS) over(ctx context.Context, regs registers, m Message) (ipmi.Answer, error) {
	message := m.Bytes()
	if len(message) > maxKCS {
		return ipmi.Answer{}, ErrLength
	}
	h := &kcsMessage{regs: regs, clk: cmp.Or(k.Clock, clock.Real()), patience: cmp.Or(m.Patience, stepTime)}
	out, err := h.exchange(ctx, message)
	again := func() bool {
		astray := errors.Is(err, errState)
		return astray && !h.began || !m.Once && (astray || errors.Is(err, ErrStalled))
	}
	for failed := 1; failed <= aborts && ctx.Err() == nil && again(); failed++ {
		if err = h.abort(ctx); err == nil {
			out, err = h.exchange(ctx, message)
		}
	}
	switch {
	case errors.Is(err, ErrStalled) || ctx.Err() != nil && errors.Is(err, ctx.Err()):
		return ipmi.Answer{}, stalled(ctx, h.took)
	case err != nil:
		return ipmi.Answer{}, err
	}
	answer, err := m.ParseAnswer(out)
	if err != nil {
		return ipmi.Answer{}, ErrRules
	}
	return answer, nil
}

// wait polls the status until ok returns true for it. It fails with ErrStalled after stepTime.
func (h *kcsMessage) wait(ctx context.Context, ok func(uint32) bool) (uint32, error) {
	return h.waitWithin(ctx, stepTime, ok)
}

func (h *kcsMessage) waitWithin(ctx context.Context, d time.Duration, ok func(uint32) bool) (uint32, error) {
	step, cancel := clock.WithTimeout(ctx, h.clk, d)
	defer cancel()
	for {
		if step.Err() != nil {
			return 0, ErrStalled
		}
		s, err := h.regs.get(ctx, str)
		if err != nil || ok(s) {
			return s, err
		}
		_ = clock.Wait(step, h.clk, kcsPoll)
	}
}

func stateOf(s uint32) uint32 { return s >> stateShift & 3 }

func inputTaken(s uint32) bool { return s&ibf == 0 }

// send waits until the controller has taken the last byte, and writes the next.
func (h *kcsMessage) send(ctx context.Context, command bool, b byte) error {
	if _, err := h.wait(ctx, inputTaken); err != nil {
		return err
	}
	var kind uint32
	if command {
		kind = cd
	}
	if err := h.regs.set(ctx, str, kind); err != nil {
		return err
	}
	return h.regs.set(ctx, idr, uint32(b))
}

// drop reads the byte that the controller wrote, and ignores it.
func (h *kcsMessage) drop(ctx context.Context) error {
	_, err := h.regs.get(ctx, odr)
	return err
}

// taken waits until the controller has taken the last byte. The channel must then be in the write state.
func (h *kcsMessage) taken(ctx context.Context) error {
	s, err := h.wait(ctx, inputTaken)
	if err != nil {
		return err
	}
	h.took = true
	if stateOf(s) != stateWrite {
		return errState
	}
	if s&obf != 0 {
		return h.drop(ctx)
	}
	return nil
}

func (h *kcsMessage) exchange(ctx context.Context, message []byte) ([]byte, error) {
	s, err := h.wait(ctx, inputTaken)
	if err != nil {
		return nil, err
	}
	if stateOf(s) != stateIdle {
		return nil, errState
	}
	if s&obf != 0 {
		if err := h.drop(ctx); err != nil {
			return nil, err
		}
	}
	put := func(command bool, b byte) error {
		if err := h.send(ctx, command, b); err != nil {
			return err
		}
		return h.taken(ctx)
	}
	h.began = true
	if err := put(true, writeStart); err != nil {
		return nil, err
	}
	last := len(message) - 1
	for _, b := range message[:last] {
		if err := put(false, b); err != nil {
			return nil, err
		}
	}
	if err := put(true, writeEnd); err != nil {
		return nil, err
	}
	if err := h.send(ctx, false, message[last]); err != nil {
		return nil, err
	}
	return h.answer(ctx)
}

// answer reads the answer until the channel is idle, and asks for each byte by a control code. It reads an answer that is too
// long as well, up to mostKCS bytes, so that the next message finds the channel idle.
func (h *kcsMessage) answer(ctx context.Context) ([]byte, error) {
	var out []byte
	within := h.patience
	for {
		s, err := h.waitWithin(ctx, within, func(s uint32) bool {
			return inputTaken(s) && (stateOf(s) != stateRead || s&obf != 0)
		})
		within = stepTime
		if err != nil {
			return nil, err
		}
		switch stateOf(s) {
		case stateRead:
			b, err := h.regs.get(ctx, odr)
			if err != nil {
				return nil, err
			}
			out = append(out, byte(b)) //nolint:gosec // the register holds a byte
			if len(out) > mostKCS {
				return nil, ErrRules
			}
			if err := h.send(ctx, false, readNext); err != nil {
				return nil, err
			}
		case stateIdle:
			if s&obf != 0 {
				if err := h.drop(ctx); err != nil {
					return nil, err
				}
			}
			if len(out) > maxKCS {
				return nil, ErrRules
			}
			return out, nil
		default:
			return nil, errState
		}
	}
}

// abort ends a message that failed: it sends the control code and a zero byte, and reads the status that the controller sends
// back. It does not wait for the channel to be idle, because the new start of the message does.
func (h *kcsMessage) abort(ctx context.Context) error {
	if err := h.send(ctx, true, getStatusAbort); err != nil {
		return err
	}
	if _, err := h.wait(ctx, inputTaken); err != nil {
		return err
	}
	if err := h.drop(ctx); err != nil {
		return err
	}
	if err := h.send(ctx, false, 0); err != nil {
		return err
	}
	s, err := h.wait(ctx, inputTaken)
	if err != nil {
		return err
	}
	if stateOf(s) != stateRead {
		return errState
	}
	if _, err := h.wait(ctx, func(s uint32) bool { return s&obf != 0 }); err != nil {
		return err
	}
	if err := h.drop(ctx); err != nil {
		return err
	}
	return h.send(ctx, false, readNext)
}
