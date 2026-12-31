// SPDX-License-Identifier: BSD-3-Clause

package inband

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/ipmi"
	"github.com/sineferro/libhootl/qemu/devices/i2c"
	"github.com/sineferro/libhootl/qemu/qmp"
)

const (
	// pause is the wait before a message is sent again. A controller's kernel may give its software 500 ms to answer, and then
	// drops the answer. A late answer also makes the controller drop the next message, so sending at once would not help.
	pause = 3 * time.Second
	// tries is how often a message is sent, the first time included.
	tries = 5
	// refusals is how often a refused byte or address is sent again without a wait. A controller refuses while it is busy.
	refusals = 50
	// A controller refuses to be read while it has no answer yet, or not the next block of one. The first wait before it is asked
	// again is pollFirst, and each later one is twice as long, up to pollMost. There is always a wait, because a kernel may log
	// every read that it refuses, and too many of them starve its software.
	pollFirst = 10 * time.Millisecond
	pollMost  = 250 * time.Millisecond
	ssifTime  = 19 * time.Second // the default of Patience
	// probes is how many refused reads show that the controller takes no reads at all, if it never took one. They count only if
	// the controller took the address and the command first.
	probes = 3
)

var (
	errAgain = errors.New("inband: to be sent again")
	errBusy  = errors.New("inband: no answer to give yet")
	// errUntaken is an errBusy where the controller did not even take the address and the command.
	errUntaken = fmt.Errorf("%w: address or command refused", errBusy)
)

// SSIF is the SMBus system interface of a controller. Dial and Address are required. It keeps its connection to the bus from one
// message to the next. Call Close when you are done. Do not use it from several goroutines at once.
//
// Use one SSIF for a controller, also after an error. It remembers that a controller has taken reads, and so waits for one that
// is busy. A new SSIF cannot tell a busy controller from one whose firmware does not serve SSIF, and fails with ErrNoRead.
//
// SSIF does not number its messages. If a message ended early, the controller may still have its answer to give. The next
// Exchange waits for that answer and drops it, before it sends its own message. This does not work for a controller that gives
// empty answers while it is busy: then a late answer can be taken for the answer to a later message with the same command.
type SSIF struct {
	// Dial connects to the bus. It connects to the socket of QEMU's device i2c-extern-controller.
	Dial    func(context.Context) (net.Conn, error)
	Address byte        // of the controller on the bus, 7 bits
	Clock   clock.Clock // measures the timeouts; nil means the real clock
	// Monitor is the monitor of the QEMU that emulates the controller. It tells when the controller restarts, which the bus does
	// not. With it, Exchange fails with ErrRestarted if that happens during a message. After an ErrNoRead, Exchange returns the
	// same error without asking the controller, until the controller has restarted or 19 seconds have passed.
	//
	// If Monitor is nil, a message is sent again to a controller that has restarted. If the new firmware does not serve SSIF,
	// Exchange fails with ErrStalled and not with ErrNoRead.
	Monitor *qmp.Client

	bus *i2c.Controller
	// clear is true if the controller has nothing left to give from before, on this connection.
	clear bool

	// The rest is what is known since the controller's last restart, and seen is the count of restarts then.
	seen   uint64
	reads  bool      // the controller has taken a read; if it refuses one, it is busy
	noRead time.Time // when it refused to be read, or zero
}

// ssifMessage is one message on its way over the bus.
type ssifMessage struct {
	Message
	parts   []part
	sends   int  // how often it was sent, counting this time
	gives   int  // how often the controller got it, or may have
	took    bool // the controller took a byte of it, after its address
	foreign bool // an answer to another message came

	// The rest is for the current send.
	given  bool      // the controller has the whole message, or may have it
	since  time.Time // when it was given, or before that, when the controller was first found busy; or zero
	poll   time.Duration
	answer incoming
}

// Close closes the connection to the bus, so that others can use the bus. The next message connects again.
func (h *SSIF) Close() {
	if h.bus != nil {
		h.bus.Close()
		h.bus, h.clear = nil, false
	}
}

func (h *SSIF) restarts() uint64 {
	if h.Monitor == nil {
		return 0
	}
	return h.Monitor.Seen(reset)
}

