// SPDX-License-Identifier: BSD-3-Clause

package inband

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/qemu/qmp"
)

// maxBT is how many bytes of a message fit: a byte says the length, which counts the number of the message too.
const maxBT = 254

// The bits of the control register, as the server writes them. The first two clear a pointer, and never read as set. The bits of
// an attention are set by one end and cleared by the other, and busy is changed by each write of a 1.
const (
	clearWrite = 1 << 0
	clearRead  = 1 << 1
	hostAsks   = 1 << 2
	answerCame = 1 << 3
	hostBusy   = 1 << 6
	busy       = 1 << 7 // the controller's

	// btOff is what every register reads as while the firmware does not have the interface on.
	btOff = 0xff
)

// BT is the Block Transfer interface of an emulated Aspeed controller, for which QEMU needs the properties bt-ctrl and bt-data.
// Monitor is required. The interface carries one message at a time, so do not use it from several goroutines at once.
//
// Keep one BT for all messages to a controller. It numbers them, and by the number it tells the answer to a message from a late
// one to a message before.
type BT struct {
	Monitor *qmp.Client // of the QEMU that emulates the controller

	Clock clock.Clock // measures the timeouts; nil means the real clock

	number byte // of the last message
}

// btMessage is one message on its way.
type btMessage struct {
	regs     registers
	clk      clock.Clock
	patience time.Duration
	took     bool // the controller took the message
}

// Exchange sends a message and returns the answer. Each step has as long as one of KCS. A message that the controller does not
// take or answer in time is sent again up to twice, unless Once is set. If ctx ends first, it stops at once and writes nothing
// more. The next message recovers an interface that a failed one left in the middle.
//
// If the controller restarts before the whole answer was read, Exchange fails with ErrRestarted and does not send the message
// again.
func (b *BT) Exchange(ctx context.Context, m Message) (ipmi.Answer, error) {
	return b.over(ctx, &qom{monitor: b.Monitor, resets: b.Monitor.Seen(reset)}, m)
}

func (b *BT) over(ctx context.Context, regs registers, m Message) (ipmi.Answer, error) {
	message := m.Bytes()
	if len(message) > maxBT {
		return ipmi.Answer{}, ErrLength
	}
	h := &btMessage{regs: regs, clk: cmp.Or(b.Clock, clock.Real()), patience: cmp.Or(m.Patience, stepTime)}
	for failed := 0; ; failed++ {
		b.number++
		out, err := h.exchange(ctx, b.number, message)
		if m.Once || failed == aborts || !errors.Is(err, ErrStalled) {
			return m.answered(ctx, out, err, h.took)
		}
	}
}

// exchange sends a message under a number, and gives its answer without that.
func (h *btMessage) exchange(ctx context.Context, number byte, message []byte) ([]byte, error) {
	step, cancel := clock.WithTimeout(ctx, h.clk, stepTime)
	defer cancel()
	s, err := poll(ctx, step, h.clk, h.regs, btCtrl, func(s uint32) bool { return s&(busy|hostAsks) == 0 })
	if err != nil {
		return nil, err
	}
	if err := h.settle(ctx, s); err != nil {
		return nil, err
	}
	if err := h.send(ctx, number, message); err != nil {
		return nil, err
	}

	// An answer to an earlier message may come at any time, also before the controller takes this one: it may have to be rid of
	// the one before it takes the other.
	step, cancel = clock.WithTimeout(ctx, h.clk, stepTime)
	defer func() { cancel() }()
	for taken := false; ; {
		s, err := poll(ctx, step, h.clk, h.regs, btCtrl, func(s uint32) bool {
			return s != btOff && (s&answerCame != 0 || !taken && s&hostAsks == 0)
		})
		if err != nil {
			return nil, err
		}
		if !taken && s&hostAsks == 0 {
			taken, h.took = true, true
			cancel()
			step, cancel = clock.WithTimeout(ctx, h.clk, h.patience)
		}
		if s&answerCame == 0 {
			continue
		}
		out, err := h.receive(ctx)
		if err != nil {
			return nil, err
		}
		if len(out) < 2 {
			return nil, ErrRules
		}
		if out[1] == number {
			return append(out[:1], out[2:]...), nil
		}
	}
}

// settle ends what an exchange that was cut off left: the server busy, or an answer that nobody read. The end of the server's
// being busy is what tells the controller that it may go on, so that comes last.
func (h *btMessage) settle(ctx context.Context, s uint32) error {
	switch {
	case s&hostBusy != 0:
		return h.control(ctx, answerCame, hostBusy)
	case s&answerCame != 0:
		return h.control(ctx, hostBusy, answerCame, hostBusy)
	}
	return nil
}

func (h *btMessage) control(ctx context.Context, bits ...uint32) error {
	for _, b := range bits {
		if err := h.regs.set(ctx, btCtrl, b); err != nil {
			return err
		}
	}
	return nil
}

func (h *btMessage) send(ctx context.Context, number byte, message []byte) error {
	if err := h.control(ctx, clearWrite); err != nil {
		return err
	}
	head := []byte{byte(len(message) + 1), message[0], number} //nolint:gosec // it is at most maxBT long
	for _, b := range append(head, message[1:]...) {
		if err := h.regs.set(ctx, btData, uint32(b)); err != nil {
			return err
		}
	}
	return h.control(ctx, hostAsks)
}

// receive reads an answer, and lets the controller write the next.
func (h *btMessage) receive(ctx context.Context) ([]byte, error) {
	if err := h.control(ctx, hostBusy, answerCame, clearRead); err != nil {
		return nil, err
	}
	n, err := h.regs.get(ctx, btData)
	if err != nil {
		return nil, err
	}
	out := make([]byte, byte(n)) //nolint:gosec // the register holds a byte
	for i := range out {
		b, err := h.regs.get(ctx, btData)
		if err != nil {
			return nil, err
		}
		out[i] = byte(b) //nolint:gosec // the register holds a byte
	}
	return out, h.control(ctx, hostBusy)
}