// Exchange sends a message and returns the answer. If the connection ends once the controller has the message, Exchange connects
// again and asks for the answer. If the controller gives no answer, or one to another message, Exchange waits and sends the
// message again, up to 5 times in all, unless Once is set: then, once the controller may have the whole message, it is only
// asked for the answer. If the controller is still busy with an earlier message, Exchange first waits for that, for up to
// Patience too. If only answers to other messages came, Exchange fails with ErrRules.
// If no answer came, it fails with ErrStalled. If ctx ends first, Exchange closes the connection and stops at once. An error of
// Dial is returned as it is.
//
// If Monitor is set and the controller restarts before it gives an answer, Exchange fails with ErrRestarted and does not send
// the message again. Nobody can tell whether the controller carried the message out before it restarted. The monitor may tell of
// a restart a moment after it happened, so a message that must not be carried out twice needs Once as well.
func (h *SSIF) Exchange(ctx context.Context, message Message) (answer ipmi.Answer, err error) {
	parts, err := cut(message.Bytes())
	if err != nil {
		return ipmi.Answer{}, err
	}
	h.Clock = cmp.Or(h.Clock, clock.Real())
	message.Patience = cmp.Or(message.Patience, ssifTime)
	restarts := h.restarts()
	if restarts != h.seen {
		h.seen, h.reads, h.noRead, h.clear = restarts, false, time.Time{}, false
	}
	if h.Monitor != nil && !h.noRead.IsZero() && h.Clock.Now().Sub(h.noRead) < ssifTime {
		return ipmi.Answer{}, ErrNoRead
	}
	m := &ssifMessage{Message: message, parts: parts, sends: 1, poll: pollFirst}
	// After more than one send, or none that was answered, the controller may have another answer to give.
	defer func() { h.clear = err == nil && m.gives == 1 }()
	for {
		answer, err := h.attempt(ctx, m)
		if err == nil {
			return answer, nil
		}
		if !errors.Is(err, errBusy) && !errors.Is(err, errAgain) {
			h.Close() // the connection is lost, or of no more use
		}
		wait, err := h.goOn(m, err)
		if err == nil && h.restarts() == restarts {
			_ = clock.Wait(ctx, h.Clock, wait)
		}
		switch {
		case ctx.Err() == nil && h.restarts() != restarts:
			return ipmi.Answer{}, ErrRestarted
		case ctx.Err() != nil || errors.Is(err, ErrStalled):
			h.Close()
			return ipmi.Answer{}, stalled(ctx, m.took)
		case err != nil:
			return ipmi.Answer{}, err
		}
	}
}

// goOn decides what follows a failed attempt: another after a wait, or the end of the message with an error.
func (h *SSIF) goOn(m *ssifMessage, err error) (wait time.Duration, end error) {
	busy, lost := errors.Is(err, errBusy), errors.Is(err, i2c.ErrSlow) || errors.Is(err, i2c.ErrLost)
	switch {
	case !busy && !lost && !errors.Is(err, errAgain):
		return 0, err
	case busy || m.given && (lost || m.Once): // the message is not sent again, but the controller is asked for the answer
		if !busy {
			m.answer = incoming{}
		}
		wait, m.poll = m.poll, min(2*m.poll, pollMost)
		if h.Clock.Now().Sub(m.since)+wait > m.Patience {
			return 0, m.unanswered()
		}
		return wait, nil
	}
	m.given, m.since, m.poll, m.answer = false, time.Time{}, pollFirst, incoming{}
	if m.sends++; m.sends > tries {
		return 0, m.unanswered()
	}
	return pause, nil
}

// unanswered is the error for a message whose time is up.
func (m *ssifMessage) unanswered() error {
	if m.foreign {
		return ErrRules
	}
	return ErrStalled
}

// attempt sends the message, unless the controller may already have it, and reads the answer, from the block where the last
// attempt ended.
func (h *SSIF) attempt(ctx context.Context, m *ssifMessage) (ipmi.Answer, error) {
	if h.bus == nil {
		h.bus = &i2c.Controller{Dial: h.Dial, Clock: h.Clock}
	}
	if !m.given {
		if err := h.give(ctx, m); err != nil {
			return ipmi.Answer{}, err
		}
	}
	switch err := h.collect(ctx, &m.answer); {
	case errors.Is(err, errEmpty):
		return ipmi.Answer{}, errAgain
	case err != nil:
		return ipmi.Answer{}, err
	}
	answer, err := m.ParseAnswer(m.answer.msg)
	if err != nil {
		m.foreign = true
		return ipmi.Answer{}, errAgain
	}
	return answer, nil
}

// collect reads the blocks of an answer until it is whole. If the controller refuses one, collect fails with errBusy, and the
// next call goes on there. If the controller has no answer, collect fails with errEmpty.
func (h *SSIF) collect(ctx context.Context, a *incoming) error {
	for {
		cmd, take := readFirst, a.start
		if a.more {
			cmd, take = readMore, a.add
		}
		block, end, err := h.read(ctx, cmd)
		if err != nil {
			return err
		}
		switch end {
		case refused:
			return errUntaken
		case readRefused:
			return errBusy
		case readTaken:
		}
		switch done, err := take(block); {
		case errors.Is(err, errEmpty):
			return err
		case err != nil:
			return ErrRules
		case done:
			return nil
		}
	}
}

// give sends the message.
func (h *SSIF) give(ctx context.Context, m *ssifMessage) error {
	if !h.clear {
		if err := h.ready(ctx, m); err != nil {
			return err
		}
	}
	for i, p := range m.parts {
		whole, err := h.write(ctx, m, p)
		if whole && i == len(m.parts)-1 {
			m.given, m.since, m.poll = true, h.Clock.Now(), pollFirst
			m.gives++
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ready makes sure that the controller can be read, and drops what is left of the answer to an earlier message. It fails with
// errBusy while the controller refuses to be read.
//
// Only a controller that has never taken a read is found to take none. It cannot be busy with a message of this SSIF, because no
// message is sent before a read was taken.
func (h *SSIF) ready(ctx context.Context, m *ssifMessage) error {
	refusedReads := 0
	for range refusals {
		err := h.collect(ctx, &m.answer)
		m.took = m.took || errors.Is(err, errBusy) && !errors.Is(err, errUntaken)
		switch {
		case errors.Is(err, errBusy) && h.reads:
			if m.since.IsZero() {
				m.since = h.Clock.Now()
			}
			return errBusy
		case errors.Is(err, errUntaken):
		case errors.Is(err, errBusy):
			if refusedReads++; refusedReads == probes {
				h.noRead = h.Clock.Now()
				return ErrNoRead
			}
		case err == nil || errors.Is(err, errEmpty) || errors.Is(err, ErrRules):
			h.clear, m.answer = true, incoming{}
			return nil
		default:
			return err
		}
	}
	return errAgain
}

// write writes a block: the command, the length and the bytes. It returns whether the controller has the whole block, or may have
// it: if the connection ends before the answer to the last byte, nobody knows.
func (h *SSIF) write(ctx context.Context, m *ssifMessage, p part) (whole bool, err error) {
	block := append([]byte{p.cmd, byte(len(p.data))}, p.data...) //nolint:gosec // at most a block
	for range refusals {
		n, err := h.bus.Send(ctx, h.Address, block)
		m.took = m.took || n > 0
		if err != nil {
			return n >= len(block)-1, err
		}
		if n == len(block) {
			return true, nil
		}
	}
	return false, errAgain
}

// ending is how the start of a read ended.
type ending int

const (
	readTaken ending = iota
	refused
	readRefused // the controller took its address and command, and refused the read
)

// read reads a block. It writes the address and the command, starts again to read, and reads as many bytes as the first byte
// says.
func (h *SSIF) read(ctx context.Context, cmd byte) ([]byte, ending, error) {
	end := refused
	ok, err := h.bus.Start(ctx, h.Address, false)
	if ok && err == nil {
		ok, err = h.bus.Write(ctx, cmd)
	}
	if ok && err == nil {
		end = readRefused
		ok, err = h.bus.Start(ctx, h.Address, true)
	}
	if err != nil {
		return nil, readTaken, err
	}
	if !ok {
		return nil, end, h.bus.Stop(ctx)
	}
	h.reads = true
	n, err := h.bus.Read(ctx)
	if err != nil {
		return nil, readTaken, err
	}
	var block []byte
	if n <= maxBlock {
		block = make([]byte, n)
		for i := range block {
			if block[i], err = h.bus.Read(ctx); err != nil {
				return nil, readTaken, err
			}
		}
	}
	if err = h.bus.Refuse(ctx); err == nil {
		err = h.bus.Stop(ctx)
	}
	if err == nil && n > maxBlock {
		err = ErrRules
	}
	return block, readTaken, err
}
